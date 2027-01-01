//! Posts mouse and keyboard events to Windows.
//!
//! Windows ignores them while a window with more rights is in front, such as an administrator prompt.

use crate::{control::Injector, keys::Key};
use anyhow::Result;
use windows::Win32::UI::{
    Input::KeyboardAndMouse::{
        INPUT, INPUT_0, INPUT_KEYBOARD, INPUT_MOUSE, KEYBD_EVENT_FLAGS, KEYBDINPUT, KEYEVENTF_EXTENDEDKEY, KEYEVENTF_KEYUP,
        KEYEVENTF_SCANCODE, MOUSE_EVENT_FLAGS, MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_HWHEEL, MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP,
        MOUSEEVENTF_MIDDLEDOWN, MOUSEEVENTF_MIDDLEUP, MOUSEEVENTF_MOVE, MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP,
        MOUSEEVENTF_VIRTUALDESK, MOUSEEVENTF_WHEEL, MOUSEINPUT, SendInput, VIRTUAL_KEY,
    },
    WindowsAndMessaging::{GetSystemMetrics, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN},
};

const MOVE: MOUSE_EVENT_FLAGS = MOUSE_EVENT_FLAGS(MOUSEEVENTF_MOVE.0 | MOUSEEVENTF_ABSOLUTE.0 | MOUSEEVENTF_VIRTUALDESK.0);

pub struct SystemInjector;

impl SystemInjector {
    pub fn new() -> Result<Self> {
        Ok(Self)
    }
}

impl Injector for SystemInjector {
    fn move_to(&mut self, at: (f64, f64), _held: u8) {
        mouse(at, 0, MOVE);
    }

    fn button(&mut self, button: u8, down: bool, at: (f64, f64), _modifiers: u8) {
        let flag = match (button, down) {
            (1, true) => MOUSEEVENTF_LEFTDOWN,
            (1, false) => MOUSEEVENTF_LEFTUP,
            (2, true) => MOUSEEVENTF_RIGHTDOWN,
            (2, false) => MOUSEEVENTF_RIGHTUP,
            (_, true) => MOUSEEVENTF_MIDDLEDOWN,
            (_, false) => MOUSEEVENTF_MIDDLEUP,
        };
        mouse(at, 0, MOVE | flag);
    }

    fn wheel(&mut self, dx: i32, dy: i32) {
        // One notch is 120 units here and about 100 pixels in browsers. Up is positive.
        if dy != 0 {
            mouse((0.0, 0.0), -dy * 120 / 100, MOUSEEVENTF_WHEEL);
        }
        if dx != 0 {
            mouse((0.0, 0.0), dx * 120 / 100, MOUSEEVENTF_HWHEEL);
        }
    }

    fn key(&mut self, key: Key, down: bool, _modifiers: u8) {
        let mut flags = KEYEVENTF_SCANCODE;
        if key.code & 0xe000 != 0 {
            flags |= KEYEVENTF_EXTENDEDKEY;
        }
        if !down {
            flags |= KEYEVENTF_KEYUP;
        }
        send(INPUT {
            r#type: INPUT_KEYBOARD,
            Anonymous: INPUT_0 {
                ki: KEYBDINPUT {
                    wVk: VIRTUAL_KEY(0),
                    wScan: key.code & 0xff,
                    dwFlags: KEYBD_EVENT_FLAGS(flags.0),
                    ..Default::default()
                },
            },
        });
    }
}

fn mouse(at: (f64, f64), data: i32, flags: MOUSE_EVENT_FLAGS) {
    // SAFETY: these calls only read settings.
    let [x, y, width, height] = [SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN]
        .map(|index| f64::from(unsafe { GetSystemMetrics(index) }));
    send(INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx: absolute(at.0, x, width),
                dy: absolute(at.1, y, height),
                mouseData: data as u32,
                dwFlags: flags,
                ..Default::default()
            },
        },
    });
}

/// Converts a desktop position to the 0 to 65535 range that SendInput uses for all displays together.
fn absolute(value: f64, origin: f64, size: f64) -> i32 {
    ((value - origin) * 65535.0 / (size - 1.0).max(1.0)).round() as i32
}

fn send(input: INPUT) {
    // SAFETY: `input` is complete, and its size is right.
    if unsafe { SendInput(&[input], size_of::<INPUT>() as i32) } == 0 {
        tracing::debug!("Windows refused an input event");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn covers_all_displays() {
        assert_eq!(absolute(-1920.0, -1920.0, 3840.0), 0);
        assert_eq!(absolute(1919.0, -1920.0, 3840.0), 65535);
        assert_eq!(absolute(0.0, 0.0, 0.0), 0);
    }
}
