package transport

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"streamforge/internal/protocol"
)

func TestOnPacket_DeliversPacketsAndDisconnect(t *testing.T) {
	serverConn := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		ack, _ := protocol.BuildPacket(protocol.Header{Version: protocol.ProtocolVersion, PacketType: protocol.PacketTypeAck}, nil)
		for range 2 {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			_ = conn.WriteMessage(websocket.BinaryMessage, ack)
		}
		serverConn <- conn
	}))
	defer srv.Close()

	tr, err := NewWSTransport(srv.URL, "session", "token", 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	packets, disconnected := make(chan protocol.PacketType, 1), make(chan struct{}, 1)
	tr.OnPacket = func(packetType protocol.PacketType, _ []byte) { packets <- packetType }
	tr.OnDisconnect = func() { disconnected <- struct{}{} }

	if err := tr.SendIfConnected(nil); err == nil {
		t.Fatal("SendIfConnected succeeded before connecting")
	}
	if err := tr.Connect(); err != nil {
		t.Fatal(err)
	}
	conn := <-serverConn
	packet, err := protocol.BuildControlPacket(protocol.ControlMessage{Type: protocol.ControlReleaseInput})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, packet); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-packets:
		if got != protocol.PacketTypeControl {
			t.Fatalf("got packet type %#x", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("packet not delivered")
	}
	_ = conn.Close()
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect not reported")
	}
}
