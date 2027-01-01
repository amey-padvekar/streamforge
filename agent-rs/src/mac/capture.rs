//! Screen capture with ScreenCaptureKit, straight into the encoder.

use super::encode::Encoder;
use crate::{control::Area, publish::Frame};
use anyhow::{Context, Result, anyhow, bail, ensure};
use block2::RcBlock;
use dispatch2::DispatchQueue;
use objc2::{
    AnyThread, DefinedClass, define_class, msg_send,
    rc::Retained,
    runtime::{NSObject, NSObjectProtocol, ProtocolObject},
};
use objc2_core_foundation::CFRetained;
use objc2_core_graphics::{
    CGDisplayBounds, CGError, CGGetActiveDisplayList, CGMainDisplayID, CGPreflightScreenCaptureAccess, CGRequestScreenCaptureAccess,
};
use objc2_core_media::{CMSampleBuffer, CMTime};
use objc2_core_video::{CVImageBuffer, kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange};
use objc2_foundation::{NSArray, NSError};
use objc2_screen_capture_kit::{
    SCContentFilter, SCShareableContent, SCStream, SCStreamConfiguration, SCStreamDelegate, SCStreamOutput, SCStreamOutputType,
};
use std::{
    sync::{
        Arc, Mutex, MutexGuard, PoisonError,
        atomic::{AtomicBool, Ordering::Relaxed},
        mpsc as sync_mpsc,
    },
    time::{Duration, Instant},
};
use tokio::sync::{Notify, mpsc};

const TIMEOUT: Duration = Duration::from_secs(5);
const MAX_FRAMES_PER_SECOND: i32 = 30;

/// A capture that is silent for longer has died.
pub const SILENCE_LIMIT: Duration = Duration::from_secs(5);

/// How often `Capture::refresh` must run.
pub const REFRESH_INTERVAL: Duration = Duration::from_millis(100);
/// Movement blurs the picture at low bit rates. Repeating the last one this often makes it sharp again.
const REPEATS: u8 = 10;

/// One screen of this computer.
#[derive(Clone, Debug, PartialEq)]
pub struct Screen {
    pub id: u32,
    pub name: String,
    pub area: Area,
    pub primary: bool,
}

/// Lists the active displays.
pub fn displays() -> Result<Vec<Screen>> {
    let mut ids = [0u32; 32];
    let mut count = 0;
    // SAFETY: `ids` has room for the number of displays given.
    let error = unsafe { CGGetActiveDisplayList(ids.len() as u32, ids.as_mut_ptr(), &mut count) };
    ensure!(error == CGError::Success, "listing displays failed with macOS error {}", error.0);
    let main = CGMainDisplayID();
    let screens = ids[..count as usize].iter().enumerate().map(|(i, &id)| {
        let bounds = CGDisplayBounds(id);
        Screen {
            id,
            name: format!("Display {}", i + 1),
            area: Area {
                x: bounds.origin.x,
                y: bounds.origin.y,
                width: bounds.size.width,
                height: bounds.size.height,
            },
            primary: id == main,
        }
    });
    Ok(screens.filter(|s| s.area.width >= 2.0 && s.area.height >= 2.0).collect())
}

/// A running capture of one display. Stops when dropped.
pub struct Capture {
    stream: Retained<SCStream>,
    receiver: Retained<Receiver>, // The stream does not keep its receiver alive.
}

struct Shared {
    state: Mutex<State>,
    want_key_frame: Arc<AtomicBool>,
    heard: Mutex<Instant>,
    reported: AtomicBool,
    /// Signalled when macOS ends the capture, for example because the display was unplugged.
    stopped: Notify,
}

struct State {
    encoder: Encoder,
    /// macOS sends nothing while the screen is still, so refreshing needs the last picture again.
    last: Option<Image>,
    repeats: u8,
}

struct Image(CFRetained<CVImageBuffer>);

// SAFETY: captured images are only read, and CoreVideo counts references atomically.
unsafe impl Send for Image {}

impl Shared {
    fn state(&self) -> MutexGuard<'_, State> {
        self.state.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn show(&self, image: CFRetained<CVImageBuffer>) {
        let mut state = self.state();
        state.repeats = REPEATS;
        state.last = Some(Image(image));
        self.encode(&state);
    }

    /// Repeats the picture when a key frame is wanted, or to sharpen it after movement.
    fn refresh(&self) {
        let mut state = self.state();
        if state.repeats > 0 {
            state.repeats -= 1;
        } else if !self.want_key_frame.load(Relaxed) {
            return;
        }
        self.encode(&state);
    }

