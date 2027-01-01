package main

import "testing"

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
