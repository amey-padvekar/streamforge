//! Screen capture with Windows.Graphics.Capture, straight into the encoder.
//! One thread does all the work of a capture, because these Windows objects should not move between threads.

use super::encode::Encoder;
use crate::{
    control::{Area, Screen},
    nv12,
    publish::Frame,
};
use anyhow::{Context, Result, anyhow, ensure};
use std::{
    slice,
    sync::{
        Arc, Mutex, Once, PoisonError,
        atomic::{AtomicBool, Ordering::Relaxed},
        mpsc as sync_mpsc,
    },
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};
use tokio::sync::{Notify, mpsc};
use windows::{
    Graphics::{
        Capture::{Direct3D11CaptureFramePool, GraphicsCaptureItem, GraphicsCaptureSession},
        DirectX::{Direct3D11::IDirect3DDevice, DirectXPixelFormat},
        SizeInt32,
    },
    Win32::{
        Foundation::{HMODULE, LPARAM, RECT},
        Graphics::{
            Direct3D::{D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP},
            Direct3D11::{
                D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_MAP_READ, D3D11_MAPPED_SUBRESOURCE, D3D11_SDK_VERSION,
                D3D11_TEXTURE2D_DESC, D3D11_USAGE_STAGING, D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D,
            },
            Dxgi::IDXGIDevice,
            Gdi::{EnumDisplayMonitors, GetMonitorInfoW, HDC, HMONITOR, MONITORINFO},
        },
        Media::MediaFoundation::{MF_VERSION, MFSTARTUP_LITE, MFStartup},
        System::{
            Com::{COINIT_MULTITHREADED, CoInitializeEx},
            WinRT::{
                Direct3D11::{CreateDirect3D11DeviceFromDXGIDevice, IDirect3DDxgiInterfaceAccess},
                Graphics::Capture::IGraphicsCaptureItemInterop,
            },
        },
        UI::{
            HiDpi::{DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, SetProcessDpiAwarenessContext},
            WindowsAndMessaging::MONITORINFOF_PRIMARY,
        },
    },
    core::{BOOL, Interface, factory},
};

const TIMEOUT: Duration = Duration::from_secs(10);
const FRAMES_PER_SECOND: u32 = 30;

/// A capture that is silent for longer has died.
pub const SILENCE_LIMIT: Duration = Duration::from_secs(5);

/// How often `Capture::refresh` must run.
pub const REFRESH_INTERVAL: Duration = Duration::from_millis(100);
/// Movement blurs the picture at low bit rates. Repeating the last one this often makes it sharp again.
const REPEATS: u32 = 10;
const TURNS_PER_REPEAT: u32 = 3;

/// Lists the active displays, in real pixels.
pub fn displays() -> Result<Vec<Screen>> {
    static REAL_PIXELS: Once = Once::new();
    REAL_PIXELS.call_once(|| {
        // SAFETY: the value is a constant.
        if let Err(error) = unsafe { SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2) } {
            tracing::warn!(%error, "sizes may be wrong on scaled displays");
        }
    });

    unsafe extern "system" fn add(monitor: HMONITOR, _: HDC, _: *mut RECT, list: LPARAM) -> BOOL {
        // SAFETY: `list` is the vector below, which outlives the enumeration.
        unsafe { (*(list.0 as *mut Vec<HMONITOR>)).push(monitor) };
        true.into()
    }
    let mut monitors: Vec<HMONITOR> = Vec::new();
    // SAFETY: `add` has the right type and only uses `monitors` during the call.
    let listed = unsafe { EnumDisplayMonitors(None, None, Some(add), LPARAM(&raw mut monitors as isize)) };
    ensure!(listed.as_bool(), "listing displays failed");
    let screens = monitors.into_iter().enumerate().filter_map(|(i, monitor)| {
        let mut info = MONITORINFO {
            cbSize: size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        // SAFETY: `info` knows its own size. The call fails when the display was just unplugged.
        unsafe { GetMonitorInfoW(monitor, &mut info) }.as_bool().then(|| {
            let bounds = info.rcMonitor;
            Screen {
                id: monitor.0 as usize as u32, // Windows only uses the lower half of handles.
                name: format!("Display {}", i + 1),
                area: Area {
                    x: bounds.left.into(),
                    y: bounds.top.into(),
                    width: (bounds.right - bounds.left).into(),
                    height: (bounds.bottom - bounds.top).into(),
                },
                primary: info.dwFlags & MONITORINFOF_PRIMARY != 0,
            }
        })
    });
    Ok(screens.filter(|s| s.area.width >= 2.0 && s.area.height >= 2.0).collect())
}

enum Command {
    KeyFrame,
    Bitrate(u64),
}

/// A running capture of one display. Stops when dropped.
pub struct Capture {
    commands: Option<sync_mpsc::Sender<Command>>, // The thread ends when this is gone.
    thread: Option<JoinHandle<()>>,
    shared: Arc<Shared>,
}

