//! Keeps one session going: signs in, sends video, and replays viewer input.

use crate::{
    control::Controller,
    mac::{Capture, MacInjector, REFRESH_INTERVAL, SILENCE_LIMIT, Screen, displays},
    protocol::{self, Control, Display, Input},
    publish::{Frame, Publisher},
};
use anyhow::{Context, Result, bail, ensure};
use futures_util::{SinkExt, StreamExt};
use std::{
    net::{IpAddr, SocketAddr},
    time::Duration,
};
use tokio::{
    net::TcpStream,
    sync::mpsc,
    task::block_in_place,
    time::{Instant, MissedTickBehavior, interval, sleep, timeout},
};
use tokio_tungstenite::{MaybeTlsStream, WebSocketStream, connect_async, tungstenite::Message};
use tracing::{info, warn};

const REPLY_TIMEOUT: Duration = Duration::from_secs(10);
const HEARTBEAT_INTERVAL: Duration = Duration::from_secs(5);
const STALE_AFTER: Duration = Duration::from_secs(15);
const DISPLAY_CHECK_INTERVAL: Duration = Duration::from_secs(2);
const FIRST_RETRY: Duration = Duration::from_millis(500);
const LAST_RETRY: Duration = Duration::from_secs(8);
const FRAME_QUEUE: usize = 8;

const START_BITRATE: u64 = 4_000_000;
const MIN_BITRATE: u64 = 500_000;
const MAX_BITRATE: u64 = 12_000_000;

type Socket = WebSocketStream<MaybeTlsStream<TcpStream>>;

pub struct Settings {
    /// The session's WebSocket address.
    pub url: String,
    pub token: String,
}

/// Connects again whenever the connection is lost. Returns when only a new process can capture the screen.
pub async fn run(settings: &Settings, input: &mut Option<Controller<MacInjector>>) {
    let mut selected = None;
    let mut wait = FIRST_RETRY;
    loop {
        let started = Instant::now();
        let result = session(settings, input, &mut selected).await;
        if let Some(input) = input {
            input.release_all();
        }
        if started.elapsed() > LAST_RETRY {
            wait = FIRST_RETRY;
        }
        let Err(error) = result else { return };
        warn!(error = format!("{error:#}"), retry_in = ?wait, "connection lost");
        sleep(wait).await;
        wait = (wait * 2).min(LAST_RETRY);
    }
}

/// Ends with an error when the connection is lost, and without one when this process can no longer capture.
async fn session(settings: &Settings, input: &mut Option<Controller<MacInjector>>, selected: &mut Option<u32>) -> Result<()> {
    let (mut socket, _) = timeout(REPLY_TIMEOUT, connect_async(&settings.url))
        .await
        .context("connecting timed out")??;
    sign_in(&mut socket, &settings.token).await?;
    info!("signed in");

    let (mut publisher, offer) = Publisher::new(SocketAddr::new(local_ip(&socket)?, 0)).await?;
    send(&mut socket, Control::RtcOffer { sdp: offer }.packet()?).await?;
    let lost = publisher.failed();
    tokio::pin!(lost);

    let (frames_in, mut frames) = mpsc::channel::<Frame>(FRAME_QUEUE);
    let mut video = Video {
        capture: None,
        shown: None,
        bitrate: START_BITRATE,
        frames: frames_in,
    };
    let mut screens = vec![];
    let mut heard = Instant::now();
    let mut heartbeat = interval(HEARTBEAT_INTERVAL);
    let mut display_check = interval(DISPLAY_CHECK_INTERVAL);
    let mut refresh = interval(REFRESH_INTERVAL);
    for timer in [&mut heartbeat, &mut display_check, &mut refresh] {
        timer.set_missed_tick_behavior(MissedTickBehavior::Delay);
    }

    let result = loop {
        tokio::select! {
            message = socket.next() => {
                let message = match message {
                    Some(Ok(Message::Binary(message))) => message,
                    Some(Ok(Message::Close(reason))) => break Err(anyhow::anyhow!("the server closed the connection: {reason:?}")),
                    Some(Ok(_)) => continue,
                    Some(Err(error)) => break Err(error.into()),
                    None => break Err(anyhow::anyhow!("the server closed the connection")),
                };
                heard = Instant::now();
                let (kind, payload) = match protocol::parse(&message) {
                    Ok(packet) => packet,
                    Err(error) => break Err(error),
                };
                match kind {
                    protocol::HEARTBEAT => {}
                    protocol::ERROR => break Err(anyhow::anyhow!("the server reported {}", protocol::error_text(payload))),
                    protocol::INPUT => match protocol::input(payload) {
                        Ok(Input::SelectDisplay { id }) => {
                            *selected = id.parse().ok();
                            display_check.reset_immediately();
                        }
                        Ok(event) => if let (Some(input), Some(screen)) = (input.as_mut(), &video.shown) {
                            input.handle(event, screen.area);
                        },
                        Err(error) => warn!(%error, "input ignored"),
                    },
                    protocol::CONTROL => match serde_json::from_slice(payload) {
                        Ok(Control::RtcAnswer { sdp }) => if let Err(error) = publisher.accept(sdp).await {
                            break Err(error.context("using the server's video answer failed"));
                        },
                        Ok(Control::Keyframe) => if let Some(capture) = &video.capture { capture.request_key_frame() },
                        Ok(Control::Bitrate { bits_per_second }) => video.set_bitrate(bits_per_second),
                        Ok(Control::ReleaseInput) => if let Some(input) = input { input.release_all() },
                        Ok(other) => warn!(?other, "unexpected control message"),
                        Err(error) => warn!(%error, "control message ignored"),
                    },
                    other => warn!(kind = other, "unexpected packet"),
                }
            }
            Some(frame) = frames.recv() => if let Err(error) = publisher.send(&frame).await {
                warn!(%error, "picture not sent");
                if let Some(capture) = &video.capture { capture.request_key_frame() }
            },
            _ = refresh.tick() => if let Some(capture) = &video.capture { capture.refresh() },
            _ = heartbeat.tick() => {
                if heard.elapsed() > STALE_AFTER {
                    break Err(anyhow::anyhow!("the server stopped answering"));
                }
                if let Err(error) = send(&mut socket, protocol::packet(protocol::HEARTBEAT, 0, &[])).await {
                    break Err(error);
                }
            }
            _ = display_check.tick() => {
                let now = match displays() {
                    Ok(now) => now,
                    Err(error) => { warn!(%error, "display check failed"); continue }
                };
                let Some(screen) = pick(&now, *selected) else { continue };
                if let Some(capture) = video.capture.as_ref().filter(|c| c.silent_for() > SILENCE_LIMIT) {
                    if !capture.has_reported() {
                        warn!("a new screen capture stayed silent; restarting the agent");
                        break Ok(());
                    }
                    warn!("screen capture went silent; starting it again");
                    video.capture = None;
                }
                video.show(screen);
                let list = describe(&now, screen);
                if list != screens {
                    if let Err(error) = send(&mut socket, Control::Displays { displays: list.clone() }.packet()?).await {
                        break Err(error);
                    }
                    screens = list;
                }
            }
            () = video.stopped() => video.capture = None, // The next display check starts it again.
            () = &mut lost => break Err(anyhow::anyhow!("the video connection was lost")),
        }
    };
    publisher.close().await;
    result
}

