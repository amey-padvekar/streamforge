//! Sends encoded video to the server over WebRTC.

use anyhow::{Context, Result, anyhow};
use rtc::{
    interceptor::Registry,
    media_stream::MediaStreamTrack,
    peer_connection::{
        configuration::{
            interceptor_registry::register_default_interceptors,
            media_engine::{MIME_TYPE_H264, MediaEngine},
            setting_engine::SettingEngineBuilder,
        },
        sdp::RTCSessionDescription,
    },
    rtp::{codec::h264::H264Payloader, header::Header, packet::Packet, packetizer::Payloader},
    rtp_transceiver::rtp_sender::{RTCRtpCodec, RTCRtpCodecParameters, RTCRtpCodingParameters, RTCRtpEncodingParameters, RtpCodecKind},
};
use std::{
    net::SocketAddr,
    sync::Arc,
    time::{Duration, Instant},
};
use tokio::{sync::watch, time::timeout};
use webrtc::{
    media_stream::track_local::{TrackLocal, static_rtp::TrackLocalStaticRTP},
    peer_connection::{PeerConnection, PeerConnectionBuilder, PeerConnectionEventHandler, RTCIceGatheringState, RTCPeerConnectionState},
    rtp_transceiver::RtpSender,
    runtime::default_runtime,
};

/// Leaves room for headers and encryption within a 1280-byte network packet.
const MAX_PAYLOAD: usize = 1100;
const CLOCK_RATE: f64 = 90_000.0;
const PAYLOAD_TYPE: u8 = 102;

/// One encoded picture.
pub struct Frame {
    pub data: bytes::Bytes,
    pub captured: Instant,
}

pub struct Publisher {
    connection: Box<dyn PeerConnection>,
    sender: Arc<dyn RtpSender>,
    track: Arc<TrackLocalStaticRTP>,
    state: watch::Receiver<RTCPeerConnectionState>,
    payload_type: u8,
    packets: Packetizer,
}

struct Events {
    gathered: watch::Sender<bool>,
    state: watch::Sender<RTCPeerConnectionState>,
}

#[async_trait::async_trait]
impl PeerConnectionEventHandler for Events {
    async fn on_ice_gathering_state_change(&self, state: RTCIceGatheringState) {
        if state == RTCIceGatheringState::Complete {
            self.gathered.send_replace(true);
        }
    }

    async fn on_connection_state_change(&self, state: RTCPeerConnectionState) {
        tracing::info!(%state, "video connection");
        self.state.send_replace(state);
    }
}

impl Publisher {
    /// Prepares a connection from `local` and returns it with the offer for the server.
    pub async fn new(local: SocketAddr) -> Result<(Self, String)> {
        let codec = RTCRtpCodec {
            mime_type: MIME_TYPE_H264.to_owned(),
            clock_rate: CLOCK_RATE as u32,
            channels: 0,
            sdp_fmtp_line: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f".to_owned(),
            rtcp_feedback: vec![],
        };
        let mut media = MediaEngine::default();
        media.register_codec(
            RTCRtpCodecParameters {
                rtp_codec: codec.clone(),
                payload_type: PAYLOAD_TYPE,
            },
            RtpCodecKind::Video,
        )?;
        let registry = register_default_interceptors(Registry::new(), &mut media)?;
        let (gathered, mut gathered_rx) = watch::channel(false);
        let (state_tx, state) = watch::channel(RTCPeerConnectionState::New);
        let connection = PeerConnectionBuilder::new()
            .with_media_engine(media)
            .with_interceptor_registry(registry)
            .with_setting_engine(SettingEngineBuilder::new().with_include_loopback_candidate(true).build())
            .with_handler(Arc::new(Events { gathered, state: state_tx }))
            .with_runtime(default_runtime().context("no async runtime")?)
            .with_udp_addrs(vec![local.to_string()])
            .build()
            .await?;

        let ssrc = rand::random::<u32>();
        let track = Arc::new(TrackLocalStaticRTP::new(MediaStreamTrack::new(
            "screen".into(),
            "video".into(),
            "screen".into(),
            RtpCodecKind::Video,
            vec![RTCRtpEncodingParameters {
                rtp_coding_parameters: RTCRtpCodingParameters {
                    ssrc: Some(ssrc),
                    ..Default::default()
                },
                codec,
                ..Default::default()
            }],
        )));
        let sender = connection.add_track(track.clone() as Arc<dyn TrackLocal>).await?;
        let offer = connection.create_offer(None).await?;
        connection.set_local_description(offer).await?;
        timeout(Duration::from_secs(5), gathered_rx.wait_for(|done| *done))
            .await
            .context("finding network addresses timed out")??;
        let sdp = connection.local_description().await.context("no local description")?.sdp;
        let publisher = Self {
            connection: Box::new(connection),
            sender,
            track,
            state,
            payload_type: PAYLOAD_TYPE,
            packets: Packetizer::new(ssrc),
        };
        Ok((publisher, sdp))
    }

