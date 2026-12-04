package config

import "testing"

func FuzzParse(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"port": 7357, "phone": 5220}`))
	f.Add([]byte(`{"apps": {"a.localhost": 5200}}`))
	f.Add([]byte(`{"apps": {"a.localhost": "nope"}}`))
	f.Add([]byte(`{"port": 0}`))
	f.Add([]byte(`null`))

	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, err := Parse(data)
		if err != nil {
			return
		}
		if cfg.Port < 1 || cfg.Port > 65535 {
			t.Fatalf("accepted out-of-range port %d", cfg.Port)
		}
		for host, port := range cfg.Apps {
			if host == "" {
				t.Fatalf("accepted an empty host")
			}
			if port < 1 || port > 65535 {
				t.Fatalf("accepted out-of-range upstream %d for %q", port, host)
			}
		}
	})
}
