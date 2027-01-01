//! The binary WebSocket protocol shared with the server. See `internal/protocol`.

use anyhow::{Result, bail, ensure};
use serde::{Deserialize, Serialize};
use std::time::{SystemTime, UNIX_EPOCH};

const VERSION: u8 = 1;
const HEADER_SIZE: usize = 20;

pub const HELLO: u8 = 0x01;
pub const AUTH: u8 = 0x02;
pub const HEARTBEAT: u8 = 0x04;
pub const ACK: u8 = 0x05;
pub const CONTROL: u8 = 0x06;
pub const ERROR: u8 = 0x07;
pub const INPUT: u8 = 0x08;

/// Builds a packet: version, type, flags, reserved, sequence, timestamp, payload length, payload.
pub fn packet(kind: u8, sequence: u32, payload: &[u8]) -> Vec<u8> {
    let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos() as u64;
    let mut out = Vec::with_capacity(HEADER_SIZE + payload.len());
    out.extend([VERSION, kind, 0, 0]);
    out.extend(sequence.to_be_bytes());
    out.extend(now.to_be_bytes());
    out.extend((payload.len() as u32).to_be_bytes());
    out.extend(payload);
    out
}

/// Splits a packet into its type and payload.
pub fn parse(packet: &[u8]) -> Result<(u8, &[u8])> {
    ensure!(packet.len() >= HEADER_SIZE, "packet is shorter than its header");
    ensure!(packet[0] == VERSION, "unsupported protocol version {}", packet[0]);
    let length = u32::from_be_bytes(packet[16..20].try_into()?) as usize;
    let payload = &packet[HEADER_SIZE..];
    ensure!(payload.len() == length, "payload is {} bytes, header says {length}", payload.len());
    Ok((packet[1], payload))
}

pub fn hello() -> Vec<u8> {
    let mut payload = vec![5];
    payload.extend(b"agent");
    payload.extend([VERSION, 0]);
    packet(HELLO, 0, &payload)
}

pub fn auth(token: &str) -> Result<Vec<u8>> {
    let length = u16::try_from(token.len())?;
    let mut payload = vec![5];
    payload.extend(b"agent");
    payload.extend(length.to_be_bytes());
    payload.extend(token.as_bytes());
    Ok(packet(AUTH, 1, &payload))
}

/// Turns an ERROR payload into text.
pub fn error_text(payload: &[u8]) -> String {
    let Some((&length, rest)) = payload.split_first() else {
        return "unknown error".into();
    };
    let length = usize::from(length).min(rest.len());
    let (reason, rest) = rest.split_at(length);
    let detail = rest.get(2..).unwrap_or_default();
    format!("{}: {}", String::from_utf8_lossy(reason), String::from_utf8_lossy(detail))
}

/// Access to the server's STUN and TURN port, for one viewer's connection.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct RelayAccess {
    pub port: u16,
    pub username: String,
    pub password: String,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "kebab-case")]
pub enum Control {
    Displays {
        displays: Vec<Display>,
    },
    ReleaseInput,
    #[serde(rename_all = "camelCase")]
    RtcOffer {
        sdp: String,
        /// Set in private sessions, where each viewer gets its own offer.
        #[serde(default, skip_serializing_if = "Option::is_none")]
        viewer_id: Option<String>,
        #[serde(default, skip_serializing_if = "Vec::is_empty")]
        proofs: Vec<String>,
    },
    #[serde(rename_all = "camelCase")]
    RtcAnswer {
        sdp: String,
        #[serde(default)]
        viewer_id: Option<String>,
        #[serde(default)]
        proofs: Vec<String>,
    },
    #[serde(rename_all = "camelCase")]
    ViewerJoined {
        viewer_id: String,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        relay: Option<RelayAccess>,
    },
    #[serde(rename_all = "camelCase")]
    ViewerLeft {
        viewer_id: String,
    },
    Keyframe,
    #[serde(rename_all = "camelCase")]
    Bitrate {
        bits_per_second: u64,
    },
}

