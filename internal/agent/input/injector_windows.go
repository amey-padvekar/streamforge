//go:build windows

package input

import (
	"fmt"
	"image"
	"syscall"
	"unsafe"

	"streamforge/internal/protocol"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procSendInput        = user32.NewProc("SendInput")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove        = 0x0001
	mouseLeftDown    = 0x0002
	mouseLeftUp      = 0x0004
	mouseRightDown   = 0x0008
	mouseRightUp     = 0x0010
	mouseMiddleDown  = 0x0020
	mouseMiddleUp    = 0x0040
	mouseWheel       = 0x0800
	mouseHWheel      = 0x1000
	mouseVirtualDesk = 0x4000
	mouseAbsolute    = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyScanCode = 0x0008

	// Virtual screen metrics: the rectangle around all displays.
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

// mouseInput is INPUT holding a MOUSEINPUT, its largest member.
type mouseInput struct {
	kind uint32
	data struct {
		dx, dy    int32
		mouseData uint32
		flags     uint32
		time      uint32
		extraInfo uintptr
	}
}

// keyboardInput is INPUT holding a KEYBDINPUT, padded to the same size.
type keyboardInput struct {
	kind uint32
	data struct {
		virtualKey, scan uint16
		flags            uint32
		time             uint32
		extraInfo        uintptr
	}
	_ [8]byte
}

// SendInput rejects every event when the size is wrong, so fail the build instead.
var _ = [1]struct{}{}[unsafe.Sizeof(mouseInput{})-unsafe.Sizeof(keyboardInput{})]

type windowsInjector struct{}

func newInjector() (injector, error) { return windowsInjector{}, nil }

func (windowsInjector) move(p image.Point, _ protocol.MouseButton) error {
	x, y := absolute(p)
	return sendMouse(x, y, 0, mouseMove)
}

func (windowsInjector) button(b protocol.MouseButton, down bool, p image.Point, _ protocol.KeyModifiers) error {
	flags := map[protocol.MouseButton][2]uint32{
		protocol.MouseButtonLeft:   {mouseLeftUp, mouseLeftDown},
		protocol.MouseButtonRight:  {mouseRightUp, mouseRightDown},
		protocol.MouseButtonMiddle: {mouseMiddleUp, mouseMiddleDown},
	}[b]
	flag := flags[0]
	if down {
		flag = flags[1]
	}
	x, y := absolute(p)
	return sendMouse(x, y, 0, mouseMove|flag)
}

func (windowsInjector) wheel(dx, dy int) error {
	// One notch is 120 units here and about 100 pixels in browsers. Up is positive.
	if dy != 0 {
		if err := sendMouse(0, 0, int32(-dy*120/100), mouseWheel); err != nil {
			return err
		}
	}
	if dx != 0 {
		return sendMouse(0, 0, int32(dx*120/100), mouseHWheel)
	}
	return nil
}

func (windowsInjector) key(k keyCode, down bool, _ protocol.KeyModifiers) error {
	in := keyboardInput{kind: inputKeyboard}
	in.data.scan = k.scan
	in.data.flags = keyScanCode
	if k.extended {
		in.data.flags |= keyExtended
	}
	if !down {
		in.data.flags |= keyUp
	}
	return sendInput(unsafe.Pointer(&in), unsafe.Sizeof(in))
}

// absolute converts a desktop point to the 0-65535 range SendInput uses for the whole virtual screen.
func absolute(p image.Point) (x, y int32) {
	scale := func(v, origin, size int) int32 { return int32((v - origin) * 65535 / max(size-1, 1)) }
	return scale(p.X, metric(smXVirtualScreen), metric(smCXVirtualScreen)),
		scale(p.Y, metric(smYVirtualScreen), metric(smCYVirtualScreen))
}

func metric(index uintptr) int {
	value, _, _ := procGetSystemMetrics.Call(index)
	return int(int32(value)) // Displays left of the main one have negative positions.
}

func sendMouse(x, y, data int32, flags uint32) error {
	in := mouseInput{kind: inputMouse}
	in.data.dx, in.data.dy, in.data.mouseData = x, y, uint32(data)
	in.data.flags = flags
	if flags&mouseMove != 0 {
		in.data.flags |= mouseAbsolute | mouseVirtualDesk
	}
	return sendInput(unsafe.Pointer(&in), unsafe.Sizeof(in))
}

func sendInput(in unsafe.Pointer, size uintptr) error {
	if sent, _, err := procSendInput.Call(1, uintptr(in), size); sent != 1 {
		return fmt.Errorf("SendInput failed (a window with higher privileges may have focus): %w", err)
	}
	return nil
}