struct Shared {
    heard: Mutex<Instant>,
    reported: AtomicBool,
    /// Signalled when the capture ends by itself, for example because the display was unplugged.
    stopped: Notify,
}

impl Capture {
    /// Starts sending a display to `frames`. Blocks until Windows confirms.
    pub fn start(screen: &Screen, bits_per_second: u64, frames: mpsc::Sender<Frame>) -> Result<Self> {
        let shared = Arc::new(Shared {
            heard: Mutex::new(Instant::now()),
            reported: AtomicBool::new(false),
            stopped: Notify::new(),
        });
        let (commands, received) = sync_mpsc::channel();
        let (ready, started) = sync_mpsc::channel();
        let (state, id) = (shared.clone(), screen.id);
        let thread = thread::Builder::new().name("capture".into()).spawn(move || {
            let mut worker = match Worker::new(id, bits_per_second, frames) {
                Ok(worker) => worker,
                Err(error) => {
                    let _ = ready.send(Err(error));
                    return;
                }
            };
            let _ = ready.send(Ok(()));
            if let Err(error) = worker.run(&received, &state) {
                tracing::warn!(error = format!("{error:#}"), "screen capture ended");
                state.stopped.notify_one();
            }
        })?;
        started.recv_timeout(TIMEOUT).context("starting screen capture timed out")??;
        Ok(Self {
            commands: Some(commands),
            thread: Some(thread),
            shared,
        })
    }

    fn tell(&self, command: Command) {
        if let Some(commands) = &self.commands {
            let _ = commands.send(command); // Fails when the capture has ended, which `stopped` reports.
        }
    }

    pub fn request_key_frame(&self) {
        self.tell(Command::KeyFrame);
    }

    /// The capture thread repeats pictures by itself.
    pub fn refresh(&self) {}

    pub fn set_bitrate(&self, bits_per_second: u64) -> Result<()> {
        self.tell(Command::Bitrate(bits_per_second));
        Ok(())
    }

    /// How long ago the capture thread last asked Windows for a picture.
    pub fn silent_for(&self) -> Duration {
        self.shared.heard.lock().unwrap_or_else(PoisonError::into_inner).elapsed()
    }

    /// Whether the capture thread has run since the start.
    pub fn has_reported(&self) -> bool {
        self.shared.reported.load(Relaxed)
    }

    /// Returns when the capture ended by itself.
    pub async fn stopped(&self) {
        self.shared.stopped.notified().await;
    }
}

