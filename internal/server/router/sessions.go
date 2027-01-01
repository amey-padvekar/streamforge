package router

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"streamforge/internal/server/session"
)

type SessionHandler struct {
	Registry *session.Registry
}

func NewSessionHandler(registry *session.Registry) *SessionHandler {
	return &SessionHandler{Registry: registry}
}

func (h *SessionHandler) HandleSessions(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Registry == nil {
		http.Error(w, "session registry is not configured", http.StatusInternalServerError)
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.handleCreateSession(w, r)
	case http.MethodGet:
		h.handleListSessions(w)
	default:
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleSession ends a session on DELETE /api/sessions/{id} and passes the rest on to HandleSessionMetrics.
func (h *SessionHandler) HandleSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	if h == nil || h.Registry == nil || r.Method != http.MethodDelete || strings.Contains(id, "/") {
		h.HandleSessionMetrics(w, r)
		return
	}
	if !h.Registry.End(id) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SessionHandler) HandleSessionMetrics(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Registry == nil {
		http.Error(w, "session registry is not configured", http.StatusInternalServerError)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	const prefix = "/api/sessions/"
	const suffix = "/metrics"

	if !strings.HasPrefix(r.URL.Path, prefix) || !strings.HasSuffix(r.URL.Path, suffix) {
		http.NotFound(w, r)
		return
	}

	sessionID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), suffix)
	sessionID = strings.Trim(sessionID, "/")
	if sessionID == "" {
		http.NotFound(w, r)
		return
	}

	s, ok := h.Registry.Get(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	metrics := s.MetricsSnapshot()
	hasAgent, _ := s.ConnectionState()

	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId":       sessionID,
		"hasAgent":        hasAgent,
		"framesReceived":  metrics.FramesReceived,
		"framesForwarded": metrics.FramesForwarded,
		"framesDropped":   metrics.FramesDropped,
		"viewerCount":     metrics.ViewerCount,
		"viewerDrops":     metrics.ViewerDrops,
	})
}

func (h *SessionHandler) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var options struct {
		Private bool `json:"private"`
	}
	// The body is optional.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&options); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "the body must be JSON", http.StatusBadRequest)
		return
	}
	create := h.Registry.Create
	if options.Private {
		create = h.Registry.CreatePrivate
	}
	s := create()
	_, expiresAt := s.TokenMetadata()

	writeJSON(w, http.StatusCreated, map[string]any{
		"sessionId":    s.ID,
		"agentToken":   s.AgentToken,
		"viewerToken":  s.ViewerToken,
		"controlToken": s.ControlToken,
		"wsUrl":        websocketURL(r, s.ID),
		"private":      s.Private,
		"expiresAt":    expiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *SessionHandler) handleListSessions(w http.ResponseWriter) {
	type sessionView struct {
		SessionID   string `json:"sessionId"`
		HasAgent    bool   `json:"hasAgent"`
		ViewerCount int    `json:"viewerCount"`
	}

	sessions := h.Registry.List()
	response := make([]sessionView, 0, len(sessions))
	for _, s := range sessions {
		hasAgent, viewerCount := s.ConnectionState()
		response = append(response, sessionView{
			SessionID:   s.ID,
			HasAgent:    hasAgent,
			ViewerCount: viewerCount,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"sessions": response})
}

func websocketURL(r *http.Request, sessionID string) string {
	scheme := "ws"
	if r.TLS != nil {
		scheme = "wss"
	}

	host := r.Host
	if host == "" {
		host = "localhost:8080"
	}

	return scheme + "://" + host + "/ws/session/" + sessionID
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
