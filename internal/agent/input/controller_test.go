package input

import (
	"errors"
	"fmt"
	"image"
	"reflect"
	"testing"

	"streamforge/internal/protocol"
)

type fakeInjector struct{ calls []string }

func (f *fakeInjector) move(p image.Point, held protocol.MouseButton) error {
	f.calls = append(f.calls, fmt.Sprintf("move %v held=%d", p, held))
	return nil
}
func (f *fakeInjector) button(b protocol.MouseButton, down bool, p image.Point, mods protocol.KeyModifiers) error {
	f.calls = append(f.calls, fmt.Sprintf("button %d %t %v mods=%d", b, down, p, mods))
	return nil
}
func (f *fakeInjector) wheel(dx, dy int) error {
	f.calls = append(f.calls, fmt.Sprintf("wheel %d %d", dx, dy))
	return nil
}
func (f *fakeInjector) key(k keyCode, down bool, mods protocol.KeyModifiers) error {
	f.calls = append(f.calls, fmt.Sprintf("key %d %t mods=%d", k.scan, down, mods))
	return nil
}

func (f *fakeInjector) want(t *testing.T, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("injected %q, want %q", f.calls, want)
	}
	f.calls = nil
}

// newTest controls a 200x100 display whose top-left corner is at (1000, 50).
func newTest() (*Controller, *fakeInjector) {
	f := &fakeInjector{}
	return &Controller{injector: f, area: func() (image.Rectangle, error) { return image.Rect(1000, 50, 1200, 150), nil }}, f
}

func mouse(t protocol.InputEventType, x, y float64, b protocol.MouseButton, mask protocol.MouseButtonsMask) protocol.InputEnvelope {
	return protocol.InputEnvelope{EventType: t, Mouse: &protocol.MousePayload{XNorm: x, YNorm: y, Button: b, ButtonsMask: mask}}
}

func key(t protocol.InputEventType, code string) protocol.InputEnvelope {
	return protocol.InputEnvelope{EventType: t, Key: &protocol.KeyPayload{Code: code}}
}

func TestHandle_MapsPointerOntoDisplay(t *testing.T) {
	c, f := newTest()
	c.Handle(mouse(protocol.InputEventMouseMove, 0, 0, 0, 0))
	c.Handle(mouse(protocol.InputEventMouseMove, 0.5, 0.5, 0, 0))
	c.Handle(mouse(protocol.InputEventMouseMove, 1, 1, 0, 0))
	f.want(t, "move (1000,50) held=0", "move (1100,100) held=0", "move (1199,149) held=0")
}

func TestHandle_MoveReleasesButtonTheViewerLetGo(t *testing.T) {
	c, f := newTest()
	c.Handle(mouse(protocol.InputEventMouseDown, 0, 0, protocol.MouseButtonLeft, protocol.MouseButtonsMaskLeft))
	c.Handle(mouse(protocol.InputEventMouseMove, 0, 0, 0, protocol.MouseButtonsMaskLeft))
	c.Handle(mouse(protocol.InputEventMouseMove, 0, 0, 0, 0))
	f.want(t, "button 1 true (1000,50) mods=0", "move (1000,50) held=1", "button 1 false (1000,50) mods=0", "move (1000,50) held=0")
}

func TestHandle_KeysCarryHeldModifiers(t *testing.T) {
	c, f := newTest()
	c.Handle(key(protocol.InputEventKeyDown, "ShiftLeft"))
	c.Handle(key(protocol.InputEventKeyDown, "KeyA"))
	c.Handle(key(protocol.InputEventKeyUp, "KeyA"))
	c.Handle(key(protocol.InputEventKeyUp, "ShiftLeft"))
	f.want(t, "key 42 true mods=4", "key 30 true mods=4", "key 30 false mods=4", "key 42 false mods=0")
}

func TestHandle_IgnoresUnknownKeysAndStrayReleases(t *testing.T) {
	c, f := newTest()
	c.Handle(key(protocol.InputEventKeyDown, "LaunchMail"))
	c.Handle(key(protocol.InputEventKeyUp, "KeyA"))
	c.Handle(mouse(protocol.InputEventMouseUp, 0, 0, protocol.MouseButtonLeft, 0))
	c.Handle(mouse(protocol.InputEventMouseDown, 0, 0, protocol.MouseButtonNone, 0))
	f.want(t)
}

func TestHandle_LimitsWheel(t *testing.T) {
	c, f := newTest()
	c.Handle(protocol.InputEnvelope{EventType: protocol.InputEventMouseWheel, Wheel: &protocol.WheelPayload{DeltaX: -3, DeltaY: 1e300}})
	f.want(t, fmt.Sprintf("wheel -3 %d", maxWheelDelta))
}

func TestReleaseAll_LetsGoOfEverythingOnce(t *testing.T) {
	c, f := newTest()
	c.Handle(key(protocol.InputEventKeyDown, "KeyA"))
	c.Handle(mouse(protocol.InputEventMouseDown, 0, 0, protocol.MouseButtonRight, protocol.MouseButtonsMaskRight))
	f.calls = nil
	c.ReleaseAll()
	c.ReleaseAll()
	f.want(t, "key 30 false mods=0", "button 2 false (1000,50) mods=0")
}

func TestHandle_NoDisplayInjectsNothing(t *testing.T) {
	c, f := newTest()
	c.area = func() (image.Rectangle, error) { return image.Rectangle{}, errors.New("no display") }
	c.Handle(mouse(protocol.InputEventMouseMove, 0, 0, 0, 0))
	f.want(t)
}

func TestKeyCodes_AreUnique(t *testing.T) {
	scans, macs := map[[2]any]string{}, map[uint16]string{}
	for code, k := range keyCodes {
		id := [2]any{k.scan, k.extended}
		if other, ok := scans[id]; ok {
			t.Errorf("%s and %s share scan code %v", code, other, id)
		}
		scans[id] = code
		if k.mac == noMacKey {
			continue
		}
		if other, ok := macs[k.mac]; ok {
			t.Errorf("%s and %s share Mac key %d", code, other, k.mac)
		}
		macs[k.mac] = code
	}
}
