//! Sends encoded video over WebRTC, to the server or directly to a viewer.

use anyhow::{Context, Result, anyhow};
use rtc::{
    interceptor::{Attribute, Interceptor, Packet as Passing, Registry, Slot, StreamInfo, TaggedPacket},
    media_stream::MediaStreamTrack,
    peer_connection::{
        configuration::{
            RTCConfigurationBuilder,
            interceptor_registry::{configure_nack, configure_rtcp_reports, register_default_interceptors},
            media_engine::{MIME_TYPE_H264, MediaEngine},
            setting_engine::SettingEngineBuilder,
        },
        sdp::RTCSessionDescription,
        transport::RTCIceServer,
    },
    rtcp::payload_feedbacks::{
        full_intra_request::FullIntraRequest, picture_loss_indication::PictureLossIndication,
        receiver_estimated_maximum_bitrate::ReceiverEstimatedMaximumBitrate,
    },
    rtp::{codec::h264::H264Payloader, header::Header, packet::Packet, packetizer::Payloader},
    rtp_transceiver::rtp_sender::{
        RTCPFeedback, RTCRtpCodec, RTCRtpCodecParameters, RTCRtpCodingParameters, RTCRtpEncodingParameters, RtpCodecKind,
    },
    sansio::Protocol,
    shared::error::Error,
};
use std::{
    collections::VecDeque,
    net::SocketAddr,
    sync::Arc,
    time::{Duration, Instant},
};
use tokio::{
    sync::watch,
    time::{sleep, timeout},
};
use webrtc::{
    data_channel::DataChannel,
    media_stream::track_local::{TrackLocal, TrackLocalEvent, static_rtp::TrackLocalStaticRTP},
    peer_connection::{PeerConnection, PeerConnectionBuilder, PeerConnectionEventHandler, RTCIceGatheringState, RTCPeerConnectionState},
    rtp_transceiver::RtpSender,
    runtime::default_runtime,
};

/// Leaves room for headers and encryption within a 1280-byte network packet.
const MAX_PAYLOAD: usize = 1100;
const CLOCK_RATE: f64 = 90_000.0;
const PAYLOAD_TYPE: u8 = 102;
const GATHER_TIMEOUT: Duration = Duration::from_secs(2);

/// One encoded picture.
pub struct Frame {
    pub data: bytes::Bytes,
    pub captured: Instant,
}

pub struct Publisher {
    connection: Box<dyn PeerConnection>,
    sender: Arc<dyn RtpSender>,
    track: Arc<TrackLocalStaticRTP>,
    gathered: watch::Receiver<bool>,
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
        let publisher = Self::prepare(local, None).await?;
        let offer = publisher.offer().await?;
        Ok((publisher, offer))
    }

    /// Prepares a connection straight to a viewer, with a channel for messages in both directions.
    pub async fn direct(local: SocketAddr, helper: Option<RTCIceServer>) -> Result<(Self, Arc<dyn DataChannel>, String)> {
        let publisher = Self::prepare(local, Some(helper)).await?;
        let channel = publisher.connection.create_data_channel("control", None).await?;
        let offer = publisher.offer().await?;
        Ok((publisher, channel, offer))
    }

    /// `direct` is set for a connection to a viewer, with the STUN and TURN server to use if there is one.
    async fn prepare(local: SocketAddr, direct: Option<Option<RTCIceServer>>) -> Result<Self> {
        let codec = RTCRtpCodec {
            mime_type: MIME_TYPE_H264.to_owned(),
            clock_rate: CLOCK_RATE as u32,
            channels: 0,
            sdp_fmtp_line: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f".to_owned(),
            // The server answers for its viewers. Without it, browsers must report what they need themselves.
            rtcp_feedback: if direct.is_some() {
                [("goog-remb", ""), ("nack", ""), ("nack", "pli"), ("ccm", "fir")]
                    .map(|(typ, parameter)| RTCPFeedback {
                        typ: typ.into(),
                        parameter: parameter.into(),
                    })
                    .to_vec()
            } else {
                vec![]
            },
        };
        let mut media = MediaEngine::default();
        media.register_codec(
            RTCRtpCodecParameters {
                rtp_codec: codec.clone(),
                payload_type: PAYLOAD_TYPE,
            },
            RtpCodecKind::Video,
        )?;
        let registry = match &direct {
            None => register_default_interceptors(Registry::new(), &mut media)?,
            // Leaves out transport-cc, so that browsers report their bandwidth as REMB.
            Some(_) => {
                configure_rtcp_reports(configure_nack(Registry::new(), &mut media)).with(Slot::from(14_000), FeedbackReader::default())
            }
        };
        let ice_servers = direct.flatten();
        let (gathered, gathered_rx) = watch::channel(false);
        let (state_tx, state) = watch::channel(RTCPeerConnectionState::New);
        let connection = PeerConnectionBuilder::new()
            .with_configuration(
                RTCConfigurationBuilder::new()
                    .with_ice_servers(ice_servers.into_iter().collect())
                    .build(),
            )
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
        Ok(Self {
            connection: Box::new(connection),
            sender,
            track,
            gathered: gathered_rx,
            state,
            payload_type: PAYLOAD_TYPE,
            packets: Packetizer::new(ssrc),
        })
    }

    /// Returns the offer once it lists this computer's addresses.
    async fn offer(&self) -> Result<String> {
        let offer = self.connection.create_offer(None).await?;
        self.connection.set_local_description(offer).await?;
        // A STUN server that does not answer must not stop connections that work without it.
        if timeout(GATHER_TIMEOUT, self.gathered.clone().wait_for(|done| *done)).await.is_err() {
            tracing::warn!("finding every network address takes too long; using those found so far");
        }
        Ok(self.connection.local_description().await.context("no local description")?.sdp)
    }

    /// Completes the connection with the other side's answer.
    pub async fn accept(&mut self, answer: String) -> Result<()> {
        self.connection
            .set_remote_description(RTCSessionDescription::answer(answer)?)
            .await?;
        let parameters = self.sender.get_parameters().await?;
        self.payload_type = parameters
            .rtp_parameters
            .codecs
            .first()
            .ok_or_else(|| anyhow!("the other side accepts no H.264"))?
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

    /// Calls `handle` with what the viewer asks for, for as long as the returned future runs.
    pub fn feedback<F: Fn(Feedback) + Send + 'static>(&self, handle: F) -> impl Future<Output = ()> + Send + use<F> {
        let track = self.track.clone();
        async move {
            loop {
                let Some(TrackLocalEvent::OnRtcpPacket(packets)) = track.poll().await else {
                    sleep(Duration::from_millis(200)).await; // The track is not in use yet.
                    continue;
                };
                packets.iter().filter_map(|packet| read_feedback(packet.as_ref())).for_each(&handle);
            }
        }
    }

    pub async fn close(&self) {
        let _ = self.connection.close().await;
    }
}

