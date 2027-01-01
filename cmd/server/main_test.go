package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveServerAddr(t *testing.T) {
	for _, test := range []struct{ addr, port, key, want string }{
		{"", "", "", "127.0.0.1:8080"}, // Nobody else can create sessions.
		{"", "", "secret", ":8080"},
		{"", "9000", "", "127.0.0.1:9000"},
		{"", ":9000", "secret", ":9000"},
		{"9000", "", "", ":9000"}, // An explicit address is respected.
		{"0.0.0.0:9000", "", "", "0.0.0.0:9000"},
	} {
		t.Setenv("SERVER_ADDR", test.addr)
		t.Setenv("PORT", test.port)
		if got := resolveServerAddr(test.key); got != test.want {
			t.Errorf("%+v: got %q", test, got)
		}
	}
}

func TestViewerPage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("page"), 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	w := get(viewerPage(dir), "/")
	if w.Code != http.StatusOK || w.Body.String() != "page" {
		t.Errorf("got %d %q", w.Code, w.Body)
	}
	// Other sites must not frame the page and trick someone into clicking through it.
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy is %q", csp)
	}
	if w := get(viewerPage(dir), "/../main.go"); w.Code == http.StatusOK {
		t.Error("served a file outside the directory")
	}
	if w := get(viewerPage(filepath.Join(dir, "missing")), "/"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "npm run build") {
		t.Errorf("without a built page: got %d %q", w.Code, w.Body)
	}
}
