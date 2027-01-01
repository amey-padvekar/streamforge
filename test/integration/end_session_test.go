package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func endSession(t *testing.T, h *integrationHarness, sessionID string) int {
	t.Helper()
	request, err := http.NewRequest(http.MethodDelete, h.server.URL+"/api/sessions/"+sessionID, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

func TestEndSession_DisconnectsEveryoneAndCancelsTheLinks(t *testing.T) {
	h := newIntegrationHarness(t)
	created := h.createSession(t)
	other := h.createSession(t)
	wsURL := h.wsBaseURL() + "/ws/session/" + created.SessionID
	agent := joinAgent(t, wsURL, created.AgentToken)
	viewer, _ := joinViewer(t, wsURL, created.ViewerToken)

	if got := endSession(t, h, created.SessionID); got != http.StatusNoContent {
		t.Fatalf("status %d, want 204", got)
	}
	for name, conn := range map[string]*websocket.Conn{"agent": agent, "viewer": viewer} {
		for {
			_, _, err := readPacket(conn, 2*time.Second)
			if err == nil {
				continue // Sent before the end.
			}
			if timeout, ok := err.(interface{ Timeout() bool }); ok && timeout.Timeout() {
				t.Errorf("the %s is still connected", name)
			}
			break
		}
	}
	_, response, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil || response == nil || response.StatusCode != http.StatusNotFound {
		t.Errorf("joining an ended session: %v, %v; want 404", response, err)
	}
	if got := endSession(t, h, created.SessionID); got != http.StatusNotFound {
		t.Errorf("ending it again: status %d, want 404", got)
	}
	joinViewer(t, h.wsBaseURL()+"/ws/session/"+other.SessionID, other.ViewerToken)
}
