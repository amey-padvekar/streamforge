package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"streamforge/internal/protocol"
)

func createPrivateSession(t *testing.T, h *integrationHarness) (created createSessionResponse, wsURL string) {
	t.Helper()
	resp, err := http.Post(h.server.URL+"/api/sessions", "application/json", strings.NewReader(`{"private":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		createSessionResponse
		Private bool `json:"private"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.Private {
		t.Fatalf("session is not private: %+v, %v", body, err)
	}
	return body.createSessionResponse, h.wsBaseURL() + "/ws/session/" + body.SessionID
}

func joinAgent(t *testing.T, wsURL, token string) *websocket.Conn {
	t.Helper()
	agent := dialWS(t, wsURL)
	t.Cleanup(func() { _ = agent.Close() })
	performHandshake(t, agent, "agent", token)
	return agent
}

func TestPrivateSession_ServerOnlyIntroducesTheTwoSides(t *testing.T) {
	created, wsURL := createPrivateSession(t, newIntegrationHarness(t))
	early, earlyAck := joinViewer(t, wsURL, created.ViewerToken)
	agent := joinAgent(t, wsURL, created.AgentToken)
	if got := receiveControl(t, agent, protocol.ControlViewerJoined).ViewerID; got != earlyAck.ViewerID {
		t.Fatalf("agent heard of %q, want the waiting viewer %q", got, earlyAck.ViewerID)
	}
	late, lateAck := joinViewer(t, wsURL, created.ControlToken)
	if got := receiveControl(t, agent, protocol.ControlViewerJoined).ViewerID; got != lateAck.ViewerID {
		t.Fatalf("agent heard of %q, want %q", got, lateAck.ViewerID)
	}

	// The texts are not real descriptions, so this also shows that the server does not read them.
	sendControl(t, agent, protocol.ControlMessage{Type: protocol.ControlRTCOffer, ViewerID: lateAck.ViewerID, SDP: "offer\r\n", Proofs: []string{"a", "b"}})
	offer := receiveControl(t, late, protocol.ControlRTCOffer)
	if offer.SDP != "offer\r\n" || !slices.Equal(offer.Proofs, []string{"a", "b"}) {
		t.Fatalf("viewer got %+v", offer)
	}
	// The viewer cannot answer in someone else's name.
	sendControl(t, late, protocol.ControlMessage{Type: protocol.ControlRTCAnswer, ViewerID: earlyAck.ViewerID, SDP: "answer\r\n", Proofs: []string{"c"}})
	answer := receiveControl(t, agent, protocol.ControlRTCAnswer)
	if answer.ViewerID != lateAck.ViewerID || answer.SDP != "answer\r\n" || !slices.Equal(answer.Proofs, []string{"c"}) {
		t.Fatalf("agent got %+v", answer)
	}

	_ = early.Close()
	if got := receiveControl(t, agent, protocol.ControlViewerLeft).ViewerID; got != earlyAck.ViewerID {
		t.Fatalf("agent heard that %q left, want %q", got, earlyAck.ViewerID)
	}
}

// An agent without the key would send everything through the server. Viewers were promised that does not happen.
func TestPrivateSession_RefusesAnythingTheServerCouldSee(t *testing.T) {
	displays, err := protocol.EncodeControl(protocol.ControlMessage{Type: protocol.ControlDisplays, Displays: []protocol.DisplayInfo{{ID: "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := protocol.EncodeControl(protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: "v=0"})
	if err != nil {
		t.Fatal(err)
	}
	for name, packet := range map[string]struct {
		kind    protocol.PacketType
		payload []byte
	}{
		"picture":              {protocol.PacketTypeFrame, []byte{0, 1, 0, 1, 75, 1}},
		"display list":         {protocol.PacketTypeControl, displays},
		"video for the server": {protocol.PacketTypeControl, offer},
	} {
		t.Run(name, func(t *testing.T) {
			created, wsURL := createPrivateSession(t, newIntegrationHarness(t))
			agent := joinAgent(t, wsURL, created.AgentToken)
			send(t, agent, packet.kind, packet.payload)
			refusal, err := protocol.DecodeError(receive(t, agent, protocol.PacketTypeError))
			if err != nil || refusal.Reason != "private_session" {
				t.Fatalf("got %+v, %v; want private_session", refusal, err)
			}
		})
	}
}
