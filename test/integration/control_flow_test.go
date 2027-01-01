package integration

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"streamforge/internal/protocol"
)

const receiveTimeout = 5 * time.Second

// joinViewer connects a viewer and returns what the server says it may do.
func joinViewer(t *testing.T, wsURL, token string) (*websocket.Conn, protocol.AckPayload) {
	t.Helper()
	conn := dialWS(t, wsURL)
	t.Cleanup(func() { _ = conn.Close() })
	hello, err := protocol.EncodeHello(protocol.HelloPayload{AgentID: "viewer", SupportedVersion: protocol.ProtocolVersion})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := protocol.EncodeAuth(protocol.AuthPayload{Role: "viewer", Token: token})
	if err != nil {
		t.Fatal(err)
	}
	send(t, conn, protocol.PacketTypeHello, hello)
	receive(t, conn, protocol.PacketTypeAck)
	send(t, conn, protocol.PacketTypeAuth, auth)
	ack, err := protocol.DecodeAck(receive(t, conn, protocol.PacketTypeAck))
	if err != nil {
		t.Fatal(err)
	}
	return conn, ack
}

func send(t *testing.T, conn *websocket.Conn, packetType protocol.PacketType, payload []byte) {
	t.Helper()
	if err := conn.WriteMessage(websocket.BinaryMessage, buildPacket(t, packetType, 1, payload)); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, conn *websocket.Conn, want protocol.PacketType) []byte {
	t.Helper()
	header, payload, err := readPacket(conn, receiveTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if header.PacketType != want {
		t.Fatalf("packet type %#x, want %#x (payload %q)", header.PacketType, want, payload)
	}
	return payload
}

func startControlSession(t *testing.T) (created createSessionResponse, wsURL string, agent *websocket.Conn) {
	t.Helper()
	h := newIntegrationHarness(t)
	created = h.createSession(t)
	wsURL = h.wsBaseURL() + "/ws/session/" + created.SessionID
	agent = dialWS(t, wsURL)
	t.Cleanup(func() { _ = agent.Close() })
	performHandshake(t, agent, "agent", created.AgentToken)
	return created, wsURL, agent
}

func keyDown(t *testing.T, viewerID string) []byte {
	t.Helper()
	payload, err := protocol.EncodeInput(protocol.InputEnvelope{
		EventType: protocol.InputEventKeyDown, EventID: 1, TimestampNs: 1, ViewerID: viewerID,
		Key: &protocol.KeyPayload{Code: "KeyA", Key: "a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestControlToken_LetsViewerControlAgent(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	viewer, ack := joinViewer(t, wsURL, created.ControlToken)
	if !ack.CanControl || ack.ViewerID == "" {
		t.Fatalf("ack %+v, want control and an ID", ack)
	}
	send(t, viewer, protocol.PacketTypeInput, keyDown(t, ack.ViewerID))
	input, err := protocol.DecodeInput(receive(t, agent, protocol.PacketTypeInput))
	if err != nil || input.Key.Code != "KeyA" {
		t.Fatalf("agent got %+v, %v", input, err)
	}

	// A viewer that leaves with a key held must not leave it held on the host.
	_ = viewer.Close()
	message, err := protocol.DecodeControl(receive(t, agent, protocol.PacketTypeControl))
	if err != nil || message.Type != protocol.ControlReleaseInput {
		t.Fatalf("agent got %+v, %v", message, err)
	}
}

func TestViewerToken_CannotControlAgent(t *testing.T) {
	created, wsURL, _ := startControlSession(t)
	viewer, ack := joinViewer(t, wsURL, created.ViewerToken)
	if ack.CanControl {
		t.Fatal("viewer token granted control")
	}
	send(t, viewer, protocol.PacketTypeInput, keyDown(t, ack.ViewerID))
	rejected, err := protocol.DecodeError(receive(t, viewer, protocol.PacketTypeError))
	if err != nil || rejected.Reason != "control_permission_denied" {
		t.Fatalf("viewer got %+v, %v", rejected, err)
	}
}

func TestDisplays_ReachCurrentAndLaterViewers(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	first, _ := joinViewer(t, wsURL, created.ViewerToken)
	payload, err := protocol.EncodeControl(protocol.ControlMessage{
		Type:     protocol.ControlDisplays,
		Displays: []protocol.DisplayInfo{{ID: "1", Name: "Display 1", Width: 1920, Height: 1080, Selected: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	send(t, agent, protocol.PacketTypeControl, payload)

	for _, viewer := range []func() *websocket.Conn{
		func() *websocket.Conn { return first },
		func() *websocket.Conn { late, _ := joinViewer(t, wsURL, created.ViewerToken); return late },
	} {
		message, err := protocol.DecodeControl(receive(t, viewer(), protocol.PacketTypeControl))
		if err != nil || len(message.Displays) != 1 || !message.Displays[0].Selected {
			t.Fatalf("viewer got %+v, %v", message, err)
		}
	}
}

func TestDisplays_EmptyWhenTheAgentLeaves(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	viewer, _ := joinViewer(t, wsURL, created.ViewerToken)
	_ = agent.Close()
	message, err := protocol.DecodeControl(receive(t, viewer, protocol.PacketTypeControl))
	if err != nil || message.Type != protocol.ControlDisplays || len(message.Displays) != 0 {
		t.Fatalf("got %+v, %v; want an empty display list", message, err)
	}
}

func TestAgentCannotSendOtherControlMessages(t *testing.T) {
	_, _, agent := startControlSession(t)
	payload, err := protocol.EncodeControl(protocol.ControlMessage{Type: protocol.ControlReleaseInput})
	if err != nil {
		t.Fatal(err)
	}
	send(t, agent, protocol.PacketTypeControl, payload)
	receive(t, agent, protocol.PacketTypeError)
}

func TestHandshake_RejectsHugeMessageBeforeAuth(t *testing.T) {
	created, wsURL, _ := startControlSession(t)
	_ = created
	conn := dialWS(t, wsURL)
	defer conn.Close()
	_ = conn.WriteMessage(websocket.BinaryMessage, make([]byte, 1<<20))
	_, _, err := readPacket(conn, 2*time.Second)
	if websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		return
	}
	// Windows drops the reason when the server closes with unread data, and only reports the reset.
	var operation *net.OpError
	if !errors.As(err, &operation) || operation.Timeout() {
		t.Fatalf("got %v, want message too big or a closed connection", err)
	}
}