    fn encode(&self, state: &State) {
        let Some(image) = &state.last else { return };
        let key_frame = self.want_key_frame.swap(false, Relaxed);
        if let Err(error) = state.encoder.encode(&image.0, key_frame) {
            tracing::warn!(%error, "picture skipped");
            self.want_key_frame.store(true, Relaxed);
        }
    }
}

define_class!(
    // SAFETY: NSObject has no subclassing requirements, and Receiver does not implement Drop.
    #[unsafe(super(NSObject))]
    #[ivars = Shared]
    struct Receiver;

    unsafe impl NSObjectProtocol for Receiver {}

    unsafe impl SCStreamOutput for Receiver {
        #[unsafe(method(stream:didOutputSampleBuffer:ofType:))]
        unsafe fn output(&self, _: &SCStream, sample: &CMSampleBuffer, _: SCStreamOutputType) {
            *self.ivars().heard.lock().unwrap_or_else(PoisonError::into_inner) = Instant::now();
            self.ivars().reported.store(true, Relaxed);
            // Without an image, the sample only says that nothing changed.
            if let Some(image) = unsafe { sample.image_buffer() } {
                self.ivars().show(image);
            }
        }
    }

    unsafe impl SCStreamDelegate for Receiver {
        #[unsafe(method(stream:didStopWithError:))]
        unsafe fn stopped(&self, _: &SCStream, error: &NSError) {
            tracing::warn!(%error, "screen capture ended");
            self.ivars().stopped.notify_one();
        }
    }
);

impl Capture {
    /// Starts sending a display to `frames`. Blocks until macOS confirms.
    pub fn start(screen: &Screen, bits_per_second: u64, frames: mpsc::Sender<Frame>) -> Result<Self> {
        if !CGPreflightScreenCaptureAccess() && !CGRequestScreenCaptureAccess() {
            bail!(
                "screen recording is not allowed: enable it for this app in System Settings > Privacy & Security > Screen & System Audio Recording, then restart the agent"
            );
        }
        // H.264 needs even sizes.
        let (width, height) = (screen.area.width as u32 & !1, screen.area.height as u32 & !1);
        let want_key_frame = Arc::new(AtomicBool::new(true));
        let lost = want_key_frame.clone();
        let encoder = Encoder::new(
            width,
            height,
            bits_per_second,
            Arc::new(move |frame| {
                let sent = frame.and_then(|frame| frames.try_send(frame).map_err(|_| anyhow!("the network is behind")));
                if let Err(error) = sent {
                    tracing::debug!(%error, "picture lost");
                    lost.store(true, Relaxed); // Later pictures build on this one.
                }
            }),
        )?;
        let shared = Shared {
            state: Mutex::new(State {
                encoder,
                last: None,
                repeats: 0,
            }),
            want_key_frame,
            heard: Mutex::new(Instant::now()),
            reported: AtomicBool::new(false),
            stopped: Notify::new(),
        };

        // SAFETY: all arguments are valid, and macOS copies or keeps what it needs beyond the calls.
        unsafe {
            let receiver: Retained<Receiver> = msg_send![super(Receiver::alloc().set_ivars(shared)), init];
            let content = shareable_content()?;
            let display = content
                .displays()
                .iter()
                .find(|d| d.displayID() == screen.id)
                .context("the display is gone")?;
            let filter = SCContentFilter::initWithDisplay_excludingWindows(SCContentFilter::alloc(), &display, &NSArray::new());
            let config = SCStreamConfiguration::new();
            config.setWidth(width as usize);
            config.setHeight(height as usize);
            config.setPixelFormat(kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange);
            config.setMinimumFrameInterval(CMTime::new(1, MAX_FRAMES_PER_SECOND));
            config.setQueueDepth(5); // One picture is kept for refreshing, and the encoder holds others briefly.
            let stream = SCStream::initWithFilter_configuration_delegate(
                SCStream::alloc(),
                &filter,
                &config,
                Some(ProtocolObject::from_ref(&*receiver)),
            );
            let queue = DispatchQueue::new("streamforge.capture", None);
            stream
                .addStreamOutput_type_sampleHandlerQueue_error(
                    ProtocolObject::from_ref(&*receiver),
                    SCStreamOutputType::Screen,
                    Some(&queue),
                )
                .map_err(|e| anyhow!("receiving the screen failed: {e}"))?;
            // From here on, an early return stops the stream.
            let capture = Self { stream, receiver };
            let (done, started) = sync_mpsc::channel();
            capture
                .stream
                .startCaptureWithCompletionHandler(Some(&RcBlock::new(move |error: *mut NSError| {
                    let _ = done.send(error.as_ref().map(|e| e.to_string()));
                })));
            if let Some(error) = started.recv_timeout(TIMEOUT).context("starting screen capture timed out")? {
                bail!("starting screen capture failed: {error}");
            }
            Ok(capture)
        }
    }

