//go:build windows

package capture

import (
	"fmt"
	"image"
	"sync"
	"syscall"
	"unsafe"
)

// GDI function declarations
var (
	user32                     = syscall.NewLazyDLL("user32.dll")
	gdi32                      = syscall.NewLazyDLL("gdi32.dll")
	procEnumDisplayMonitors    = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfo         = user32.NewProc("GetMonitorInfoW")
	procGetDC                  = user32.NewProc("GetDC")
	procReleaseDC              = user32.NewProc("ReleaseDC")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
)

const (
	SRCCOPY        = 0xCC0020
	BI_RGB         = 0
	DIB_RGB_COLORS = 0
)

// BITMAPINFOHEADER structure for DIB operations
type BITMAPINFOHEADER struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

// BITMAPINFO structure
type BITMAPINFO struct {
	BmiHeader BITMAPINFOHEADER
	BmiColors [1]uint32 // Placeholder for color table
}

// Capture retrieves the selected display as an *image.RGBA.
//
// Implementation approach:
// 1. Look up the selected display.
// 2. Call GetDC(0) to get the device context of the whole desktop.
// 3. Create a compatible in-memory DC with CreateCompatibleDC.
// 4. Create a compatible bitmap with CreateCompatibleBitmap at the display resolution.
// 5. Select the bitmap into the memory DC with SelectObject.
// 6. Call BitBlt to copy the screen into the bitmap.
// 7. Call GetDIBits to extract raw pixel bytes in BGRA format.
// 8. Release DCs and delete objects after each capture.
// 9. Return a *image.RGBA for encoding.
func Capture() (*image.RGBA, error) {
	// Step 1: Find the display to capture
	display, err := Selected()
	if err != nil {
		return nil, err
	}
	width, height := display.Bounds.Dx(), display.Bounds.Dy()

	// Step 2: Get device context for the desktop that spans all displays
	ret, _, err := procGetDC.Call(0)
	hdc := ret
	if hdc == 0 {
		return nil, fmt.Errorf("failed to get device context: %w", err)
	}
	defer procReleaseDC.Call(0, hdc)

	// Step 3: Create compatible in-memory device context
	ret, _, err = procCreateCompatibleDC.Call(hdc)
	hdcMem := ret
	if hdcMem == 0 {
		return nil, fmt.Errorf("failed to create compatible DC: %w", err)
	}
	defer procDeleteDC.Call(hdcMem)

	// Step 4: Create compatible bitmap at display resolution
	ret, _, err = procCreateCompatibleBitmap.Call(hdc, uintptr(width), uintptr(height))
	hbmp := ret
	if hbmp == 0 {
		return nil, fmt.Errorf("failed to create compatible bitmap: %w", err)
	}
	defer procDeleteObject.Call(hbmp)

	// Step 5: Select bitmap into memory DC
	ret, _, err = procSelectObject.Call(hdcMem, hbmp)
	oldObj := ret
	if oldObj == 0 {
		return nil, fmt.Errorf("failed to select bitmap into DC: %w", err)
	}
	defer procSelectObject.Call(hdcMem, oldObj)

	// Step 6: Copy screen pixels to bitmap using BitBlt
	ret, _, err = procBitBlt.Call(hdcMem, 0, 0, uintptr(width), uintptr(height), hdc, uintptr(display.Bounds.Min.X), uintptr(display.Bounds.Min.Y), SRCCOPY)
	if ret == 0 {
		return nil, fmt.Errorf("BitBlt failed: %w", err)
	}

	// Step 7: Extract raw pixel bytes in BGRA format using GetDIBits
	// Create BITMAPINFOHEADER for DIB operations
	bmi := BITMAPINFO{
		BmiHeader: BITMAPINFOHEADER{
			BiSize:        uint32(unsafe.Sizeof(BITMAPINFOHEADER{})),
			BiWidth:       int32(width),
			BiHeight:      -int32(height), // Negative height means top-down
			BiPlanes:      1,
			BiBitCount:    32, // 32 bits per pixel (BGRA)
			BiCompression: BI_RGB,
		},
	}

	// Allocate buffer for pixel data
	pixelCount := width * height
	bgraData := make([]byte, pixelCount*4)

	// Extract pixel data
	ret, _, err = procGetDIBits.Call(hdc, hbmp, 0, uintptr(height), uintptr(unsafe.Pointer(&bgraData[0])), uintptr(unsafe.Pointer(&bmi)), DIB_RGB_COLORS)
	if ret == 0 {
		return nil, fmt.Errorf("GetDIBits failed: %w", err)
	}

	// Step 8: Convert BGRA to RGBA (image.RGBA format)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < pixelCount; i++ {
		b := bgraData[i*4]
		g := bgraData[i*4+1]
		r := bgraData[i*4+2]
		a := bgraData[i*4+3]
		img.Pix[i*4] = r
		img.Pix[i*4+1] = g
		img.Pix[i*4+2] = b
		img.Pix[i*4+3] = a
	}

	// Step 9: Release DCs and delete objects (via defer above)
	return img, nil
}

// monitorInfoEx is MONITORINFOEXW.
type monitorInfoEx struct {
	size    uint32
	monitor struct{ left, top, right, bottom int32 }
	work    struct{ left, top, right, bottom int32 }
	flags   uint32
	device  [32]uint16
}

const monitorInfoPrimary = 1

var (
	monitorsMu     sync.Mutex
	monitorHandles []uintptr
	// Windows never frees callbacks, so there is only this one.
	addMonitor = syscall.NewCallback(func(monitor, _, _, _ uintptr) uintptr {
		monitorHandles = append(monitorHandles, monitor)
		return 1 // Keep going.
	})
)

// Displays lists the monitors, in the order Windows reports them.
func Displays() ([]Display, error) {
	monitorsMu.Lock()
	defer monitorsMu.Unlock()
	monitorHandles = monitorHandles[:0]
	if ret, _, err := procEnumDisplayMonitors.Call(0, 0, addMonitor, 0); ret == 0 {
		return nil, fmt.Errorf("EnumDisplayMonitors failed: %w", err)
	}

	var displays []Display
	for i, handle := range monitorHandles {
		info := monitorInfoEx{size: uint32(unsafe.Sizeof(monitorInfoEx{}))}
		if ret, _, _ := procGetMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info))); ret == 0 {
			continue // Unplugged since it was listed.
		}
		m := info.monitor
		displays = append(displays, Display{
			ID:      syscall.UTF16ToString(info.device[:]),
			Name:    fmt.Sprintf("Display %d", i+1),
			Bounds:  image.Rect(int(m.left), int(m.top), int(m.right), int(m.bottom)),
			Primary: info.flags&monitorInfoPrimary != 0,
		})
	}
	return displays, nil
}