impl Control {
    pub fn packet(&self) -> Result<Vec<u8>> {
        Ok(packet(CONTROL, 0, &serde_json::to_vec(self)?))
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Display {
    pub id: String,
    pub name: String,
    pub width: u32,
    pub height: u32,
    pub selected: bool,
}

/// One viewer event, already checked.
#[derive(Debug, PartialEq)]
pub enum Input {
    Move { x: f64, y: f64, buttons: u8 },
    Button { button: u8, down: bool, x: f64, y: f64 },
    Wheel { dx: f64, dy: f64 },
    Key { code: String, down: bool },
    SelectDisplay { id: String },
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Envelope {
    event_type: u8,
    mouse: Option<Mouse>,
    wheel: Option<Wheel>,
    key: Option<KeyEvent>,
    display: Option<SelectedDisplay>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Mouse {
    x_norm: f64,
    y_norm: f64,
    button: u8,
    buttons_mask: u8,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Wheel {
    delta_x: f64,
    delta_y: f64,
}

#[derive(Deserialize)]
struct KeyEvent {
    code: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct SelectedDisplay {
    target_monitor_id: String,
}

/// Reads an INPUT payload.
pub fn input(payload: &[u8]) -> Result<Input> {
    let e: Envelope = serde_json::from_slice(payload)?;
    Ok(match (e.event_type, e.mouse, e.wheel, e.key, e.display) {
        (kind @ 0x10..=0x12, Some(m), None, None, None) => {
            ensure!(
                (0.0..=1.0).contains(&m.x_norm) && (0.0..=1.0).contains(&m.y_norm),
                "pointer is outside the screen"
            );
            ensure!(m.button <= 3 && m.buttons_mask <= 7, "unknown mouse button");
            match kind {
                0x10 => Input::Move {
                    x: m.x_norm,
                    y: m.y_norm,
                    buttons: m.buttons_mask,
                },
                _ => Input::Button {
                    button: m.button,
                    down: kind == 0x11,
                    x: m.x_norm,
                    y: m.y_norm,
                },
            }
        }
        (0x13, None, Some(w), None, None) => Input::Wheel {
            dx: w.delta_x,
            dy: w.delta_y,
        },
        (kind @ 0x20..=0x21, None, None, Some(k), None) => Input::Key {
            code: k.code,
            down: kind == 0x20,
        },
        (0x31, None, None, None, Some(d)) => Input::SelectDisplay { id: d.target_monitor_id },
        (kind, ..) => bail!("unsupported input event {kind:#x}"),
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn packets_round_trip() {
        let bytes = packet(CONTROL, 7, b"abc");
        assert_eq!(&bytes[..8], [1, 6, 0, 0, 0, 0, 0, 7]);
        assert_eq!(parse(&bytes).unwrap(), (CONTROL, &b"abc"[..]));
        assert!(parse(&bytes[..19]).is_err());
        assert!(parse(&bytes[..22]).is_err());
    }

    #[test]
    fn auth_has_the_layout_the_server_reads() {
        assert_eq!(&auth("tok").unwrap()[HEADER_SIZE..], b"\x05agent\x00\x03tok");
        assert_eq!(&hello()[HEADER_SIZE..], b"\x05agent\x01\x00");
    }

    #[test]
    fn control_uses_the_servers_json() {
        for (message, json) in [
            (Control::Keyframe, r#"{"type":"keyframe"}"#),
            (Control::ReleaseInput, r#"{"type":"release-input"}"#),
            (Control::Bitrate { bits_per_second: 5 }, r#"{"type":"bitrate","bitsPerSecond":5}"#),
            (
                Control::RtcOffer {
                    sdp: "v=0".into(),
                    viewer_id: None,
                    proofs: vec![],
                },
                r#"{"type":"rtc-offer","sdp":"v=0"}"#,
            ),
            (
                Control::RtcOffer {
                    sdp: "v=0".into(),
                    viewer_id: Some("viewer-1".into()),
                    proofs: vec!["a".into()],
                },
                r#"{"type":"rtc-offer","sdp":"v=0","viewerId":"viewer-1","proofs":["a"]}"#,
            ),
            (
                Control::ViewerJoined {
                    viewer_id: "viewer-1".into(),
                    relay: Some(RelayAccess {
                        port: 3478,
                        username: "viewer-1".into(),
                        password: "p".into(),
                    }),
                },
                r#"{"type":"viewer-joined","viewerId":"viewer-1","relay":{"port":3478,"username":"viewer-1","password":"p"}}"#,
            ),
        ] {
            assert_eq!(serde_json::to_string(&message).unwrap(), json);
            assert_eq!(serde_json::from_str::<Control>(json).unwrap(), message);
        }
    }

    #[test]
    fn input_is_checked() {
        let event = |kind: u8, body: &str| input(format!(r#"{{"eventType":{kind},"eventId":1,"viewerId":"v",{body}}}"#).as_bytes());
        assert_eq!(
            event(0x20, r#""key":{"code":"KeyA","key":"a","modifiers":0}"#).unwrap(),
            Input::Key {
                code: "KeyA".into(),
                down: true
            }
        );
        assert_eq!(
            event(0x10, r#""mouse":{"xNorm":0.5,"yNorm":1,"button":0,"buttonsMask":1}"#).unwrap(),
            Input::Move {
                x: 0.5,
                y: 1.0,
                buttons: 1
            }
        );
        assert!(event(0x10, r#""mouse":{"xNorm":1.5,"yNorm":1,"button":0,"buttonsMask":1}"#).is_err());
        assert!(event(0x10, r#""key":{"code":"KeyA"}"#).is_err());
    }

    #[test]
    fn error_text_survives_truncation() {
        assert_eq!(error_text(b"\x03bad\x00\x04more"), "bad: more");
        assert_eq!(error_text(b"\xffbad"), "bad: ");
        assert_eq!(error_text(b""), "unknown error");
    }
}
