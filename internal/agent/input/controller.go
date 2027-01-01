// Package input replays viewer mouse and keyboard events on this computer.
package input

import (
	"image"
	"log/slog"
	"sync"

	"streamforge/internal/protocol"
)

// maxWheelDelta limits how far one wheel event can scroll, in pixels.
const maxWheelDelta = 2000

// injector posts events to the operating system. Points are in desktop coordinates.
type injector interface {
	move(p image.Point, held protocol.MouseButton) error
	button(b protocol.MouseButton, down bool, p image.Point, mods protocol.KeyModifiers) error
	wheel(dx, dy int) error
	key(k keyCode, down bool, mods protocol.KeyModifiers) error
}

// Controller turns INPUT events into operating system events. It remembers what
// is held down, so nothing stays pressed when a viewer disappears.
type Controller struct {
	injector injector
	area     func() (image.Rectangle, error) // The display viewers see.

	mu      sync.Mutex
	pointer image.Point
	keys    map[string]keyCode
	buttons map[protocol.MouseButton]bool
}

// NewController returns a controller for the display that area reports.
// It fails when this computer does not allow or support input.
func NewController(area func() (image.Rectangle, error)) (*Controller, error) {
	injector, err := newInjector()
	if err != nil {
		return nil, err
	}
	return &Controller{injector: injector, area: area}, nil
}

// Handle replays one mouse or keyboard event. Other events are ignored.
func (c *Controller) Handle(in protocol.InputEnvelope) {
	c.mu.Lock()
	defer c.mu.Unlock()

	switch {
	case in.Mouse != nil:
		c.mouse(in.EventType, *in.Mouse)
	case in.Wheel != nil:
		check(c.injector.wheel(wheelDelta(in.Wheel.DeltaX), wheelDelta(in.Wheel.DeltaY)))
	case in.Key != nil:
		c.key(in.Key.Code, in.EventType == protocol.InputEventKeyDown)
	}
}

// ReleaseAll lets go of every held key and button.
func (c *Controller) ReleaseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for code := range c.keys {
		c.key(code, false)
	}
	for button := range c.buttons {
		c.button(button, false)
	}
}

func (c *Controller) mouse(event protocol.InputEventType, m protocol.MousePayload) {
	area, err := c.area()
	if err != nil {
		check(err)
		return
	}
	c.pointer = area.Min.Add(image.Pt(
		min(int(m.XNorm*float64(area.Dx())), area.Dx()-1),
		min(int(m.YNorm*float64(area.Dy())), area.Dy()-1),
	))

	switch event {
	case protocol.InputEventMouseDown:
		c.button(m.Button, true)
	case protocol.InputEventMouseUp:
		c.button(m.Button, false)
	case protocol.InputEventMouseMove:
		// The viewer misses a release that happens outside its window.
		for button := range c.buttons {
			if m.ButtonsMask&maskOf(button) == 0 {
				c.button(button, false)
			}
		}
		held := protocol.MouseButtonNone
		for button := range c.buttons {
			held = button
		}
		check(c.injector.move(c.pointer, held))
	}
}

func (c *Controller) button(b protocol.MouseButton, down bool) {
	if b == protocol.MouseButtonNone || c.buttons[b] == down {
		return
	}
	if down {
		if c.buttons == nil {
			c.buttons = make(map[protocol.MouseButton]bool)
		}
		c.buttons[b] = true
	} else {
		delete(c.buttons, b)
	}
	check(c.injector.button(b, down, c.pointer, c.modifiers()))
}

func (c *Controller) key(code string, down bool) {
	k, known := keyCodes[code]
	_, held := c.keys[code]
	if !known || (!down && !held) {
		return
	}
	if down { // Repeats while held are passed on.
		if c.keys == nil {
			c.keys = make(map[string]keyCode)
		}
		c.keys[code] = k
	} else {
		delete(c.keys, code)
	}
	check(c.injector.key(k, down, c.modifiers()))
}

func (c *Controller) modifiers() (mods protocol.KeyModifiers) {
	for _, k := range c.keys {
		mods |= k.modifier
	}
	return mods
}

func maskOf(b protocol.MouseButton) protocol.MouseButtonsMask {
	switch b {
	case protocol.MouseButtonLeft:
		return protocol.MouseButtonsMaskLeft
	case protocol.MouseButtonRight:
		return protocol.MouseButtonsMaskRight
	default:
		return protocol.MouseButtonsMaskMiddle
	}
}

func wheelDelta(v float64) int { return int(max(-maxWheelDelta, min(maxWheelDelta, v))) }

func check(err error) {
	if err != nil {
		slog.Warn("input event failed", "role", "agent", "packetType", "input", "errorCategory", "internal", "error", err)
	}
}
