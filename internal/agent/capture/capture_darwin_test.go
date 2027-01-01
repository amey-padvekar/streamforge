//go:build darwin && cgo

package capture

import (
	"testing"
	"time"
)

func TestCapture_ReturnsMainDisplay(t *testing.T) {
	if !hasPermission() {
		t.Skip("Screen Recording permission is not granted")
	}

	display, err := Selected()
	if err != nil {
		t.Fatal(err)
	}
	width, height := display.Bounds.Dx(), display.Bounds.Dy()
	first, err := Capture()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	second, err := Capture()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%dx%d, second capture took %v", width, height, time.Since(start))

	if got := first.Bounds().Size(); got.X != width || got.Y != height {
		t.Fatalf("captured %v, want %dx%d", got, width, height)
	}
	if &first.Pix[0] == &second.Pix[0] {
		t.Fatal("captures share a buffer")
	}
	for i := 3; i < len(first.Pix); i += 4 {
		if first.Pix[i] != 255 {
			t.Fatalf("pixel %d is not opaque: alpha %d", i/4, first.Pix[i])
		}
	}
}

func BenchmarkCapture(b *testing.B) {
	if !hasPermission() {
		b.Skip("Screen Recording permission is not granted")
	}
	for i := 0; i < b.N; i++ {
		if _, err := Capture(); err != nil {
			b.Fatal(err)
		}
	}
}
