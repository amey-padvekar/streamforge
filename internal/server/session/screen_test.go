package session

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"streamforge/internal/protocol"
)

func fullPacket(t *testing.T, width, height uint16, image string) []byte {
	t.Helper()
	payload := []byte{byte(width >> 8), byte(width), byte(height >> 8), byte(height), 75}
	payload = append(payload, image...)
	packet, err := protocol.BuildPacket(protocol.Header{Version: protocol.ProtocolVersion, PacketType: protocol.PacketTypeFrame, PayloadLen: uint32(len(payload))}, payload)
	if err != nil {
		t.Fatal(err)
	}
	return packet
}

// blockPacket updates one 128x128 block in the top row of a screen.
func blockPacket(t *testing.T, width, height, column uint16, image string) []byte {
	t.Helper()
	packets, err := protocol.BuildFrameUpdatePackets(1, protocol.FrameUpdate{
		Width: width, Height: height, Quality: 75,
		Blocks: []protocol.Block{{X: column * 128, Width: 128, Height: 128, JPEG: []byte(image)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return packets[0]
}

// describe lists what the packets draw, in order.
func describe(t *testing.T, packets ...[]byte) []string {
	t.Helper()
	out := []string{}
	for _, packet := range packets {
		h, payload, err := protocol.ParsePacket(packet)
		if err != nil {
			t.Fatal(err)
		}
		if h.PacketType == protocol.PacketTypeFrame {
			out = append(out, "full:"+string(payload[5:]))
			continue
		}
		u, err := protocol.DecodeFrameUpdate(payload)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range u.Blocks {
			out = append(out, fmt.Sprintf("%d:%s", b.X/128, b.JPEG))
		}
	}
	return out
}

func wantDrawn(t *testing.T, packets [][]byte, want ...string) {
	t.Helper()
	if got := describe(t, packets...); !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Fatalf("drawn %v, want %v", got, want)
	}
}

func addViewer(t *testing.T, s *Session, id string, queue int) chan []byte {
	t.Helper()
	ch := make(chan []byte, queue)
	if !s.AddViewer(id, nil, ch) {
		t.Fatal("viewer not added")
	}
	return ch
}

func drain(ch chan []byte) [][]byte {
	var out [][]byte
	for len(ch) > 0 {
		out = append(out, <-ch)
	}
	return out
}

func TestScreen_SlowViewerGetsOnlyMissedBlocks(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "slow", 1)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a1"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a2"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 1, "b1"))

	wantDrawn(t, drain(ch), "full:F")
	wantDrawn(t, s.TakeCatchUp("slow"), "0:a2", "1:b1")
	if again := s.TakeCatchUp("slow"); again != nil {
		t.Fatalf("second catch-up has %d packets", len(again))
	}
	if forwarded, dropped := s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 2, "c1")); forwarded != 1 || dropped != 0 {
		t.Fatalf("after catch-up: forwarded %d dropped %d", forwarded, dropped)
	}
}

func TestScreen_MissedFullFrameComesFirst(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "slow", 1)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F1"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "old"))
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F2"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 1, "new"))
	drain(ch)
	wantDrawn(t, s.TakeCatchUp("slow"), "full:F2", "1:new")
}

func TestScreen_NewViewerGetsWholeScreen(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 3, "d"))
	addViewer(t, s, "late", 4)
	wantDrawn(t, s.TakeCatchUp("late"), "full:F", "3:d")
}

func TestScreen_FastViewerUnaffectedBySlowViewer(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	addViewer(t, s, "slow", 1)
	fast := addViewer(t, s, "fast", 8)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a1"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a2"))
	wantDrawn(t, drain(fast), "full:F", "0:a1", "0:a2")
}

func TestScreen_BehindViewerCountsDrops(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "slow", 1)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a1"))
	drain(ch) // Room again, but still behind until the catch-up is taken.
	if forwarded, dropped := s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a2")); forwarded != 0 || dropped != 1 {
		t.Fatalf("forwarded %d dropped %d", forwarded, dropped)
	}
	if got := s.ViewerDroppedFrames()["slow"]; got != 2 {
		t.Fatalf("drop count %d, want 2", got)
	}
}

