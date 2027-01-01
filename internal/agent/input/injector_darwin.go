//go:build darwin && cgo

package input

/*
#cgo LDFLAGS: -framework ApplicationServices
#include "injector_darwin.h"
*/
import "C"

import (
	"errors"
	"image"
	"time"

	"streamforge/internal/protocol"
)

const (
	doubleClickTime     = 500 * time.Millisecond
	doubleClickDistance = 4
)

var errPost = errors.New("macOS did not create the input event")

// macInjector counts clicks itself, because macOS only does that for real mice.
type macInjector struct {
	clicks     int
	lastButton protocol.MouseButton
	lastDown   time.Time
	lastPoint  image.Point
}

func newInjector() (injector, error) {
	if !C.sfCanPostEvents() {
		return nil, errors.New("input control is not allowed: enable it for this app in System Settings > Privacy & Security > Accessibility, then restart the agent")
	}
	return &macInjector{}, nil
}

func (m *macInjector) move(p image.Point, held protocol.MouseButton) error {
	return result(C.sfMove(C.double(p.X), C.double(p.Y), C.int(held)))
}

func (m *macInjector) button(b protocol.MouseButton, down bool, p image.Point, mods protocol.KeyModifiers) error {
	if down {
		m.countClick(b, p, time.Now())
	}
	return result(C.sfButton(C.int(b), C.bool(down), C.double(p.X), C.double(p.Y), C.int(m.clicks), C.int(mods)))
}

func (m *macInjector) countClick(b protocol.MouseButton, p image.Point, now time.Time) {
	near := image.Rectangle{Min: m.lastPoint, Max: m.lastPoint.Add(image.Pt(1, 1))}.Inset(-doubleClickDistance)
	if b == m.lastButton && now.Sub(m.lastDown) <= doubleClickTime && p.In(near) {
		m.clicks++
	} else {
		m.clicks = 1
	}
	m.lastButton, m.lastDown, m.lastPoint = b, now, p
}

func (m *macInjector) wheel(dx, dy int) error { return result(C.sfWheel(C.int(dx), C.int(dy))) }

func (m *macInjector) key(k keyCode, down bool, mods protocol.KeyModifiers) error {
	if k.mac == noMacKey {
		return nil
	}
	return result(C.sfKey(C.uint16_t(k.mac), C.bool(down), C.int(mods)))
}

func result(ok C.bool) error {
	if !ok {
		return errPost
	}
	return nil
}
