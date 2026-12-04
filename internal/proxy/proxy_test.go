package proxy

import (
	"testing"

	"devhost/internal/config"
)

func TestHostOnly(t *testing.T) {
	cases := map[string]string{
		"a.localhost":      "a.localhost",
		"A.LocalHost":      "a.localhost",
		"a.localhost:7357": "a.localhost",
		"127.0.0.1:7357":   "127.0.0.1",
		"[::1]:7357":       "::1",
		"[::1]":            "::1",
		"::1":              "::1",
		" [::1]:7357 ":     "::1",
		"":                 "",
	}

	for input, want := range cases {
		if got := hostOnly(input); got != want {
			t.Errorf("hostOnly(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRoute(t *testing.T) {
	phone := 5220
	s := &state{
		cfg: &config.Config{
			Port:  7357,
			Phone: &phone,
			Apps:  map[string]int{"app.localhost": 5200},
		},
		listening: 7357,
	}

	cases := []struct {
		host   string
		target int
		ok     bool
	}{
		{"app.localhost", 5200, true},
		{"app.localhost:7357", 5200, true},
		{"APP.LOCALHOST", 5200, true},
		{"127.0.0.1:7357", 5220, true},
		{"[::1]:7357", 5220, true},
		{"localhost", 5220, true},
		{"nope.localhost", 0, false},
	}

	for _, tc := range cases {
		target, ok := s.route(tc.host)
		if ok != tc.ok || target != tc.target {
			t.Errorf("route(%q) = (%d, %v), want (%d, %v)", tc.host, target, ok, tc.target, tc.ok)
		}
	}
}
