package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	agenttransport "streamforge/internal/agent/transport"
)

// Successful sends used to count as drops, which kept quality and FPS at their minimum.
func TestSendStage_SuccessfulSendsAreNotDrops(t *testing.T) {
	server := newFakeServer(t)
	s := NewScheduler(20, 75, FrameModeBlocks, server.connect(t))
	s.encodeOut = make(chan *encodeFrame, 10)
	for i := 0; i < 10; i++ {
		s.encodeOut <- &encodeFrame{frameID: uint32(i), packets: [][]byte{agenttransport.EncodeFrame(uint32(i), 1, 1, 75, []byte{1})}}
	}
	close(s.encodeOut)

	var wg sync.WaitGroup
	wg.Add(1)
	s.sendStage(context.Background(), make(chan struct{}), &wg)

	deadline := time.Now().Add(5 * time.Second)
	for server.received() < 10 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := server.received(); got != 10 {
		t.Fatalf("server received %d frames, want 10", got)
	}
	if s.sendDropped != 0 {
		t.Fatalf("counted %d drops for 10 successful sends", s.sendDropped)
	}
}
