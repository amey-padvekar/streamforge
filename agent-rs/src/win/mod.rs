//! Everything that talks to Windows.

mod capture;
mod encode;
mod input;

pub use capture::{Capture, REFRESH_INTERVAL, SILENCE_LIMIT, displays};
pub use input::SystemInjector;
