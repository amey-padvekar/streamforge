//! Proves to both sides of a private session that nobody in between replaced their messages.
//!
//! The session's key travels in the link and in this agent's settings, never through the server. WebRTC encrypts
//! the connection for the certificates named in the offer and the answer, so proving those two texts is enough.

use anyhow::{Result, ensure};
use ring::hmac::{HMAC_SHA256, Key, sign, verify};

const KEY_SIZE: usize = 16;

/// What someone may do, shown by the key they know.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Access {
    Watch,
    Control,
}

/// The session's key, and the one derived from it for people who may only watch.
pub struct Keys {
    control: Key,
    watch: Key,
}

impl Keys {
    pub fn from_hex(text: &str) -> Result<Self> {
        let key = unhex(text).filter(|key| key.len() == KEY_SIZE);
        ensure!(key.is_some(), "SESSION_KEY must be {} hexadecimal digits", KEY_SIZE * 2);
        let control = Key::new(HMAC_SHA256, &key.unwrap_or_default());
        let watch = Key::new(HMAC_SHA256, &sign(&control, b"streamforge watch").as_ref()[..KEY_SIZE]);
        Ok(Self { control, watch })
    }

    /// One proof for each key, because the agent does not know yet which one the viewer has.
    pub fn prove_offer(&self, offer: &str) -> Vec<String> {
        [&self.control, &self.watch]
            .map(|key| hex(sign(key, &offer_text(offer)).as_ref()))
            .to_vec()
    }

    /// Returns what the sender of `answer` may do, or nothing when the proof is wrong.
    pub fn check_answer(&self, offer: &str, answer: &str, proof: &str) -> Option<Access> {
        let (proof, text) = (unhex(proof)?, answer_text(offer, answer));
        [(&self.control, Access::Control), (&self.watch, Access::Watch)]
            .into_iter()
            .find(|(key, _)| verify(key, &text, &proof).is_ok())
            .map(|(_, access)| access)
    }
}

fn offer_text(offer: &str) -> Vec<u8> {
    format!("streamforge offer\0{offer}").into_bytes()
}

/// Includes the offer, so an answer to an earlier offer proves nothing.
fn answer_text(offer: &str, answer: &str) -> Vec<u8> {
    format!("streamforge answer\0{offer}\0{answer}").into_bytes()
}

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}

fn unhex(text: &str) -> Option<Vec<u8>> {
    if !text.len().is_multiple_of(2) || !text.bytes().all(|b| b.is_ascii_hexdigit()) {
        return None;
    }
    (0..text.len())
        .step_by(2)
        .map(|i| u8::from_str_radix(&text[i..i + 2], 16).ok())
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    // The viewer's private.test.ts checks the same values.
    const KEY: &str = "000102030405060708090a0b0c0d0e0f";
    const CONTROL_OFFER: &str = "5201a436b792a53ec83dcefbd6e686fcc7acd6a90e6c05963191c2cb2f4eb2f2";
    const WATCH_OFFER: &str = "3682822a23b50e548d75c14b6fe646f898dbe51dcf555ab564e2a2ab8fc44bec";
    const CONTROL_ANSWER: &str = "73d5e976b9d4845c3b5254048efc4673c2014982f99d404ecb8bf68c777e9643";
    const WATCH_ANSWER: &str = "231d40da1a4d42ba258f020d2d6970547c8c63997cfd5a8c45b072a9f1ac8bb6";

    #[test]
    fn proofs_match_the_viewer() {
        let keys = Keys::from_hex(KEY).unwrap();
        assert_eq!(keys.prove_offer("the offer"), [CONTROL_OFFER, WATCH_OFFER]);
        assert_eq!(keys.check_answer("the offer", "the answer", CONTROL_ANSWER), Some(Access::Control));
        assert_eq!(keys.check_answer("the offer", "the answer", WATCH_ANSWER), Some(Access::Watch));
    }

    #[test]
    fn changed_or_replayed_answers_are_refused() {
        let keys = Keys::from_hex(KEY).unwrap();
        for (offer, answer, proof) in [
            ("another offer", "the answer", CONTROL_ANSWER),
            ("the offer", "another answer", CONTROL_ANSWER),
            ("the offer", "the answer", CONTROL_OFFER),
            ("the offer", "the answer", &CONTROL_ANSWER[..32]),
            ("the offer", "the answer", ""),
            ("the offer", "the answer", "é"),
        ] {
            assert_eq!(keys.check_answer(offer, answer, proof), None, "{offer} {answer} {proof}");
        }
    }

    #[test]
    fn bad_keys_are_refused() {
        for key in [
            "",
            "00",
            &KEY[1..],
            "zz0102030405060708090a0b0c0d0e0f",
            "+00102030405060708090a0b0c0d0e0f",
        ] {
            assert!(Keys::from_hex(key).is_err(), "{key}");
        }
    }
}