    /// Completes the connection with the server's answer.
    pub async fn accept(&mut self, answer: String) -> Result<()> {
        self.connection
            .set_remote_description(RTCSessionDescription::answer(answer)?)
            .await?;
        let parameters = self.sender.get_parameters().await?;
        self.payload_type = parameters
            .rtp_parameters
            .codecs
            .first()
            .ok_or_else(|| anyhow!("the server accepts no H.264"))?
            .payload_type;
        Ok(())
    }

    /// Sends a picture. Pictures before the connection is up are dropped.
    pub async fn send(&mut self, frame: &Frame) -> Result<()> {
        if *self.state.borrow() != RTCPeerConnectionState::Connected {
            return Ok(());
        }
        for packet in self.packets.split(frame, self.payload_type)? {
            self.track.write_rtp(packet).await?;
        }
        Ok(())
    }

    /// Waits until the connection is lost for good.
    pub fn failed(&self) -> impl Future<Output = ()> + use<> {
        let mut state = self.state.clone();
        async move {
            let _ = state
                .wait_for(|s| matches!(s, RTCPeerConnectionState::Failed | RTCPeerConnectionState::Closed))
                .await;
        }
    }

    pub async fn close(&self) {
        let _ = self.connection.close().await;
    }
}

/// Splits pictures into RTP packets, timed by when they were captured.
struct Packetizer {
    payloader: H264Payloader,
    start: Instant,
    sequence: u16,
    ssrc: u32,
}

impl Packetizer {
    fn new(ssrc: u32) -> Self {
        Self {
            payloader: H264Payloader::default(),
            start: Instant::now(),
            sequence: rand::random(),
            ssrc,
        }
    }

    fn split(&mut self, frame: &Frame, payload_type: u8) -> Result<Vec<Packet>> {
        let seconds = frame.captured.saturating_duration_since(self.start).as_secs_f64();
        let payloads = self.payloader.payload(MAX_PAYLOAD, &frame.data)?;
        let last = payloads.len().saturating_sub(1);
        Ok(payloads
            .into_iter()
            .enumerate()
            .map(|(i, payload)| {
                self.sequence = self.sequence.wrapping_add(1);
                Packet {
                    header: Header {
                        version: 2,
                        marker: i == last,
                        payload_type,
                        sequence_number: self.sequence,
                        timestamp: (seconds * CLOCK_RATE) as u64 as u32, // Wraps around, as RTP expects.
                        ssrc: self.ssrc,
                        ..Default::default()
                    },
                    payload,
                }
            })
            .collect())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pictures_become_timed_packets() {
        let mut p = Packetizer::new(9);
        let mut data = vec![0, 0, 0, 1, 0x65];
        data.resize(3000, 1);
        let frame = Frame {
            data: data.into(),
            captured: p.start + Duration::from_secs(2),
        };
        let packets = p.split(&frame, 102).unwrap();
        assert!(packets.len() >= 3 && packets.iter().all(|p| p.payload.len() <= MAX_PAYLOAD));
        assert!(packets.iter().all(|p| p.header.timestamp == 180_000 && p.header.ssrc == 9));
        assert_eq!(packets.iter().filter(|p| p.header.marker).count(), 1);
        assert!(packets.last().unwrap().header.marker);
        assert!(
            packets
                .windows(2)
                .all(|w| w[1].header.sequence_number == w[0].header.sequence_number.wrapping_add(1))
        );
    }
}
