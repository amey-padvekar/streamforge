package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"streamforge/internal/server/session"
)

func TestSessionsAPI_TellsWhatTheSharePageShows(t *testing.T) {
	h := NewSessionHandler(session.NewRegistry())
	created := httptest.NewRecorder()
	h.HandleSessions(created, httptest.NewRequest(http.MethodPost, "/api/sessions", nil))
	var s struct {
		SessionID string    `json:"sessionId"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(s.ExpiresAt); left < 29*time.Minute || left > 30*time.Minute {
		t.Errorf("links expire in %v, want about 30 minutes", left)
	}

	status := httptest.NewRecorder()
	h.HandleSessionMetrics(status, httptest.NewRequest(http.MethodGet, "/api/sessions/"+s.SessionID+"/metrics", nil))
	var body map[string]any
	if err := json.Unmarshal(status.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["hasAgent"] != false {
		t.Errorf("hasAgent is %v, want false", body["hasAgent"])
	}
}
