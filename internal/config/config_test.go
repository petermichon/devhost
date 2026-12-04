package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 7357 {
		t.Errorf("default port = %d, want 7357", cfg.Port)
	}
	if cfg.Phone != nil {
		t.Errorf("default phone = %v, want nil", cfg.Phone)
	}
	if len(cfg.Apps) != 0 {
		t.Errorf("default apps = %v, want empty", cfg.Apps)
	}
}

func TestParseFull(t *testing.T) {
	cfg, err := Parse([]byte(`{
		"port": 8080,
		"phone": 5220,
		"apps": {"App.Localhost": 5200, "other.localhost": 5210}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8080 {
		t.Errorf("port = %d, want 8080", cfg.Port)
	}
	if cfg.Phone == nil || *cfg.Phone != 5220 {
		t.Errorf("phone = %v, want 5220", cfg.Phone)
	}
	if got := cfg.Apps["app.localhost"]; got != 5200 {
		t.Errorf("apps[app.localhost] = %d, want 5200 (hosts are lowercased)", got)
	}
	if got := cfg.Apps["other.localhost"]; got != 5210 {
		t.Errorf("apps[other.localhost] = %d, want 5210", got)
	}
}

func TestParseNullPortUsesDefault(t *testing.T) {
	cfg, err := Parse([]byte(`{"port": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 7357 {
		t.Errorf("port = %d, want 7357", cfg.Port)
	}
}

func TestParseRejectsInvalidPorts(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		detail string
	}{
		{"app string", `{"apps":{"bad.localhost":"nope"}}`, `apps["bad.localhost"] is not a valid port: "nope"`},
		{"phone string", `{"phone":"nope"}`, `"phone" is not a valid port`},
		{"port zero", `{"port":0}`, `"port" is not a valid port: 0`},
		{"port fraction", `{"port":1.5}`, `"port" is not a valid port: 1.5`},
		{"port too high", `{"port":70000}`, `"port" is not a valid port: 70000`},
		{"app null", `{"apps":{"bad.localhost":null}}`, `apps["bad.localhost"] is not a valid port: null`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("error = %q, want it to contain %q", err, tc.detail)
			}
		})
	}
}

func TestParseInvalidJSON(t *testing.T) {
	if _, err := Parse([]byte(`{`)); err == nil {
		t.Fatal("expected an error")
	}
}

func TestExampleConfigParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "proxy.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 7357 {
		t.Errorf("port = %d, want 7357", cfg.Port)
	}
	if cfg.Phone == nil || *cfg.Phone != 5220 {
		t.Errorf("phone = %v, want 5220", cfg.Phone)
	}
	if len(cfg.Apps) != 2 {
		t.Errorf("apps = %v, want 2 entries", cfg.Apps)
	}
}
