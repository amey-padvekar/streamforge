package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"streamforge/internal/server/session"
)

// A viewer inside another site asks this way whether its session still exists.
func TestHandleSessionWS_OtherSitesCanReadThatASessionEnded(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/ws/session/abc", nil)
	NewWSHandler(session.NewRegistry()).HandleSessionWS(recorder, request)

	if got := recorder.Header().Get("Access-Control-Allow-Origin"); recorder.Code != http.StatusNotFound || got != "*" {
		t.Fatalf("status %d, Access-Control-Allow-Origin %q; want 404 and *", recorder.Code, got)
	}
}
