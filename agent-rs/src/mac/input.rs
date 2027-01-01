//! Posts mouse and keyboard events to macOS.

use crate::{
    control::Injector,
    keys::{self, Key},
};
use anyhow::{Result, ensure};
use objc2_core_foundation::CGPoint;
use objc2_core_graphics::{
    CGEvent, CGEventField, CGEventFlags, CGEventTapLocation, CGEventType, CGMouseButton, CGPreflightPostEventAccess,
    CGRequestPostEventAccess, CGScrollEventUnit,
};
use std::time::{Duration, Instant};

const DOUBLE_CLICK_TIME: Duration = Duration::from_millis(500);
const DOUBLE_CLICK_DISTANCE: f64 = 4.0;

pub struct SystemInjector {
    clicks: i64,
    last: Option<(u8, Instant, (f64, f64))>,
}

impl SystemInjector {
    pub fn new() -> Result<Self> {
        ensure!(
            CGPreflightPostEventAccess() || CGRequestPostEventAccess(),
            "input control is not allowed: enable it for this app in System Settings > Privacy & Security > Accessibility, then restart the agent"
        );
        Ok(Self { clicks: 0, last: None })
    }

    /// macOS leaves it to the sender to say which click of a double click this is.
    fn count_click(&mut self, button: u8, at: (f64, f64), now: Instant) {
        let again = self.last.is_some_and(|(b, time, (x, y))| {
            b == button
                && now - time <= DOUBLE_CLICK_TIME
                && (at.0 - x).abs() <= DOUBLE_CLICK_DISTANCE
                && (at.1 - y).abs() <= DOUBLE_CLICK_DISTANCE
        });
        self.clicks = if again { self.clicks + 1 } else { 1 };
        self.last = Some((button, now, at));
    }
}

impl Injector for SystemInjector {
    fn move_to(&mut self, (x, y): (f64, f64), held: u8) {
        let (kind, button) = match held {
            0 => (CGEventType::MouseMoved, CGMouseButton::Left),
            1 => (CGEventType::LeftMouseDragged, CGMouseButton::Left),
            2 => (CGEventType::RightMouseDragged, CGMouseButton::Right),
            _ => (CGEventType::OtherMouseDragged, CGMouseButton::Center),
        };
        post(CGEvent::new_mouse_event(None, kind, CGPoint { x, y }, button).as_deref());
    }

    fn button(&mut self, button: u8, down: bool, at: (f64, f64), modifiers: u8) {
        if down {
            self.count_click(button, at, Instant::now());
        }
        let (kind, which) = match (button, down) {
            (1, true) => (CGEventType::LeftMouseDown, CGMouseButton::Left),
            (1, false) => (CGEventType::LeftMouseUp, CGMouseButton::Left),
            (2, true) => (CGEventType::RightMouseDown, CGMouseButton::Right),
            (2, false) => (CGEventType::RightMouseUp, CGMouseButton::Right),
            (_, true) => (CGEventType::OtherMouseDown, CGMouseButton::Center),
            (_, false) => (CGEventType::OtherMouseUp, CGMouseButton::Center),
        };
        let event = CGEvent::new_mouse_event(None, kind, CGPoint { x: at.0, y: at.1 }, which);
        CGEvent::set_integer_value_field(event.as_deref(), CGEventField::MouseEventClickState, self.clicks);
        CGEvent::set_flags(event.as_deref(), flags(modifiers));
        post(event.as_deref());
    }

    fn wheel(&mut self, dx: i32, dy: i32) {
        // Browsers count down and right as positive; macOS counts up and left.
        post(CGEvent::new_scroll_wheel_event2(None, CGScrollEventUnit::Pixel, 2, -dy, -dx, 0).as_deref());
    }

    fn key(&mut self, key: Key, down: bool, modifiers: u8) {
        let event = CGEvent::new_keyboard_event(None, key.code, down);
        CGEvent::set_flags(event.as_deref(), flags(modifiers));
        post(event.as_deref());
    }
}

fn post(event: Option<&CGEvent>) {
    if event.is_none() {
        tracing::warn!("macOS did not create the input event");
        return;
    }
    CGEvent::post(CGEventTapLocation::HIDEventTap, event);
}

fn flags(modifiers: u8) -> CGEventFlags {
    [
        (keys::CTRL, CGEventFlags::MaskControl),
        (keys::ALT, CGEventFlags::MaskAlternate),
        (keys::SHIFT, CGEventFlags::MaskShift),
        (keys::META, CGEventFlags::MaskCommand),
    ]
    .into_iter()
    .filter(|(bit, _)| modifiers & bit != 0)
    .fold(CGEventFlags::empty(), |all, (_, flag)| all | flag)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn quick_clicks_in_one_place_count_up() {
        let mut m = SystemInjector { clicks: 0, last: None };
        let start = Instant::now();
        let mut click = |button, x, ms| {
            m.count_click(button, (x, 0.0), start + Duration::from_millis(ms));
            m.clicks
        };
        assert_eq!(click(1, 0.0, 0), 1);
        assert_eq!(click(1, 3.0, 200), 2);
        assert_eq!(click(1, 3.0, 400), 3);
        assert_eq!(click(2, 3.0, 500), 1);
        assert_eq!(click(2, 30.0, 600), 1);
        assert_eq!(click(2, 30.0, 1200), 1);
    }

    /// Moves the real pointer by one point and back: `cargo test moves_the_pointer -- --ignored`.
    #[test]
    #[ignore = "moves the real pointer"]
    fn moves_the_pointer() {
        let pointer = || CGEvent::location(CGEvent::new(None).as_deref());
        let mut injector = SystemInjector::new().unwrap();
        let start = pointer();
        let target = (if start.x >= 1.0 { start.x - 1.0 } else { start.x + 1.0 }, start.y);
        injector.move_to(target, 0);
        std::thread::sleep(Duration::from_millis(50));
        let moved = pointer();
        injector.move_to((start.x, start.y), 0);
        assert!((moved.x - target.0).abs() < 0.5, "pointer is at {moved:?}, expected {target:?}");
    }
}
