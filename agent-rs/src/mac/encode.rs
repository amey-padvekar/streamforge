//! Hardware H.264 encoding with VideoToolbox.

use crate::{h264, publish::Frame};
use anyhow::{Context, Result, ensure};
use block2::RcBlock;
use objc2_core_foundation::{CFBoolean, CFDictionary, CFNumber, CFRetained, CFString, CFType};
use objc2_core_media::{
    CMFormatDescription, CMSampleBuffer, CMTime, CMVideoFormatDescriptionGetH264ParameterSetAtIndex, kCMSampleAttachmentKey_NotSync,
    kCMTimeInvalid, kCMVideoCodecType_H264,
};
use objc2_core_video::CVImageBuffer;
use objc2_video_toolbox::{
    VTCompressionSession, VTEncodeInfoFlags, VTSessionSetProperty, kVTCompressionPropertyKey_AllowFrameReordering,
    kVTCompressionPropertyKey_AverageBitRate, kVTCompressionPropertyKey_ExpectedFrameRate, kVTCompressionPropertyKey_MaxKeyFrameInterval,
    kVTCompressionPropertyKey_ProfileLevel, kVTCompressionPropertyKey_RealTime, kVTEncodeFrameOptionKey_ForceKeyFrame,
    kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel, kVTVideoEncoderSpecification_EnableLowLatencyRateControl,
};
use std::{
    ptr::{self, NonNull},
    sync::Arc,
    time::Instant,
};

const FRAMES_PER_SECOND: i32 = 30;

pub type Output = Arc<dyn Fn(Result<Frame>) + Send + Sync>;

pub struct Encoder {
    session: CFRetained<VTCompressionSession>,
    started: Instant,
    output: Output,
}

// SAFETY: VideoToolbox sessions may be used from any thread.
unsafe impl Send for Encoder {}

impl Encoder {
    /// Encoded pictures go to `output`, in order, on a VideoToolbox thread.
    pub fn new(width: u32, height: u32, bits_per_second: u64, output: Output) -> Result<Self> {
        let mut session = ptr::null_mut();
        // SAFETY: the key and value have the types VideoToolbox expects, and `session` outlives the call.
        let session = unsafe {
            let low_latency =
                CFDictionary::from_slices(&[kVTVideoEncoderSpecification_EnableLowLatencyRateControl], &[CFBoolean::new(true)]);
            check(
                "creating the video encoder",
                VTCompressionSession::create(
                    None,
                    width as i32,
                    height as i32,
                    kCMVideoCodecType_H264,
                    Some(low_latency.as_opaque()),
                    None,
                    None,
                    None,
                    ptr::null_mut(),
                    NonNull::from(&mut session),
                ),
            )?;
            CFRetained::from_raw(NonNull::new(session).context("no video encoder")?)
        };
        let encoder = Self {
            session,
            started: Instant::now(),
            output,
        };
        // SAFETY: these are constants.
        unsafe {
            encoder.set(kVTCompressionPropertyKey_RealTime, CFBoolean::new(true))?;
            encoder.set(
                kVTCompressionPropertyKey_ProfileLevel,
                kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel,
            )?;
            encoder.set(kVTCompressionPropertyKey_AllowFrameReordering, CFBoolean::new(false))?;
            encoder.set(kVTCompressionPropertyKey_ExpectedFrameRate, &CFNumber::new_i32(FRAMES_PER_SECOND))?;
            // Viewers ask for key frames when they need one.
            encoder.set(kVTCompressionPropertyKey_MaxKeyFrameInterval, &CFNumber::new_i32(i32::MAX))?;
        }
        encoder.set_bitrate(bits_per_second)?;
        Ok(encoder)
    }

    pub fn set_bitrate(&self, bits_per_second: u64) -> Result<()> {
        // SAFETY: this is a constant.
        self.set(
            unsafe { kVTCompressionPropertyKey_AverageBitRate },
            &CFNumber::new_i64(bits_per_second as i64),
        )
    }

    pub fn encode(&self, image: &CVImageBuffer, key_frame: bool) -> Result<()> {
        let captured = Instant::now();
        let output = self.output.clone();
        let done = RcBlock::new(move |status: i32, flags: VTEncodeInfoFlags, sample: *mut CMSampleBuffer| {
            if flags.contains(VTEncodeInfoFlags::FrameDropped) {
                return; // The encoder keeps to the bit rate this way. Later pictures do not need this one.
            }
            // SAFETY: VideoToolbox passes a valid sample or null.
            let data = check("encoding", status).and_then(|()| unsafe { annex_b(sample.as_ref().context("no encoded picture")?) });
            output(data.map(|data| Frame {
                data: data.into(),
                captured,
            }));
        });
        // SAFETY: the option has the type VideoToolbox expects. It keeps `image` and copies the block.
        unsafe {
            let options = CFDictionary::from_slices(&[kVTEncodeFrameOptionKey_ForceKeyFrame], &[CFBoolean::new(key_frame)]);
            let time = CMTime::new(self.started.elapsed().as_micros() as i64, 1_000_000);
            check(
                "encoding",
                self.session.encode_frame_with_output_handler(
                    image,
                    time,
                    kCMTimeInvalid,
                    Some(options.as_opaque()),
                    ptr::null_mut(),
                    RcBlock::as_ptr(&done),
                ),
            )
        }
    }

