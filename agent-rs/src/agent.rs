//! Keeps one session going: signs in, sends video, and replays viewer input.

use crate::{
    control::{Controller, Screen},
    private::{Event, Viewers},
    proof::{Access, Keys},
    protocol::{self, Control, Display, Input},
    publish::{Feedback, Frame, Publisher},
    system::{Capture, REFRESH_INTERVAL, SILENCE_LIMIT, SystemInjector, displays},
};
use anyhow::{Context, Result, bail, ensure};
use futures_util::{SinkExt, StreamExt};
use std::{future::pending, net::SocketAddr, sync::Arc, time::Duration};
use tokio::{
    net::TcpStream,
    sync::mpsc,
    task::block_in_place,
    time::{Instant, Interval, MissedTickBehavior, interval, sleep, timeout},
};
use tokio_tungstenite::{
    MaybeTlsStream, WebSocketStream, connect_async,
    tungstenite::{self, Message, http::StatusCode},
};
use tracing::{info, warn};

const REPLY_TIMEOUT: Duration = Duration::from_secs(10);
const HEARTBEAT_INTERVAL: Duration = Duration::from_secs(5);
const STALE_AFTER: Duration = Duration::from_secs(15);
const DISPLAY_CHECK_INTERVAL: Duration = Duration::from_secs(2);
const FIRST_RETRY: Duration = Duration::from_millis(500);
const LAST_RETRY: Duration = Duration::from_secs(8);
const KEY_FRAME_INTERVAL: Duration = Duration::from_millis(500);
const FRAME_QUEUE: usize = 8;

const START_BITRATE: u64 = 4_000_000;
const MIN_BITRATE: u64 = 500_000;
const MAX_BITRATE: u64 = 12_000_000;

type Socket = WebSocketStream<MaybeTlsStream<TcpStream>>;

pub struct Settings {
    /// The session's WebSocket address.
    pub url: String,
    pub token: String,
    /// Set for a private session: viewers connect directly, and the server sees none of it.
    pub keys: Option<Arc<Keys>>,
}

/// Why [`run`] gave up.
pub enum Stop {
    SessionEnded,
    /// Only a new process can capture the screen.
    CaptureBroken,
}

/// Connects again whenever the connection is lost.
pub async fn run(settings: &Settings, input: &mut Option<Controller<SystemInjector>>) -> Stop {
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
        let Err(error) = result else { return Stop::CaptureBroken };
        if session_ended(&error) {
            return Stop::SessionEnded;
        }
        warn!(error = format!("{error:#}"), retry_in = ?wait, "connection lost");
        sleep(wait).await;
        wait = (wait * 2).min(LAST_RETRY);
    }
}

async fn connect(url: &str) -> Result<Socket> {
    let (socket, _) = timeout(REPLY_TIMEOUT, connect_async(url)).await.context("connecting timed out")??;
    Ok(socket)
}

/// The server no longer knows the session, so trying again is useless.
fn session_ended(error: &anyhow::Error) -> bool {
    matches!(error.downcast_ref(), Some(tungstenite::Error::Http(response)) if response.status() == StatusCode::NOT_FOUND)
}

