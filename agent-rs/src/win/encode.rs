//! H.264 encoding with the encoder that is part of Windows.
//! shortcut: it runs on the processor. Use a hardware encoder when that costs too much.

use crate::h264::has_settings;
use anyhow::{Context, Result};
use std::{mem::ManuallyDrop, slice, time::Instant};
use windows::{
    Win32::{
        Media::MediaFoundation::{
            CMSH264EncoderMFT, CODECAPI_AVEncCommonMeanBitRate, CODECAPI_AVEncCommonRateControlMode, CODECAPI_AVEncMPVGOPSize,
            CODECAPI_AVEncVideoForceKeyFrame, CODECAPI_AVLowLatencyMode, ICodecAPI, IMFMediaBuffer, IMFMediaType, IMFSample, IMFTransform,
            MF_E_TRANSFORM_NEED_MORE_INPUT, MF_MT_AVG_BITRATE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE, MF_MT_MAJOR_TYPE,
            MF_MT_MPEG_SEQUENCE_HEADER, MF_MT_MPEG2_PROFILE, MF_MT_PIXEL_ASPECT_RATIO, MF_MT_SUBTYPE, MF_MT_TRANSFER_FUNCTION,
            MF_MT_VIDEO_NOMINAL_RANGE, MF_MT_VIDEO_PRIMARIES, MF_MT_YUV_MATRIX, MFCreateMediaType, MFCreateMemoryBuffer, MFCreateSample,
            MFMediaType_Video, MFNominalRange_16_235, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, MFT_MESSAGE_NOTIFY_START_OF_STREAM,
            MFT_OUTPUT_DATA_BUFFER, MFVideoFormat_H264, MFVideoFormat_NV12, MFVideoInterlace_Progressive, MFVideoPrimaries_BT709,
            MFVideoTransFunc_709, MFVideoTransferMatrix_BT709, eAVEncCommonRateControlMode_CBR, eAVEncH264VProfile_Base,
        },
        System::{
            Com::{CLSCTX_INPROC_SERVER, CoCreateInstance},
            Variant::{VARENUM, VARIANT, VARIANT_0, VARIANT_0_0, VARIANT_0_0_0, VT_BOOL, VT_UI4},
        },
    },
    core::{GUID, Interface},
};

const TICKS_PER_SECOND: u64 = 10_000_000;

pub struct Encoder {
    transform: IMFTransform,
    settings: ICodecAPI,
    size: (u32, u32),
    frames_per_second: u32,
    output_size: u32,
    started: Instant,
}

impl Encoder {
    /// COM and Media Foundation must already run on this thread.
    pub fn new(width: u32, height: u32, frames_per_second: u32, bits_per_second: u64) -> Result<Self> {
        // SAFETY: all arguments are valid for the duration of each call.
        unsafe {
            let transform: IMFTransform = CoCreateInstance(&CMSH264EncoderMFT, None, CLSCTX_INPROC_SERVER)
                .context("Windows has no video encoder; N editions need the Media Feature Pack")?;
            let settings: ICodecAPI = transform.cast()?;
            // Video still works without these, only later or less evenly. They must come before the formats.
            for (name, setting, value) in [
                ("low latency", &CODECAPI_AVLowLatencyMode, boolean(true)),
                (
                    "a constant bit rate",
                    &CODECAPI_AVEncCommonRateControlMode,
                    number(eAVEncCommonRateControlMode_CBR.0 as u32),
                ),
                // Viewers ask for key frames when they need one.
                ("no extra key frames", &CODECAPI_AVEncMPVGOPSize, number(u32::MAX)),
            ] {
                if let Err(error) = settings.SetValue(setting, &value) {
                    tracing::warn!(%error, "the encoder refused {name}");
                }
            }

            let output = video_type(&MFVideoFormat_H264, width, height, frames_per_second)?;
            output.SetUINT32(&MF_MT_AVG_BITRATE, bits_per_second as u32)?;
            output.SetUINT32(&MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_Base.0 as u32)?;
            transform.SetOutputType(0, &output, 0).context("setting up H.264")?;
            transform
                .SetInputType(0, &video_type(&MFVideoFormat_NV12, width, height, frames_per_second)?, 0)
                .context("setting the picture format")?;
            transform.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0)?;
            transform.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0)?;
            let output_size = transform.GetOutputStreamInfo(0)?.cbSize.max(width * height * 3 / 2);
            Ok(Self {
                transform,
                settings,
                size: (width, height),
                frames_per_second,
                output_size,
                started: Instant::now(),
            })
        }
    }

    pub fn set_bitrate(&mut self, bits_per_second: u64) -> Result<()> {
        // SAFETY: the value has the type that this setting needs.
        let changed = unsafe {
            self.settings
                .SetValue(&CODECAPI_AVEncCommonMeanBitRate, &number(bits_per_second as u32))
        };
        if changed.is_err() {
            // A new encoder starts with a key frame, so viewers can go on.
            *self = Self::new(self.size.0, self.size.1, self.frames_per_second, bits_per_second)?;
        }
        Ok(())
    }

    /// Encodes one NV12 picture. The result has start codes, and is empty when the encoder wants more pictures first.
    pub fn encode(&mut self, picture: &[u8], key_frame: bool) -> Result<Vec<u8>> {
        // SAFETY: buffers are only read or written while locked, within their lengths.
        unsafe {
            if key_frame {
                self.settings
                    .SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &number(1))
                    .context("asking for a key frame")?;
            }
            let buffer = MFCreateMemoryBuffer(picture.len() as u32)?;
            let mut target = std::ptr::null_mut();
            buffer.Lock(&mut target, None, None)?;
            slice::from_raw_parts_mut(target, picture.len()).copy_from_slice(picture);
            buffer.Unlock()?;
            buffer.SetCurrentLength(picture.len() as u32)?;
            let sample = sample(&buffer)?;
            sample.SetSampleTime((self.started.elapsed().as_nanos() / 100) as i64)?;
            sample.SetSampleDuration((TICKS_PER_SECOND / u64::from(self.frames_per_second)) as i64)?;
            self.transform.ProcessInput(0, &sample, 0).context("encoding a picture")?;

            let mut encoded = Vec::new();
            while let Some(part) = self.output()? {
                encoded.extend(part);
            }
            if key_frame && !encoded.is_empty() && !has_settings(&encoded) {
                encoded.splice(0..0, self.stream_settings()?);
            }
            Ok(encoded)
        }
    }

    unsafe fn output(&self) -> Result<Option<Vec<u8>>> {
        unsafe {
            let sample = sample(&MFCreateMemoryBuffer(self.output_size)?)?;
            let mut outputs = [MFT_OUTPUT_DATA_BUFFER {
                pSample: ManuallyDrop::new(Some(sample)),
                ..Default::default()
            }];
            let result = self.transform.ProcessOutput(0, &mut outputs, &mut 0);
            let [output] = outputs;
            let sample = ManuallyDrop::into_inner(output.pSample);
            drop(ManuallyDrop::into_inner(output.pEvents));
            match result {
                Err(error) if error.code() == MF_E_TRANSFORM_NEED_MORE_INPUT => return Ok(None),
                other => other.context("reading the encoded picture")?,
            }
            let buffer = sample.context("the encoder returned nothing")?.ConvertToContiguousBuffer()?;
            let (mut data, mut length) = (std::ptr::null_mut(), 0);
            buffer.Lock(&mut data, None, Some(&mut length))?;
            let encoded = slice::from_raw_parts(data, length as usize).to_vec();
            buffer.Unlock()?;
            Ok(Some(encoded))
        }
    }

    unsafe fn stream_settings(&self) -> Result<Vec<u8>> {
        unsafe {
            let current = self.transform.GetOutputCurrentType(0)?;
            let mut settings = vec![0; current.GetBlobSize(&MF_MT_MPEG_SEQUENCE_HEADER)? as usize];
            current.GetBlob(&MF_MT_MPEG_SEQUENCE_HEADER, &mut settings, None)?;
            Ok(settings)
        }
    }
}

