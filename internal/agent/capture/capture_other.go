//go:build !windows && !(darwin && cgo)

package capture

import (
	"errors"
	"image"
)

var errUnsupported = errors.New("screen capture needs Windows, or macOS built with cgo")

// Capture is not supported on this platform.
func Capture() (*image.RGBA, error) { return nil, errUnsupported }

// Displays is not supported on this platform.
func Displays() ([]Display, error) { return nil, errUnsupported }
