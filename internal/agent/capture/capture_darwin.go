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
	"sync"
	"unsafe"
)

var errNoPermission = errors.New("screen recording is not allowed: enable it for this app in System Settings > Privacy & Security > Screen & System Audio Recording, then restart the agent")

var (
	captureMu         sync.Mutex
	requestPermission sync.Once
)

// Capture returns the main display as a new image, at its normal (non-Retina) resolution.
func Capture() (*image.RGBA, error) {
	captureMu.Lock()
	defer captureMu.Unlock()

	width, height, err := ScreenBounds()
	if err != nil {
		return nil, err
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	switch status := C.sfCapture((*C.uint8_t)(unsafe.Pointer(&img.Pix[0])), C.int(width), C.int(height)); status {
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

// ScreenBounds returns the main display size at its normal (non-Retina) resolution.
func ScreenBounds() (width, height int, err error) {
	var w, h C.int
	C.sfMainDisplaySize(&w, &h)
	if w <= 0 || h <= 0 {
		return 0, 0, errors.New("no main display found")
	}
	return int(w), int(h), nil
}

func hasPermission() bool { return C.sfHasPermission() != 0 }
