//! Converts H.264 from the form encoders produce to the form RTP packetizers read.

use anyhow::{Result, ensure};

const START_CODE: [u8; 4] = [0, 0, 0, 1];

/// Appends one NAL unit with a start code.
pub fn push_nal(out: &mut Vec<u8>, nal: &[u8]) {
    out.extend(START_CODE);
    out.extend(nal);
}

/// Appends NAL units that each have a 4-byte length in front, with start codes instead.
pub fn push_length_prefixed(out: &mut Vec<u8>, mut data: &[u8]) -> Result<()> {
    while !data.is_empty() {
        ensure!(data.len() >= 4, "cut-off NAL length");
        let (length, rest) = data.split_at(4);
        let length = u32::from_be_bytes(length.try_into()?) as usize;
        ensure!(length <= rest.len(), "NAL unit of {length} bytes, but only {} left", rest.len());
        push_nal(out, &rest[..length]);
        data = &rest[length..];
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn lengths_become_start_codes() {
        let mut out = vec![];
        push_length_prefixed(&mut out, &[0, 0, 0, 2, 9, 8, 0, 0, 0, 1, 7]).unwrap();
        assert_eq!(out, [0, 0, 0, 1, 9, 8, 0, 0, 0, 1, 7]);
    }

    #[test]
    fn broken_lengths_are_errors() {
        assert!(push_length_prefixed(&mut vec![], &[0, 0]).is_err());
        assert!(push_length_prefixed(&mut vec![], &[0, 0, 0, 5, 1]).is_err());
    }
}
