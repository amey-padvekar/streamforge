//! Everything that talks to macOS.

mod capture;
mod encode;
mod input;

pub use capture::{Capture, REFRESH_INTERVAL, SILENCE_LIMIT, Screen, displays};
pub use input::MacInjector;