func TestScreen_IgnoresUpdateWithoutMatchingFull(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "v", 4)
	if f, d := s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a")); f != 0 || d != 0 || len(ch) != 0 {
		t.Fatalf("no full frame: forwarded %d dropped %d queued %d", f, d, len(ch))
	}
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	drain(ch)
	if f, d := s.EnqueueFrameForViewers(blockPacket(t, 256, 128, 0, "a")); f != 0 || d != 0 || len(ch) != 0 {
		t.Fatalf("other size: forwarded %d dropped %d queued %d", f, d, len(ch))
	}
}

func TestScreen_ClearedWhenAgentDetaches(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.DetachAgent(nil)
	addViewer(t, s, "late", 4)
	if got := s.TakeCatchUp("late"); got != nil {
		t.Fatalf("got %d packets from a departed agent", len(got))
	}
}

func TestScreen_NoCatchUpWhileQueueHasPackets(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "slow", 1)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a"))
	if got := s.TakeCatchUp("slow"); got != nil {
		t.Fatal("catch-up would overtake queued packets")
	}
	drain(ch)
	wantDrawn(t, s.TakeCatchUp("slow"), "0:a")
}

func TestScreen_BehindViewerIsNotStuckWhenAgentDetaches(t *testing.T) {
	s := &Session{ID: "s", Viewers: map[string]*websocket.Conn{}}
	ch := addViewer(t, s, "slow", 1)
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "F"))
	s.EnqueueFrameForViewers(blockPacket(t, 512, 128, 0, "a"))
	s.DetachAgent(nil)
	drain(ch)
	s.TakeCatchUp("slow")
	s.EnqueueFrameForViewers(fullPacket(t, 512, 128, "G"))
	wantDrawn(t, drain(ch), "full:G")
}

func TestScreen_LimitsStoredBlockBytes(t *testing.T) {
	var s screen
	s.store(fullPacket(t, 2560, 128, "full"))
	image := strings.Repeat("x", 7<<20)
	stored := func() (total int) {
		for _, block := range s.blocks {
			total += len(block.JPEG)
		}
		return total
	}

	accepted := 0
	for column := range uint16(20) {
		if _, ok := s.store(blockPacket(t, 2560, 128, column, image)); ok {
			accepted++
		}
	}
	if accepted != 9 || stored() > maxStoredBlockBytes {
		t.Fatalf("accepted %d blocks holding %d bytes", accepted, stored())
	}
	for range 3 {
		if _, ok := s.store(blockPacket(t, 2560, 128, 0, image)); !ok {
			t.Fatal("replacing a stored block was rejected")
		}
	}
	s.store(fullPacket(t, 2560, 128, "full"))
	if _, ok := s.store(blockPacket(t, 2560, 128, 15, image)); !ok {
		t.Fatal("a full frame did not free the stored blocks")
	}
}

func TestScreen_LimitsStoredBlockBytesWhenAnUpdateRepeatsABlock(t *testing.T) {
	var s screen
	s.store(fullPacket(t, 2560, 128, "full"))
	image := strings.Repeat("x", 7<<20)
	for column := range uint16(9) {
		s.store(blockPacket(t, 2560, 128, column, image))
	}

	block := protocol.Block{Width: 128, Height: 128, JPEG: []byte("x")}
	repeated, last, added := block, block, block
	last.JPEG = []byte(image)
	added.X, added.JPEG = 9*128, []byte(image[:1<<20-100])
	full := added
	full.X = 10 * 128
	s.store(buildUpdate(t, full))
	if _, ok := s.store(buildUpdate(t, repeated, last, added)); ok {
		t.Fatalf("accepted an update that stores %d bytes, limit %d", s.blockBytes, maxStoredBlockBytes)
	}
}

func buildUpdate(t *testing.T, blocks ...protocol.Block) []byte {
	t.Helper()
	packets, err := protocol.BuildFrameUpdatePackets(1, protocol.FrameUpdate{Width: 2560, Height: 128, Quality: 75, Blocks: blocks})
	if err != nil || len(packets) != 1 {
		t.Fatalf("%d packets, error %v; want 1", len(packets), err)
	}
	return packets[0]
}