impl Drop for Capture {
    fn drop(&mut self) {
        self.commands = None;
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

struct Worker {
    context: ID3D11DeviceContext,
    device: ID3D11Device,
    session: GraphicsCaptureSession,
    pool: Direct3D11CaptureFramePool,
    size: SizeInt32,
    readable: Option<ID3D11Texture2D>,
    video: (u32, u32, usize),
    picture: Vec<u8>, // Empty until the first one arrives.
    encoder: Encoder,
    frames: mpsc::Sender<Frame>,
    want_key_frame: bool,
}

impl Worker {
    fn new(id: u32, bits_per_second: u64, frames: mpsc::Sender<Frame>) -> Result<Self> {
        // SAFETY: all arguments are valid, and every object stays on this thread.
        unsafe {
            // Both are left running: other captures may need them, and the process ends with the agent.
            CoInitializeEx(None, COINIT_MULTITHREADED).ok().context("starting COM")?;
            MFStartup(MF_VERSION, MFSTARTUP_LITE)
                .context("starting Media Foundation; N editions of Windows need the Media Feature Pack")?;

            let (mut device, mut context) = (None, None);
            let mut open = |driver| {
                D3D11CreateDevice(
                    None,
                    driver,
                    HMODULE::default(),
                    D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                    None,
                    D3D11_SDK_VERSION,
                    Some(&mut device),
                    None,
                    Some(&mut context),
                )
            };
            // Virtual machines often have no graphics card. Windows can do its work on the processor.
            open(D3D_DRIVER_TYPE_HARDWARE)
                .or_else(|_| open(D3D_DRIVER_TYPE_WARP))
                .context("starting graphics")?;
            let (device, context) = device.zip(context).context("no graphics card")?;
            let graphics: IDirect3DDevice = CreateDirect3D11DeviceFromDXGIDevice(&device.cast::<IDXGIDevice>()?)?.cast()?;

            let item: GraphicsCaptureItem = factory::<GraphicsCaptureItem, IGraphicsCaptureItemInterop>()?
                .CreateForMonitor(HMONITOR(id as usize as *mut _))
                .context("the display is gone")?;
            let size = item.Size()?;
            let video = nv12::video_size(size.Width as u32, size.Height as u32);
            let encoder = Encoder::new(video.0, video.1, FRAMES_PER_SECOND, bits_per_second)?;
            let pool = Direct3D11CaptureFramePool::CreateFreeThreaded(&graphics, DirectXPixelFormat::B8G8R8A8UIntNormalized, 2, size)?;
            let session = pool.CreateCaptureSession(&item)?;
            session.StartCapture().context("starting screen capture")?;
            Ok(Self {
                context,
                device,
                session,
                pool,
                size,
                readable: None,
                video,
                picture: Vec::new(),
                encoder,
                frames,
                want_key_frame: true,
            })
        }
    }

    /// Runs until the capture is dropped, or fails.
    fn run(&mut self, commands: &sync_mpsc::Receiver<Command>, shared: &Shared) -> Result<()> {
        let turn = Duration::from_secs(1) / FRAMES_PER_SECOND;
        let mut next = Instant::now();
        let mut since_change = 0u32;
        loop {
            loop {
                match commands.try_recv() {
                    Ok(Command::KeyFrame) => self.want_key_frame = true,
                    Ok(Command::Bitrate(bits)) => self.encoder.set_bitrate(bits)?,
                    Err(sync_mpsc::TryRecvError::Empty) => break,
                    Err(sync_mpsc::TryRecvError::Disconnected) => return Ok(()),
                }
            }
            let captured = Instant::now();
            let changed = self.take_picture()?;
            *shared.heard.lock().unwrap_or_else(PoisonError::into_inner) = captured;
            shared.reported.store(true, Relaxed);

            since_change = if changed { 0 } else { since_change.saturating_add(1) };
            let repeat = since_change <= REPEATS * TURNS_PER_REPEAT && since_change.is_multiple_of(TURNS_PER_REPEAT);
            if !self.picture.is_empty() && (changed || repeat || self.want_key_frame) {
                self.send(captured)?;
            }
            next = (next + turn).max(captured); // Does not try to catch up after a slow turn.
            thread::sleep(next.saturating_duration_since(Instant::now()));
        }
    }

    /// Reads the newest picture, and reports whether there was one. Windows only sends them when something changed.
    fn take_picture(&mut self) -> Result<bool> {
        let mut newest = None;
        loop {
            match self.pool.TryGetNextFrame() {
                Ok(frame) => newest = Some(frame),
                Err(error) if error.code().is_ok() => break, // No more pictures.
                Err(error) => return Err(error).context("reading the screen"),
            }
        }
        let Some(frame) = newest else { return Ok(false) };
        ensure!(frame.ContentSize()? == self.size, "the display changed its size"); // The agent starts a new capture.
        // SAFETY: the texture is only read while mapped, within the size that Windows reports.
        unsafe {
            let texture: ID3D11Texture2D = frame.Surface()?.cast::<IDirect3DDxgiInterfaceAccess>()?.GetInterface()?;
            if self.readable.is_none() {
                let mut description = D3D11_TEXTURE2D_DESC::default();
                texture.GetDesc(&mut description);
                description.Usage = D3D11_USAGE_STAGING;
                description.CPUAccessFlags = D3D11_CPU_ACCESS_READ.0 as u32;
                description.BindFlags = 0;
                description.MiscFlags = 0;
                self.device.CreateTexture2D(&description, None, Some(&mut self.readable))?;
            }
            let readable = self.readable.as_ref().context("no memory for the picture")?;
            self.context.CopyResource(readable, &texture);
            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            self.context
                .Map(readable, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .context("reading the picture")?;
            let stride = mapped.RowPitch as usize;
            let pixels = slice::from_raw_parts(mapped.pData.cast::<u8>(), stride * self.size.Height as usize);
            let (width, height, step) = self.video;
            nv12::convert(pixels, stride, width as usize, height as usize, step, &mut self.picture);
            self.context.Unmap(readable, 0);
        }
        let _ = frame.Close(); // Gives the picture's memory back.
        Ok(true)
    }

    fn send(&mut self, captured: Instant) -> Result<()> {
        let data = self.encoder.encode(&self.picture, self.want_key_frame)?;
        if data.is_empty() {
            return Ok(());
        }
        self.want_key_frame = false;
        let frame = Frame {
            data: data.into(),
            captured,
        };
        if let Err(error) = self.frames.try_send(frame).map_err(|_| anyhow!("the network is behind")) {
            tracing::debug!(%error, "picture lost");
            self.want_key_frame = true; // Later pictures build on this one.
        }
        Ok(())
    }
}

impl Drop for Worker {
    fn drop(&mut self) {
        let _ = self.session.Close();
        let _ = self.pool.Close();
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::h264::has_settings;

    #[tokio::test]
    #[ignore = "needs a Windows desktop, and captures it: cargo test captures -- --ignored"]
    async fn captures_the_main_display() {
        let screens = displays().unwrap();
        let screen = screens.iter().find(|s| s.primary).expect("no main display");
        let (frames, mut received) = mpsc::channel(8);
        let capture = Capture::start(screen, 4_000_000, frames).unwrap();
        let first = tokio::time::timeout(TIMEOUT, received.recv()).await.unwrap().unwrap();
        assert!(has_settings(&first.data));
        while received.try_recv().is_ok() {}
        capture.request_key_frame();
        let again = tokio::time::timeout(TIMEOUT, async { while !has_settings(&received.recv().await.unwrap().data) {} });
        again.await.expect("no key frame when asked");
    }
}