/// What a viewer needs from the encoder.
#[derive(Debug, PartialEq)]
pub enum Feedback {
    KeyFrame,
    BitsPerSecond(u64),
}

fn read_feedback(packet: &dyn rtc::rtcp::Packet) -> Option<Feedback> {
    let packet = packet.as_any();
    if packet.is::<PictureLossIndication>() || packet.is::<FullIntraRequest>() {
        return Some(Feedback::KeyFrame);
    }
    let estimate = packet.downcast_ref::<ReceiverEstimatedMaximumBitrate>()?;
    Some(Feedback::BitsPerSecond(estimate.bitrate as u64))
}

/// Hands viewer feedback to the track. By default the library keeps it to itself.
#[derive(Default)]
struct FeedbackReader {
    read: VecDeque<TaggedPacket>,
    write: VecDeque<TaggedPacket>,
}

impl Protocol<TaggedPacket, TaggedPacket, ()> for FeedbackReader {
    type Rout = TaggedPacket;
    type Wout = TaggedPacket;
    type Eout = ();
    type Error = Error;
    type Time = Instant;

    fn handle_read(&mut self, mut packet: TaggedPacket) -> Result<(), Error> {
        if let Passing::Rtcp(packets) = &mut packet.message.packet {
            packets.retain(|packet| read_feedback(packet.as_ref()).is_some());
            if packets.is_empty() {
                return Ok(());
            }
            packet.message.add(Attribute::DeliverToApplication);
        }
        self.read.push_back(packet);
        Ok(())
    }

    fn poll_read(&mut self) -> Option<TaggedPacket> {
        self.read.pop_front()
    }

    fn handle_write(&mut self, packet: TaggedPacket) -> Result<(), Error> {
        self.write.push_back(packet);
        Ok(())
    }

    fn poll_write(&mut self) -> Option<TaggedPacket> {
        self.write.pop_front()
    }
}

impl Interceptor for FeedbackReader {
    fn bind_local_stream(&mut self, _: &StreamInfo) {}
    fn unbind_local_stream(&mut self, _: &StreamInfo) {}
    fn bind_remote_stream(&mut self, _: &StreamInfo) {}
    fn unbind_remote_stream(&mut self, _: &StreamInfo) {}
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

    /// Plays a STUN server that sees us at 203.0.113.9, as if we were behind a router.
    async fn fake_stun(socket: tokio::net::UdpSocket) {
        let mut buffer = [0; 1500];
        loop {
            let (_, from) = socket.recv_from(&mut buffer).await.unwrap();
            let mut reply = vec![1, 1, 0, 12];
            reply.extend(&buffer[4..20]); // The cookie and the request's ID.
            reply.extend([0, 0x20, 0, 8, 0, 1]);
            reply.extend((4000u16 ^ 0x2112).to_be_bytes());
            reply.extend((u32::from_be_bytes([203, 0, 113, 9]) ^ 0x2112_a442).to_be_bytes());
            socket.send_to(&reply, from).await.unwrap();
        }
    }

    #[tokio::test]
    async fn direct_offers_include_the_public_address() {
        let socket = tokio::net::UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let stun = RTCIceServer {
            urls: vec![format!("stun:{}", socket.local_addr().unwrap())],
            ..Default::default()
        };
        tokio::spawn(fake_stun(socket));
        let (publisher, _, offer) = Publisher::direct("127.0.0.1:0".parse().unwrap(), Some(stun)).await.unwrap();
        publisher.close().await;
        assert!(offer.contains("203.0.113.9 4000 typ srflx"), "{offer}");
    }

    #[tokio::test]
    async fn a_silent_stun_server_does_not_prevent_an_offer() {
        let socket = tokio::net::UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let stun = RTCIceServer {
            urls: vec![format!("stun:{}", socket.local_addr().unwrap())],
            ..Default::default()
        };
        let started = Instant::now();
        let (publisher, _, offer) = Publisher::direct("127.0.0.1:0".parse().unwrap(), Some(stun)).await.unwrap();
        publisher.close().await;
        assert!(offer.contains("typ host"), "{offer}");
        assert!(started.elapsed() < Duration::from_secs(4), "took {:?}", started.elapsed());
    }
}
