package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireAPIKey(t *testing.T) {
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, test := range []struct {
		name, key, header string
		want              int
	}{
		{"right key", "secret", "Bearer secret", http.StatusOK},
		{"wrong key", "secret", "Bearer other", http.StatusUnauthorized},
		{"no header", "secret", "", http.StatusUnauthorized},
		{"no scheme", "secret", "secret", http.StatusUnauthorized},
		{"no key configured", "", "", http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/sessions", nil)
		if test.header != "" {
			r.Header.Set("Authorization", test.header)
		}
		w := httptest.NewRecorder()
		RequireAPIKey(test.key, ok).ServeHTTP(w, r)
		if w.Code != test.want {
			t.Errorf("%s: status %d, want %d", test.name, w.Code, test.want)
		}
	}
}