/// Ends with an error when the connection is lost, and without one when this process can no longer capture.
async fn session(settings: &Settings, input: &mut Option<Controller<SystemInjector>>, selected: &mut Option<u32>) -> Result<()> {
    let mut socket = connect(&settings.url).await?;
    sign_in(&mut socket, &settings.token).await?;
    info!("signed in");

    let (local, server) = addresses(&socket)?;
    let mut publisher = None; // Sends to the server, except in private sessions.
    let mut viewers = settings.keys.clone().map(|keys| Viewers::new(keys, local, server));
    if viewers.is_none() {
        let (to_server, sdp) = Publisher::new(local).await?;
        let offer = Control::RtcOffer {
            sdp,
            viewer_id: None,
            proofs: vec![],
        };
        send(&mut socket, offer.packet()?).await?;
        publisher = Some(to_server);
    }
    let failed = publisher.as_ref().map(Publisher::failed);
    let lost = async move {
        match failed {
            Some(failed) => failed.await,
            None => pending().await,
        }
    };
    tokio::pin!(lost);

    let (frames_in, mut frames) = mpsc::channel::<Frame>(FRAME_QUEUE);
    let mut video = Video {
        capture: None,
        shown: None,
        bitrate: START_BITRATE,
        key_frame: None,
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
                    protocol::INPUT if viewers.is_some() => warn!("input from the server ignored in a private session"),
                    protocol::INPUT => replay(payload, input, selected, &video, &mut display_check),
                    protocol::CONTROL => match serde_json::from_slice(payload) {
                        Ok(Control::RtcAnswer { sdp, viewer_id, proofs }) => match (&mut publisher, &mut viewers, viewer_id) {
                            (Some(publisher), ..) => if let Err(error) = publisher.accept(sdp).await {
                                break Err(error.context("using the server's video answer failed"));
                            },
                            (_, Some(viewers), Some(id)) => if let Err(error) = viewers.answer(&id, sdp, &proofs).await {
                                warn!(viewer = id, error = format!("{error:#}"), "viewer refused");
                                viewers.leave(&id).await;
                            },
                            _ => warn!("unexpected video answer"),
                        },
                        Ok(Control::ViewerJoined { viewer_id, relay }) => if let Some(viewers) = &mut viewers { viewers.join(viewer_id, relay) },
                        Ok(Control::ViewerLeft { viewer_id }) => if let Some(viewers) = &mut viewers {
                            drop_viewer(viewers, &viewer_id, input).await;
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
            (id, event) = async { match &mut viewers { Some(viewers) => viewers.next().await, None => pending().await } } => {
                let Some(viewers) = &mut viewers else { continue };
                match event {
                    Event::Prepared(prepared) => if let Some(offer) = viewers.offer(id, *prepared).await
                        && let Err(error) = send(&mut socket, offer.packet()?).await
                    {
                        break Err(error);
                    },
                    Event::Open => {
                        viewers.opened(&id, Control::Displays { displays: screens.clone() }.packet()?).await;
                        video.request_key_frame();
                    }
                    Event::Message(message) => match protocol::parse(&message) {
                        Ok((protocol::INPUT, payload)) if viewers.access(&id) == Some(Access::Control) => {
                            replay(payload, input, selected, &video, &mut display_check);
                        }
                        Ok((kind, _)) => warn!(viewer = id, kind, "message not allowed"),
                        Err(error) => warn!(viewer = id, %error, "message ignored"),
                    },
                    Event::Feedback(Feedback::KeyFrame) => video.request_key_frame(),
                    Event::Feedback(Feedback::BitsPerSecond(bits_per_second)) => if let Some(lowest) = viewers.slowest(&id, bits_per_second) {
                        video.set_bitrate(lowest);
                    },
                    Event::Lost => drop_viewer(viewers, &id, input).await,
                }
            }
            Some(frame) = frames.recv() => {
                let sent = match (&mut publisher, &mut viewers) {
                    (Some(publisher), _) => publisher.send(&frame).await.inspect_err(|error| warn!(%error, "picture not sent")).is_ok(),
                    (None, Some(viewers)) => viewers.send(&frame).await,
                    (None, None) => true,
                };
                if let (false, Some(capture)) = (sent, &video.capture) { capture.request_key_frame() }
            }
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
                    let packet = Control::Displays { displays: list.clone() }.packet()?;
                    if let Some(viewers) = &viewers {
                        viewers.tell_all(&packet).await;
                    } else if let Err(error) = send(&mut socket, packet).await {
                        break Err(error);
                    }
                    screens = list;
                }
            }
            () = video.stopped() => video.capture = None, // The next display check starts it again.
            () = &mut lost => break Err(anyhow::anyhow!("the video connection was lost")),
        }
    };
    if let Some(publisher) = publisher {
        publisher.close().await;
    }
    if let Some(mut viewers) = viewers {
        viewers.close().await;
    }
    result
}

/// Replays one event from a viewer who may control this computer.
fn replay(
    payload: &[u8],
    input: &mut Option<Controller<SystemInjector>>,
    selected: &mut Option<u32>,
    video: &Video,
    display_check: &mut Interval,
) {
    match protocol::input(payload) {
        Ok(Input::SelectDisplay { id }) => {
            *selected = id.parse().ok();
            display_check.reset_immediately();
        }
        Ok(event) => {
            if let (Some(input), Some(screen)) = (input, &video.shown) {
                input.handle(event, screen.area);
            }
        }
        Err(error) => warn!(%error, "input ignored"),
    }
}

/// Ends a direct connection. Releases what a controlling viewer may still hold down.
async fn drop_viewer(viewers: &mut Viewers, id: &str, input: &mut Option<Controller<SystemInjector>>) {
    if viewers.leave(id).await == Some(Access::Control)
        && let Some(input) = input
    {
        input.release_all();
    }
}

struct Video {
    capture: Option<Capture>,
    shown: Option<Screen>,
    bitrate: u64,
    /// When a viewer last asked for a key frame and got one.
    key_frame: Option<Instant>,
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

    /// Key frames are large, so viewers get at most two a second. Browsers ask again until one arrives.
    fn request_key_frame(&mut self) {
        if self.key_frame.is_some_and(|last| last.elapsed() < KEY_FRAME_INTERVAL) {
            return;
        }
        if let Some(capture) = &self.capture {
            capture.request_key_frame();
            self.key_frame = Some(Instant::now());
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

/// The address this computer reaches the server from, with any port, and the server's. Video uses the same way.
fn addresses(socket: &Socket) -> Result<(SocketAddr, SocketAddr)> {
    let stream = match socket.get_ref() {
        MaybeTlsStream::Plain(stream) => stream,
        MaybeTlsStream::Rustls(stream) => stream.get_ref().0,
        _ => bail!("unknown connection type"),
    };
    Ok((SocketAddr::new(stream.local_addr()?.ip(), 0), stream.peer_addr()?))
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

    async fn refused_with(status: &'static str) -> anyhow::Error {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("ws://{}/ws/session/s", listener.local_addr().unwrap());
        tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let _ = stream.read(&mut [0; 2048]).await;
            let reply = format!("HTTP/1.1 {status}\r\nContent-Length: 0\r\n\r\n");
            stream.write_all(reply.as_bytes()).await.unwrap();
        });
        connect(&url).await.unwrap_err()
    }

    #[tokio::test]
    async fn only_a_missing_session_is_final() {
        assert!(session_ended(&refused_with("404 Not Found").await));
        assert!(!session_ended(&refused_with("502 Bad Gateway").await));
        assert!(!session_ended(&anyhow::anyhow!("the server closed the connection")));
    }
}
