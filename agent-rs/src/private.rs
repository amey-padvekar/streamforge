//! Private sessions: every viewer connects directly to this computer, and the server only introduces them.

use crate::{
    proof::{Access, Keys},
    protocol::{Control, RelayAccess},
    publish::{Feedback, Frame, Publisher},
};
use anyhow::{Context, Result, bail};
use bytes::BytesMut;
use rtc::peer_connection::transport::RTCIceServer;
use std::{collections::HashMap, net::SocketAddr, sync::Arc};
use tokio::{sync::mpsc, task::JoinSet};
use tracing::{info, warn};
use webrtc::data_channel::{DataChannel, DataChannelEvent};

/// Every viewer costs its own upload. shortcut: a fixed limit, make it a setting when someone needs more.
const MAX_VIEWERS: usize = 4;
const EVENT_QUEUE: usize = 256;

pub enum Event {
    /// The connection is ready to be offered to the viewer.
    Prepared(Box<Prepared>),
    /// The viewer can receive messages.
    Open,
    Message(BytesMut),
    Feedback(Feedback),
    Lost,
}

pub struct Prepared {
    publisher: Publisher,
    channel: Arc<dyn DataChannel>,
    offer: String,
}

#[derive(Default)]
struct Viewer {
    connection: Option<Prepared>, // None while it is being prepared.
    access: Option<Access>,       // None until the viewer proved that it knows a key.
    open: bool,
    bitrate: Option<u64>,
    tasks: JoinSet<()>, // Stop when the viewer is dropped.
}

pub struct Viewers {
    keys: Arc<Keys>,
    local: SocketAddr,
    server: SocketAddr,
    viewers: HashMap<String, Viewer>,
    bitrate: u64,
    events_in: mpsc::Sender<(String, Event)>,
    events: mpsc::Receiver<(String, Event)>,
}

impl Viewers {
    pub fn new(keys: Arc<Keys>, local: SocketAddr, server: SocketAddr) -> Self {
        let (events_in, events) = mpsc::channel(EVENT_QUEUE);
        Self {
            keys,
            local,
            server,
            viewers: HashMap::new(),
            bitrate: 0,
            events_in,
            events,
        }
    }

    pub async fn next(&mut self) -> (String, Event) {
        match self.events.recv().await {
            Some(event) => event,
            None => std::future::pending().await, // Never happens: this struct keeps a sender.
        }
    }

    /// Starts preparing a connection. It can take seconds, so it happens in the background.
    pub fn join(&mut self, id: String, relay: Option<RelayAccess>) {
        if self.viewers.contains_key(&id) {
            return;
        }
        if self.viewers.len() >= MAX_VIEWERS {
            warn!(viewer = id, limit = MAX_VIEWERS, "too many viewers for a private session");
            return;
        }
        let relay = relay.map(|relay| {
            let address = SocketAddr::new(self.server.ip(), relay.port);
            RTCIceServer {
                // Networks that block UDP may still allow TCP.
                urls: vec![
                    format!("stun:{address}"),
                    format!("turn:{address}?transport=udp"),
                    format!("turn:{address}?transport=tcp"),
                ],
                username: relay.username,
                credential: relay.password,
            }
        });
        let (local, events, name) = (self.local, self.events_in.clone(), id.clone());
        let mut viewer = Viewer::default();
        viewer.tasks.spawn(async move {
            let event = match Publisher::direct(local, relay).await {
                Ok((publisher, channel, offer)) => Event::Prepared(Box::new(Prepared { publisher, channel, offer })),
                Err(error) => {
                    warn!(viewer = name, error = format!("{error:#}"), "preparing a direct connection failed");
                    Event::Lost
                }
            };
            let _ = events.send((name, event)).await;
        });
        self.viewers.insert(id, viewer);
    }

    /// Returns the offer for a viewer whose connection is prepared, unless the viewer left meanwhile.
    pub async fn offer(&mut self, id: String, prepared: Prepared) -> Option<Control> {
        let Some(viewer) = self.viewers.get_mut(&id) else {
            prepared.publisher.close().await;
            return None;
        };
        let message = Control::RtcOffer {
            sdp: prepared.offer.clone(),
            proofs: self.keys.prove_offer(&prepared.offer),
            viewer_id: Some(id),
        };
        viewer.connection = Some(prepared);
        Some(message)
    }

    /// Connects to a viewer, if its answer proves that it knows the session's key.
    pub async fn answer(&mut self, id: &str, answer: String, proofs: &[String]) -> Result<()> {
        let viewer = self.viewers.get_mut(id).context("unknown viewer")?;
        let connection = viewer.connection.as_mut().context("no offer was sent")?;
        if viewer.access.is_some() {
            bail!("the viewer already answered");
        }
        let access = proofs
            .first()
            .and_then(|proof| self.keys.check_answer(&connection.offer, &answer, proof))
            .context("the answer is not from someone with the link")?;
        connection.publisher.accept(answer).await?;
        viewer.access = Some(access);
        info!(viewer = id, ?access, "viewer verified");

        let (events, name, channel) = (self.events_in.clone(), id.to_owned(), connection.channel.clone());
        viewer.tasks.spawn(async move {
            while let Some(event) = channel.poll().await {
                let event = match event {
                    DataChannelEvent::OnOpen => Event::Open,
                    DataChannelEvent::OnMessage(message) => Event::Message(message.data),
                    DataChannelEvent::OnClose => Event::Lost,
                    _ => continue,
                };
                if events.send((name.clone(), event)).await.is_err() {
                    return;
                }
            }
        });
        let (events, name, lost) = (self.events_in.clone(), id.to_owned(), connection.publisher.failed());
        viewer.tasks.spawn(async move {
            lost.await;
            let _ = events.send((name, Event::Lost)).await;
        });
        let (events, name) = (self.events_in.clone(), id.to_owned());
        viewer.tasks.spawn(connection.publisher.feedback(move |feedback| {
            let _ = events.try_send((name.clone(), Event::Feedback(feedback))); // Viewers repeat what gets lost.
        }));
        Ok(())
    }