struct Video {
    capture: Option<Capture>,
    shown: Option<Screen>,
    bitrate: u64,
    frames: mpsc::Sender<Frame>,
}

impl Video {
    /// Captures `screen`, unless that is already running.
    fn show(&mut self, screen: &Screen) {
        if self.capture.is_some() && self.shown.as_ref() == Some(screen) {
            return;
        }
        self.capture = None;
        self.shown = Some(screen.clone());
        match block_in_place(|| Capture::start(screen, self.bitrate, self.frames.clone())) {
            Ok(capture) => {
                info!(
                    display = screen.id,
                    width = screen.area.width,
                    height = screen.area.height,
                    "capturing"
                );
                self.capture = Some(capture);
            }
            Err(error) => warn!(error = format!("{error:#}"), "screen capture failed"),
        }
    }

    fn set_bitrate(&mut self, bits_per_second: u64) {
        self.bitrate = bits_per_second.clamp(MIN_BITRATE, MAX_BITRATE);
        info!(offered = bits_per_second, used = self.bitrate, "bit rate");
        if let Some(Err(error)) = self.capture.as_ref().map(|c| c.set_bitrate(self.bitrate)) {
            warn!(%error, "bit rate not changed");
        }
    }

    async fn stopped(&self) {
        match &self.capture {
            Some(capture) => capture.stopped().await,
            None => std::future::pending().await,
        }
    }
}

/// The selected display, or the primary one when it is unplugged or none was selected.
fn pick(screens: &[Screen], selected: Option<u32>) -> Option<&Screen> {
    screens
        .iter()
        .find(|s| Some(s.id) == selected)
        .or_else(|| screens.iter().find(|s| s.primary))
        .or(screens.first())
}

fn describe(screens: &[Screen], shown: &Screen) -> Vec<Display> {
    screens
        .iter()
        .map(|s| Display {
            id: s.id.to_string(),
            name: s.name.clone(),
            width: s.area.width as u32,
            height: s.area.height as u32,
            selected: s.id == shown.id,
        })
        .collect()
}

async fn sign_in(socket: &mut Socket, token: &str) -> Result<()> {
    for packet in [protocol::hello(), protocol::auth(token)?] {
        send(socket, packet).await?;
        let reply = timeout(REPLY_TIMEOUT, socket.next()).await.context("the server did not answer")?;
        let Some(Message::Binary(reply)) = reply.transpose()? else {
            bail!("the server closed the connection during sign-in")
        };
        let (kind, payload) = protocol::parse(&reply)?;
        ensure!(kind != protocol::ERROR, "sign-in refused: {}", protocol::error_text(payload));
        ensure!(kind == protocol::ACK, "expected an ACK, got packet type {kind}");
    }
    Ok(())
}

async fn send(socket: &mut Socket, packet: Vec<u8>) -> Result<()> {
    timeout(REPLY_TIMEOUT, socket.send(Message::Binary(packet.into())))
        .await
        .context("sending timed out")??;
    Ok(())
}

/// The address this computer reaches the server from. Video uses the same way.
fn local_ip(socket: &Socket) -> Result<IpAddr> {
    let stream = match socket.get_ref() {
        MaybeTlsStream::Plain(stream) => stream,
        MaybeTlsStream::Rustls(stream) => stream.get_ref().0,
        _ => bail!("unknown connection type"),
    };
    Ok(stream.local_addr()?.ip())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::control::Area;

    fn screen(id: u32, primary: bool) -> Screen {
        Screen {
            id,
            name: format!("Display {id}"),
            area: Area {
                x: 0.0,
                y: 0.0,
                width: 10.0,
                height: 10.0,
            },
            primary,
        }
    }

    #[test]
    fn falls_back_to_the_primary_display() {
        let screens = [screen(1, false), screen(2, true), screen(3, false)];
        let id = |selected| pick(&screens, selected).unwrap().id;
        assert_eq!((id(Some(3)), id(Some(9)), id(None)), (3, 2, 2));
        assert!(pick(&[], None).is_none());
    }
}
