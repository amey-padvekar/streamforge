//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework Foundation -framework ScreenCaptureKit
#include "capture_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"strconv"
	"sync"
	"unsafe"
)

var errNoPermission = errors.New("screen recording is not allowed: enable it for this app in System Settings > Privacy & Security > Screen & System Audio Recording, then restart the agent")

var (
	captureMu         sync.Mutex
	requestPermission sync.Once
)

// Capture returns the selected display as a new image, at its normal (non-Retina) resolution.
func Capture() (*image.RGBA, error) {
	captureMu.Lock()
	defer captureMu.Unlock()

	display, err := Selected()
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseUint(display.ID, 10, 32)
	if err != nil {
		return nil, err
	}
	width, height := display.Bounds.Dx(), display.Bounds.Dy()

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	switch status := C.sfCapture(C.uint32_t(id), (*C.uint8_t)(unsafe.Pointer(&img.Pix[0])), C.int(width), C.int(height)); status {
	case C.SF_OK:
		return img, nil
	case C.SF_NO_PERMISSION:
		requestPermission.Do(func() { C.sfRequestPermission() })
		return nil, errNoPermission
	case C.SF_TIMEOUT:
		return nil, errors.New("screen capture timed out")
	default:
		return nil, fmt.Errorf("screen capture failed (status %d)", int(status))
	}
}

// Displays lists the active displays, in points (not Retina pixels).
func Displays() ([]Display, error) {
	var ids [32]C.uint32_t
	count := int(C.sfDisplays(&ids[0], C.int(len(ids))))
	var displays []Display
	for i, id := range ids[:count] {
		var x, y, w, h C.int
		C.sfDisplayBounds(id, &x, &y, &w, &h)
		if w <= 0 || h <= 0 {
			continue
		}
		displays = append(displays, Display{
			ID:      strconv.FormatUint(uint64(id), 10),
			Name:    fmt.Sprintf("Display %d", i+1),
			Bounds:  image.Rect(int(x), int(y), int(x+w), int(y+h)),
			Primary: id == C.sfMainDisplay(),
		})
	}
	return displays, nil
}

func hasPermission() bool { return C.sfHasPermission() != 0 }