    /// Ends a viewer's connection and returns what it could do.
    pub async fn leave(&mut self, id: &str) -> Option<Access> {
        let viewer = self.viewers.remove(id)?;
        if let Some(connection) = viewer.connection {
            connection.publisher.close().await;
        }
        viewer.access
    }

    pub async fn close(&mut self) {
        for id in self.viewers.keys().cloned().collect::<Vec<_>>() {
            self.leave(&id).await;
        }
    }

    pub fn access(&self, id: &str) -> Option<Access> {
        self.viewers.get(id)?.access
    }

    /// Sends a picture to every viewer. Returns whether all of them got it.
    pub async fn send(&mut self, frame: &Frame) -> bool {
        let mut sent = true;
        for (id, viewer) in &mut self.viewers {
            let (Some(connection), Some(_)) = (&mut viewer.connection, viewer.access) else {
                continue;
            };
            if let Err(error) = connection.publisher.send(frame).await {
                warn!(viewer = id, %error, "picture not sent");
                sent = false;
            }
        }
        sent
    }

    pub async fn opened(&mut self, id: &str, packet: Vec<u8>) {
        if let Some(viewer) = self.viewers.get_mut(id) {
            viewer.open = true;
            tell(id, viewer, &packet).await;
        }
    }

    /// Sends a message to every viewer.
    pub async fn tell_all(&self, packet: &[u8]) {
        for (id, viewer) in &self.viewers {
            tell(id, viewer, packet).await;
        }
    }

    /// Notes what a viewer can receive. Returns the new bit rate when the slowest viewer's changed by over 5%.
    pub fn slowest(&mut self, id: &str, bits_per_second: u64) -> Option<u64> {
        self.viewers.get_mut(id)?.bitrate = Some(bits_per_second);
        let lowest = self.viewers.values().filter_map(|viewer| viewer.bitrate).min()?;
        if lowest.abs_diff(self.bitrate) * 20 <= self.bitrate {
            return None;
        }
        self.bitrate = lowest;
        Some(lowest)
    }
}

async fn tell(id: &str, viewer: &Viewer, packet: &[u8]) {
    if let (Some(connection), true) = (&viewer.connection, viewer.open)
        && let Err(error) = connection.channel.send(BytesMut::from(packet)).await
    {
        warn!(viewer = id, %error, "message not sent");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    async fn offered(viewers: &mut Viewers, id: &str) -> (String, Vec<String>) {
        viewers.join(id.into(), None);
        viewers.join(id.into(), None); // The server may say it twice.
        let (from, Event::Prepared(prepared)) = viewers.next().await else {
            panic!("not prepared")
        };
        assert_eq!(from, id);
        match viewers.offer(from, *prepared).await {
            Some(Control::RtcOffer { sdp, proofs, viewer_id }) if viewer_id.as_deref() == Some(id) => (sdp, proofs),
            other => panic!("unexpected {other:?}"),
        }
    }

    #[tokio::test]
    async fn only_viewers_with_the_key_get_in() {
        let local: SocketAddr = "127.0.0.1:0".parse().unwrap();
        let keys = Arc::new(Keys::from_hex("000102030405060708090a0b0c0d0e0f").unwrap());
        let mut viewers = Viewers::new(keys.clone(), local, local);
        let (offer, proofs) = offered(&mut viewers, "viewer-1").await;
        assert_eq!(proofs, keys.prove_offer(&offer));
        assert!(offer.contains("webrtc-datachannel") && offer.contains("goog-remb") && !offer.contains("transport-cc"));

        // The server could answer itself, or send back what it has seen.
        for proof in [vec![], vec!["00".repeat(32)], proofs] {
            let error = viewers.answer("viewer-1", "v=0".into(), &proof).await.unwrap_err();
            assert!(error.to_string().contains("not from someone with the link"), "{error}");
            assert_eq!(viewers.access("viewer-1"), None);
        }
        assert_eq!(viewers.leave("viewer-1").await, None);
        assert!(viewers.viewers.is_empty());
    }

    #[tokio::test]
    async fn the_slowest_viewer_sets_the_bit_rate() {
        let local: SocketAddr = "127.0.0.1:0".parse().unwrap();
        let keys = Arc::new(Keys::from_hex("000102030405060708090a0b0c0d0e0f").unwrap());
        let mut viewers = Viewers::new(keys, local, local);
        viewers.join("a".into(), None);
        viewers.join("b".into(), None);
        assert_eq!(viewers.slowest("a", 2_000_000), Some(2_000_000));
        assert_eq!(viewers.slowest("b", 1_000_000), Some(1_000_000));
        assert_eq!(viewers.slowest("a", 9_000_000), None);
        assert_eq!(viewers.slowest("b", 1_040_000), None); // Too small a change to bother the encoder.
        assert_eq!(viewers.slowest("gone", 1), None);
    }
}
