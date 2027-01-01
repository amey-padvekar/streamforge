package integration

import (
	"bytes"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"streamforge/internal/protocol"
)

func sendFull(t *testing.T, agent *websocket.Conn, width, height uint16, image []byte) {
	t.Helper()
	payload := append([]byte{byte(width >> 8), byte(width), byte(height >> 8), byte(height), 75}, image...)
	if err := agent.WriteMessage(websocket.BinaryMessage, buildPacket(t, protocol.PacketTypeFrame, 0, payload)); err != nil {
		t.Fatal(err)
	}
}

// sendBlocks updates every 128x128 block in a one-row screen.
func sendBlocks(t *testing.T, agent *websocket.Conn, width uint16, image []byte) {
	t.Helper()
	u := protocol.FrameUpdate{Width: width, Height: 128, Quality: 75}
	for x := uint16(0); x < width; x += 128 {
		u.Blocks = append(u.Blocks, protocol.Block{X: x, Width: 128, Height: 128, JPEG: image})
	}
	packets, err := protocol.BuildFrameUpdatePackets(0, u)
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range packets {
		if err := agent.WriteMessage(websocket.BinaryMessage, packet); err != nil {
			t.Fatal(err)
		}
	}
}

// screen applies packets the way the viewer does.
type screen struct {
	width  uint16
	full   []byte
	blocks map[uint16][]byte
}

func (s *screen) apply(t *testing.T, h protocol.Header, payload []byte) {
	t.Helper()
	if h.PacketType == protocol.PacketTypeFrame {
		s.width = uint16(payload[0])<<8 | uint16(payload[1])
		s.full, s.blocks = payload[5:], map[uint16][]byte{}
		return
	}
	u, err := protocol.DecodeFrameUpdate(payload)
	if err != nil {
		t.Fatal(err)
	}
	if u.Width != s.width {
		t.Fatalf("update for width %d arrived on a screen of width %d", u.Width, s.width)
	}
	for _, b := range u.Blocks {
		s.blocks[b.X] = b.JPEG
	}
}

func (s *screen) shows(width uint16, image []byte) bool {
	if s.width != width || len(s.blocks) != int(width/128) {
		return false
	}
	for _, got := range s.blocks {
		if !bytes.Equal(got, image) {
			return false
		}
	}
	return true
}

func (s *screen) readUntil(t *testing.T, viewer *websocket.Conn, width uint16, image []byte) {
	t.Helper()
	for !s.shows(width, image) {
		h, payload, err := readPacket(viewer, 5*time.Second)
		if err != nil {
			t.Fatalf("viewer never showed the final screen: %v", err)
		}
		if h.PacketType == protocol.PacketTypeFrame || h.PacketType == protocol.PacketTypeFrameUpdate {
			s.apply(t, h, payload)
		}
	}
}

func startBlockSession(t *testing.T) (h *integrationHarness, created createSessionResponse, agent *websocket.Conn, wsURL string) {
	t.Helper()
	h = newIntegrationHarness(t)
	created = h.createSession(t)
	wsURL = h.wsBaseURL() + "/ws/session/" + created.SessionID
	agent = dialWS(t, wsURL)
	t.Cleanup(func() { _ = agent.Close() })
	performHandshake(t, agent, "agent", created.AgentToken)
	return h, created, agent, wsURL
}

func dropped(h *integrationHarness, id string) uint64 {
	s, ok := h.registry.Get(id)
	if !ok {
		return 0
	}
	return s.DroppedFrames()
}

func TestBlockUpdates_LateViewerSeesStillScreen(t *testing.T) {
	h, created, agent, wsURL := startBlockSession(t)
	sendFull(t, agent, 512, 128, []byte("full"))
	sendBlocks(t, agent, 512, []byte("latest"))
	waitFor(t, 2*time.Second, func() bool {
		s, ok := h.registry.Get(created.SessionID)
		return ok && s.MetricsSnapshot().FramesReceived == 2
	}, "server did not receive the frames")

	viewer := dialWS(t, wsURL)
	defer viewer.Close()
	performHandshake(t, viewer, "viewer", created.ViewerToken)
	(&screen{}).readUntil(t, viewer, 512, []byte("latest"))
}

func TestBlockUpdates_SlowViewerEndsCorrect(t *testing.T) {
	h, created, agent, wsURL := startBlockSession(t)
	viewer := dialWS(t, wsURL)
	defer viewer.Close()
	performHandshake(t, viewer, "viewer", created.ViewerToken)

	sendFull(t, agent, 512, 128, []byte("full"))
	for i := 0; dropped(h, created.SessionID) < 20; i++ {
		if i == 2000 {
			t.Fatal("viewer never fell behind")
		}
		sendBlocks(t, agent, 512, bytes.Repeat([]byte{byte(i)}, 64<<10))
	}
	sendBlocks(t, agent, 512, []byte("final"))
	(&screen{}).readUntil(t, viewer, 512, []byte("final"))
}

func TestBlockUpdates_ResizeWhileBehind(t *testing.T) {
	h, created, agent, wsURL := startBlockSession(t)
	viewer := dialWS(t, wsURL)
	defer viewer.Close()
	performHandshake(t, viewer, "viewer", created.ViewerToken)

	sendFull(t, agent, 512, 128, []byte("full"))
	for i := 0; dropped(h, created.SessionID) < 20; i++ {
		if i == 2000 {
			t.Fatal("viewer never fell behind")
		}
		sendBlocks(t, agent, 512, bytes.Repeat([]byte{byte(i)}, 64<<10))
	}
	sendFull(t, agent, 256, 128, []byte("resized"))
	sendBlocks(t, agent, 256, []byte("final"))
	(&screen{}).readUntil(t, viewer, 256, []byte("final"))
}
