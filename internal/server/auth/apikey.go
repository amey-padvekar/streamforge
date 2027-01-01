package auth

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// RequireAPIKey rejects requests without "Authorization: Bearer <key>".
// An empty key lets every request through.
func RequireAPIKey(key string, next http.Handler) http.Handler {
	if key == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "missing or wrong API key", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
