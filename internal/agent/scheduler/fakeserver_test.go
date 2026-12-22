package scheduler

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gorilla/websocket"

	agenttransport "streamforge/internal/agent/transport"
	"streamforge/internal/protocol"
)

// fakeServer accepts the agent handshake and records frame packet types.
type fakeServer struct {
	*httptest.Server
	mu    sync.Mutex
	conns []*websocket.Conn
	types []protocol.PacketType
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	f := &fakeServer{}
	upgrader := websocket.Upgrader{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, conn)
		f.mu.Unlock()
		for {
			_, packet, err := conn.ReadMessage()
			if err != nil {
				return
			}
			h, _, err := protocol.ParsePacket(packet)
			if err != nil {
				return
			}
			switch h.PacketType {
			case protocol.PacketTypeHello, protocol.PacketTypeAuth:
				ack, _ := protocol.BuildPacket(protocol.Header{Version: protocol.ProtocolVersion, PacketType: protocol.PacketTypeAck}, nil)
				_ = conn.WriteMessage(websocket.BinaryMessage, ack)
			case protocol.PacketTypeFrame, protocol.PacketTypeFrameUpdate:
				f.mu.Lock()
				f.types = append(f.types, h.PacketType)
				f.mu.Unlock()
			}
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) dropConnections() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, conn := range f.conns {
		_ = conn.Close()
	}
	f.conns = nil
}

func (f *fakeServer) received() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.types)
}

func (f *fakeServer) connect(t testing.TB) *agenttransport.WSTransport {
	t.Helper()
	tr, err := agenttransport.NewWSTransport(f.URL, "session", "token", 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}