    pub fn request_key_frame(&self) {
        let shared = self.receiver.ivars();
        shared.want_key_frame.store(true, Relaxed);
        shared.refresh();
    }

    /// Call this every REFRESH_INTERVAL.
    pub fn refresh(&self) {
        self.receiver.ivars().refresh();
    }

    pub fn set_bitrate(&self, bits_per_second: u64) -> Result<()> {
        self.receiver.ivars().state().encoder.set_bitrate(bits_per_second)
    }

    /// How long ago macOS last reported on the screen, changed or not. It can stop for good
    /// without an error, when its capture service restarts.
    pub fn silent_for(&self) -> Duration {
        self.receiver.ivars().heard.lock().unwrap_or_else(PoisonError::into_inner).elapsed()
    }

    /// Whether macOS has reported anything since the start.
    pub fn has_reported(&self) -> bool {
        self.receiver.ivars().reported.load(Relaxed)
    }

    /// Waits until macOS ends the capture.
    pub async fn stopped(&self) {
        self.receiver.ivars().stopped.notified().await;
    }
}

impl Drop for Capture {
    fn drop(&mut self) {
        // The receiver must outlive the stream's last callback.
        let receiver = self.receiver.clone();
        let done = RcBlock::new(move |_: *mut NSError| {
            let _ = &receiver;
        });
        // SAFETY: the stream is valid, and it copies the block.
        unsafe { self.stream.stopCaptureWithCompletionHandler(Some(&done)) };
    }
}

fn shareable_content() -> Result<Retained<SCShareableContent>> {
    let (send, receive) = sync_mpsc::channel();
    let done = RcBlock::new(move |content: *mut SCShareableContent, error: *mut NSError| {
        // SAFETY: macOS passes valid objects or null.
        let result =
            unsafe { Retained::retain(content).ok_or_else(|| error.as_ref().map_or_else(|| "unknown error".into(), |e| e.to_string())) };
        let _ = send.send(result);
    });
    // SAFETY: macOS copies the block.
    unsafe { SCShareableContent::getShareableContentWithCompletionHandler(&done) };
    receive
        .recv_timeout(TIMEOUT)
        .context("listing the screen's content timed out")?
        .map_err(|e| anyhow!("listing the screen's content failed: {e}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(flavor = "multi_thread")]
    async fn captures_the_main_display() {
        if !CGPreflightScreenCaptureAccess() {
            eprintln!("skipped: screen recording is not allowed");
            return;
        }
        let screen = displays().unwrap().into_iter().find(|s| s.primary).unwrap();
        let (send, mut receive) = mpsc::channel(8);
        let capture = Capture::start(&screen, 2_000_000, send).unwrap();
        let next =
            async |receive: &mut mpsc::Receiver<Frame>| tokio::time::timeout(TIMEOUT, receive.recv()).await.expect("no picture").unwrap();
        let is_key = |f: &Frame| f.data.windows(5).any(|w| w[..4] == [0, 0, 0, 1] && w[4] & 31 == 5);
        assert!(is_key(&next(&mut receive).await));
        capture.request_key_frame();
        tokio::time::timeout(TIMEOUT, async { while !is_key(&next(&mut receive).await) {} })
            .await
            .expect("no key frame");
    }

    #[tokio::test(flavor = "multi_thread")]
    async fn macos_keeps_reporting() {
        if !CGPreflightScreenCaptureAccess() {
            eprintln!("skipped: screen recording is not allowed");
            return;
        }
        let screen = displays().unwrap().into_iter().find(|s| s.primary).unwrap();
        let (send, mut receive) = mpsc::channel(8);
        let capture = Capture::start(&screen, 2_000_000, send).unwrap();
        let (mut longest, mut pictures) = (Duration::ZERO, 0);
        for _ in 0..80 {
            tokio::time::sleep(Duration::from_millis(50)).await;
            while receive.try_recv().is_ok() {
                pictures += 1;
            }
            longest = longest.max(capture.silent_for());
        }
        println!("longest silence {longest:?}, {pictures} pictures");
        assert!(longest < SILENCE_LIMIT / 2, "macOS was silent for {longest:?}");
    }
}