    fn set(&self, key: &CFString, value: &CFType) -> Result<()> {
        // SAFETY: callers pass the value type that belongs to the key.
        check("setting up the video encoder", unsafe {
            VTSessionSetProperty(&self.session, key, Some(value))
        })
    }
}

impl Drop for Encoder {
    fn drop(&mut self) {
        // SAFETY: the session is valid, and nothing uses it afterwards.
        unsafe {
            self.session.complete_frames(kCMTimeInvalid);
            self.session.invalidate();
        }
    }
}

fn check(what: &str, status: i32) -> Result<()> {
    ensure!(status == 0, "{what} failed with macOS error {status}");
    Ok(())
}

/// Copies an encoded picture out. Key frames get the parameter sets in front, so decoding can start there.
unsafe fn annex_b(sample: &CMSampleBuffer) -> Result<Vec<u8>> {
    unsafe {
        let block = sample.data_buffer().context("encoded picture has no data")?;
        let mut data = vec![0u8; block.data_length()];
        check(
            "reading the picture",
            block.copy_data_bytes(0, data.len(), NonNull::new(data.as_mut_ptr().cast()).context("no memory")?),
        )?;
        let mut out = Vec::with_capacity(data.len() + 128);
        if is_key_frame(sample) {
            let format = sample.format_description().context("encoded picture has no format")?;
            for index in 0..2 {
                h264::push_nal(&mut out, parameter_set(&format, index)?);
            }
        }
        h264::push_length_prefixed(&mut out, &data)?;
        Ok(out)
    }
}

unsafe fn is_key_frame(sample: &CMSampleBuffer) -> bool {
    unsafe {
        let Some(attachments) = sample.sample_attachments_array(false) else {
            return true;
        };
        if attachments.count() == 0 {
            return true;
        }
        let first = attachments.value_at_index(0).cast::<CFDictionary>();
        // Only pictures that depend on others carry this key with the value true.
        let not_sync = (*first)
            .value(ptr::from_ref(kCMSampleAttachmentKey_NotSync).cast())
            .cast::<CFBoolean>();
        not_sync.as_ref().is_none_or(|v| !v.as_bool())
    }
}

unsafe fn parameter_set(format: &CMFormatDescription, index: usize) -> Result<&[u8]> {
    let (mut data, mut length) = (ptr::null(), 0);
    unsafe {
        check(
            "reading the video format",
            CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, index, &mut data, &mut length, ptr::null_mut(), ptr::null_mut()),
        )?;
        Ok(std::slice::from_raw_parts(data, length))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use objc2_core_video::{CVPixelBufferCreate, kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange};
    use std::sync::Mutex;

    /// The type of each NAL unit, leaving out optional extra information (6) and delimiters (9).
    fn nal_types(data: &[u8]) -> Vec<u8> {
        data.windows(5)
            .filter(|w| w[..4] == [0, 0, 0, 1])
            .map(|w| w[4] & 31)
            .filter(|t| ![6, 9].contains(t))
            .collect()
    }

    #[test]
    fn key_frames_come_first_and_on_request() {
        let frames = Arc::new(Mutex::new(vec![]));
        let sink = frames.clone();
        let encoder = Encoder::new(640, 480, 1_000_000, Arc::new(move |f| sink.lock().unwrap().push(f.unwrap().data))).unwrap();
        let mut image = ptr::null_mut();
        let image = unsafe {
            assert_eq!(
                CVPixelBufferCreate(
                    None,
                    640,
                    480,
                    kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
                    None,
                    NonNull::from(&mut image)
                ),
                0
            );
            CFRetained::from_raw(NonNull::new(image).unwrap())
        };
        for key_frame in [false, false, true] {
            encoder.encode(&image, key_frame).unwrap();
            std::thread::sleep(std::time::Duration::from_millis(33));
        }
        encoder.set_bitrate(500_000).unwrap();
        drop(encoder);
        let types: Vec<_> = frames.lock().unwrap().iter().map(|f| nal_types(f)).collect();
        assert_eq!(types, [vec![7, 8, 5], vec![1], vec![7, 8, 5]]);
    }
}
