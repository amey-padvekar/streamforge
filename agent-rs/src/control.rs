//! Replays viewer input. Remembers what is held, so nothing stays pressed when a viewer disappears.

use crate::{
    keys::{self, Key},
    protocol::Input,
};
use std::collections::BTreeMap;

/// The furthest one wheel event can scroll, in pixels.
const MAX_WHEEL: f64 = 2000.0;

/// A rectangle on the desktop that spans all displays.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Area {
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

/// One screen of this computer.
#[derive(Clone, Debug, PartialEq)]
pub struct Screen {
    pub id: u32,
    pub name: String,
    pub area: Area,
    pub primary: bool,
}

/// Posts events to the operating system. Buttons: 0 none, 1 left, 2 right, 3 middle.
pub trait Injector {
    fn move_to(&mut self, at: (f64, f64), held: u8);
    fn button(&mut self, button: u8, down: bool, at: (f64, f64), modifiers: u8);
    fn wheel(&mut self, dx: i32, dy: i32);
    fn key(&mut self, key: Key, down: bool, modifiers: u8);
}

pub struct Controller<I> {
    injector: I,
    pointer: (f64, f64),
    keys: BTreeMap<String, Key>,
    buttons: [bool; 4],
}

impl<I: Injector> Controller<I> {
    pub fn new(injector: I) -> Self {
        Self {
            injector,
            pointer: (0.0, 0.0),
            keys: BTreeMap::new(),
            buttons: [false; 4],
        }
    }

    /// Replays one event on the display at `area`.
    pub fn handle(&mut self, event: Input, area: Area) {
        match event {
            Input::Move { x, y, buttons } => {
                self.point(x, y, area);
                // The viewer misses a release that happens outside its window.
                for button in 1..=3 {
                    if buttons & mask(button) == 0 {
                        self.button(button, false);
                    }
                }
                let held = (1..=3).find(|&b| self.buttons[usize::from(b)]).unwrap_or(0);
                self.injector.move_to(self.pointer, held);
            }
            Input::Button { button, down, x, y } => {
                self.point(x, y, area);
                self.button(button, down);
            }
            Input::Wheel { dx, dy } => {
                let limit = |v: f64| v.clamp(-MAX_WHEEL, MAX_WHEEL) as i32;
                self.injector.wheel(limit(dx), limit(dy));
            }
            Input::Key { code, down } => self.key(code, down),
            Input::SelectDisplay { .. } => {}
        }
    }

    /// Lets go of every held key and button.
    pub fn release_all(&mut self) {
        for code in self.keys.keys().cloned().collect::<Vec<_>>() {
            self.key(code, false);
        }
        for button in 1..=3 {
            self.button(button, false);
        }
    }

    fn point(&mut self, x: f64, y: f64, area: Area) {
        self.pointer = (
            area.x + (x * area.width).floor().min(area.width - 1.0),
            area.y + (y * area.height).floor().min(area.height - 1.0),
        );
    }

    fn button(&mut self, button: u8, down: bool) {
        let held = &mut self.buttons[usize::from(button)];
        if button == 0 || *held == down {
            return;
        }
        *held = down;
        self.injector.button(button, down, self.pointer, self.modifiers());
    }

    fn key(&mut self, code: String, down: bool) {
        let Some(key) = keys::lookup(&code) else { return };
        if down {
            self.keys.insert(code, key); // Repeats while held are passed on.
        } else if self.keys.remove(&code).is_none() {
            return;
        }
        self.injector.key(key, down, self.modifiers());
    }

    fn modifiers(&self) -> u8 {
        self.keys.values().fold(0, |all, key| all | key.modifier)
    }
}

/// The bit for a button in a viewer's list of held buttons.
fn mask(button: u8) -> u8 {
    1 << (button - 1)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn code(name: &str) -> u16 {
        crate::keys::lookup(name).unwrap().code
    }

    #[derive(Default)]
    struct Recorder(Vec<String>);

    impl Injector for Recorder {
        fn move_to(&mut self, at: (f64, f64), held: u8) {
            self.0.push(format!("move {at:?} held {held}"));
        }
        fn button(&mut self, button: u8, down: bool, _: (f64, f64), modifiers: u8) {
            self.0.push(format!("button {button} {down} mods {modifiers}"));
        }
        fn wheel(&mut self, dx: i32, dy: i32) {
            self.0.push(format!("wheel {dx} {dy}"));
        }
        fn key(&mut self, key: Key, down: bool, modifiers: u8) {
            self.0.push(format!("key {} {down} mods {modifiers}", key.code));
        }
    }

    const AREA: Area = Area {
        x: 1000.0,
        y: 50.0,
        width: 200.0,
        height: 100.0,
    };

    fn run(events: impl IntoIterator<Item = Input>) -> Controller<Recorder> {
        let mut c = Controller::new(Recorder::default());
        events.into_iter().for_each(|e| c.handle(e, AREA));
        c
    }

    fn key(code: &str, down: bool) -> Input {
        Input::Key { code: code.into(), down }
    }

    #[test]
    fn pointer_maps_onto_the_display() {
        let at = |v| Input::Move { x: v, y: v, buttons: 0 };
        let c = run([at(0.0), at(0.5), at(1.0)]);
        assert_eq!(
            c.injector.0,
            [
                "move (1000.0, 50.0) held 0",
                "move (1100.0, 100.0) held 0",
                "move (1199.0, 149.0) held 0"
            ]
        );
    }

    #[test]
    fn move_releases_a_button_the_viewer_let_go() {
        let at = |buttons| Input::Move { x: 0.0, y: 0.0, buttons };
        let c = run([
            Input::Button {
                button: 2,
                down: true,
                x: 0.0,
                y: 0.0,
            },
            at(2),
            at(0),
        ]);
        assert_eq!(
            c.injector.0,
            [
                "button 2 true mods 0",
                "move (1000.0, 50.0) held 2",
                "button 2 false mods 0",
                "move (1000.0, 50.0) held 0"
            ]
        );
    }

    #[test]
    fn keys_carry_held_modifiers() {
        let c = run([
            key("ShiftLeft", true),
            key("KeyA", true),
            key("KeyA", false),
            key("ShiftLeft", false),
        ]);
        assert_eq!(
            c.injector.0,
            [
                format!("key {} true mods 4", code("ShiftLeft")),
                format!("key {} true mods 4", code("KeyA")),
                format!("key {} false mods 4", code("KeyA")),
                format!("key {} false mods 0", code("ShiftLeft"))
            ]
        );
    }

    #[test]
    fn unknown_keys_and_stray_releases_do_nothing() {
        let c = run([
            key("LaunchMail", true),
            key("KeyA", false),
            Input::Button {
                button: 1,
                down: false,
                x: 0.0,
                y: 0.0,
            },
        ]);
        assert!(c.injector.0.is_empty());
    }

    #[test]
    fn wheel_is_limited() {
        assert_eq!(run([Input::Wheel { dx: -3.0, dy: 1e300 }]).injector.0, ["wheel -3 2000"]);
    }

    #[test]
    fn release_all_lets_go_once() {
        let mut c = run([
            key("KeyA", true),
            Input::Button {
                button: 1,
                down: true,
                x: 0.0,
                y: 0.0,
            },
        ]);
        c.injector.0.clear();
        c.release_all();
        c.release_all();
        assert_eq!(
            c.injector.0,
            [format!("key {} false mods 0", code("KeyA")), "button 1 false mods 0".to_owned()]
        );
    }
}
