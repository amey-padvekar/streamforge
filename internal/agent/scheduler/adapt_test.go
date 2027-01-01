package scheduler

import (
	"testing"

	"streamforge/internal/protocol"
)

// slowed returns a scheduler that a slow connection has pushed to its limits.
func slowed(t *testing.T) *Scheduler {
	t.Helper()
	s := NewScheduler(20, 75, FrameModeBlocks, newFakeServer(t).connect(t))
	s.currentFPS, s.currentQuality, s.sendLatencyAvgMs = 5, 45, 359
	return s
}

func TestAdapt_StillScreenRecoversAfterSlowConnection(t *testing.T) {
	s := slowed(t)
	img := testImage()
	if _, err := s.encodeCapture(&captureFrame{img: img}, s.CurrentQuality()); err != nil {
		t.Fatal(err)
	}

	for range 30 {
		s.adapt(0, 0)
	}
	if s.CurrentFPS() != 20 || s.CurrentQuality() != 75 {
		t.Fatalf("got %d fps at quality %d, want 20 at 75", s.CurrentFPS(), s.CurrentQuality())
	}
	wantType(t, encode(t, s, img), protocol.PacketTypeFrame)
	wantNothing(t, encode(t, s, img))
}

func TestAdapt_KeepsSlowAverageWhileSending(t *testing.T) {
	s := slowed(t)
	s.beginSend()
	for range 3 {
		s.adapt(0, 0)
	}
	if s.sendLatencyAvgMs != 359 {
		t.Fatalf("average %v during a send, want 359", s.sendLatencyAvgMs)
	}
	s.endSend()
	s.adapt(0, 0)
	if s.sendLatencyAvgMs != 359 {
		t.Fatalf("average %v in a window with a send, want 359", s.sendLatencyAvgMs)
	}
	s.adapt(0, 0)
	if s.sendLatencyAvgMs != 0 {
		t.Fatalf("average %v after an idle window, want 0", s.sendLatencyAvgMs)
	}
}
