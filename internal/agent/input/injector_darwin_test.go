//go:build darwin && cgo

package input

import (
	"image"
	"testing"
	"time"

	"streamforge/internal/protocol"
)

func TestCountClick(t *testing.T) {
	var m macInjector
	start := time.Now()
	for i, step := range []struct {
		button protocol.MouseButton
		at     time.Duration
		x      int
		want   int
	}{
		{protocol.MouseButtonLeft, 0, 0, 1},
		{protocol.MouseButtonLeft, 200 * time.Millisecond, 3, 2},
		{protocol.MouseButtonLeft, 400 * time.Millisecond, 3, 3},
		{protocol.MouseButtonLeft, 2 * time.Second, 3, 1},
		{protocol.MouseButtonLeft, 2100 * time.Millisecond, 50, 1},
		{protocol.MouseButtonRight, 2200 * time.Millisecond, 50, 1},
	} {
		m.countClick(step.button, image.Pt(step.x, 0), start.Add(step.at))
		if m.clicks != step.want {
			t.Errorf("step %d: %d clicks, want %d", i, m.clicks, step.want)
		}
	}
}