unsafe fn sample(buffer: &IMFMediaBuffer) -> Result<IMFSample> {
    unsafe {
        let sample = MFCreateSample()?;
        sample.AddBuffer(buffer)?;
        Ok(sample)
    }
}

unsafe fn video_type(format: &GUID, width: u32, height: u32, frames_per_second: u32) -> Result<IMFMediaType> {
    let pair = |high: u32, low: u32| u64::from(high) << 32 | u64::from(low);
    unsafe {
        let kind = MFCreateMediaType()?;
        kind.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)?;
        kind.SetGUID(&MF_MT_SUBTYPE, format)?;
        kind.SetUINT64(&MF_MT_FRAME_SIZE, pair(width, height))?;
        kind.SetUINT64(&MF_MT_FRAME_RATE, pair(frames_per_second, 1))?;
        kind.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pair(1, 1))?;
        kind.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)?;
        // The colours that nv12::convert produces.
        kind.SetUINT32(&MF_MT_VIDEO_PRIMARIES, MFVideoPrimaries_BT709.0 as u32)?;
        kind.SetUINT32(&MF_MT_TRANSFER_FUNCTION, MFVideoTransFunc_709.0 as u32)?;
        kind.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32)?;
        kind.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235.0 as u32)?;
        Ok(kind)
    }
}

fn number(value: u32) -> VARIANT {
    variant(VT_UI4, VARIANT_0_0_0 { ulVal: value })
}

fn boolean(value: bool) -> VARIANT {
    variant(VT_BOOL, VARIANT_0_0_0 { boolVal: value.into() })
}

fn variant(vt: VARENUM, value: VARIANT_0_0_0) -> VARIANT {
    VARIANT {
        Anonymous: VARIANT_0 {
            Anonymous: ManuallyDrop::new(VARIANT_0_0 {
                vt,
                Anonymous: value,
                ..Default::default()
            }),
        },
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use windows::Win32::{
        Media::MediaFoundation::{MF_VERSION, MFSTARTUP_LITE, MFStartup},
        System::Com::{COINIT_MULTITHREADED, CoInitializeEx},
    };

    #[test]
    fn encodes_pictures_that_viewers_can_start_with() {
        // SAFETY: this test's thread only uses COM through the encoder.
        unsafe {
            CoInitializeEx(None, COINIT_MULTITHREADED).ok().unwrap();
            MFStartup(MF_VERSION, MFSTARTUP_LITE).unwrap();
        }
        let (width, height) = (640, 360);
        let mut encoder = Encoder::new(width, height, 30, 2_000_000).unwrap();
        let mut picture = vec![128; (width * height * 3 / 2) as usize];
        let mut encode = |encoder: &mut Encoder, turn: u8, key_frame| {
            picture[..5000].fill(turn * 9);
            encoder.encode(&picture, key_frame).unwrap()
        };
        let first = encode(&mut encoder, 0, true);
        assert!(
            has_settings(&first),
            "no picture at once, or no settings in it: {} bytes",
            first.len()
        );
        for turn in 1..10 {
            let next = encode(&mut encoder, turn, false);
            assert!(!next.is_empty() && !has_settings(&next), "picture {turn}: {} bytes", next.len());
        }
        assert!(has_settings(&encode(&mut encoder, 10, true)), "no key frame when asked");
        encoder.set_bitrate(500_000).unwrap();
        assert!(!encode(&mut encoder, 11, false).is_empty());
    }
}
