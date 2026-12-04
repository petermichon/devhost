package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// Config is the validated contents of proxy.json.
type Config struct {
	Port  int
	Phone *int
	Apps  map[string]int
}

type rawConfig struct {
	Port  json.RawMessage            `json:"port"`
	Phone json.RawMessage            `json:"phone"`
	Apps  map[string]json.RawMessage `json:"apps"`
}

// Load reads and validates a proxy.json file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse validates raw JSON and applies the defaults the proxy documents.
func Parse(data []byte) (*Config, error) {
	var raw rawConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	cfg := &Config{Port: 9023, Apps: make(map[string]int)}

	// `"port": null` means "use the default", matching the previous proxy.
	if len(raw.Port) > 0 && string(raw.Port) != "null" {
		port, err := parsePort(raw.Port, `"port"`)
		if err != nil {
			return nil, err
		}
		cfg.Port = port
	}

	if len(raw.Phone) > 0 {
		phone, err := parsePort(raw.Phone, `"phone"`)
		if err != nil {
			return nil, err
		}
		cfg.Phone = &phone
	}

	for host, value := range raw.Apps {
		port, err := parsePort(value, fmt.Sprintf("apps[%s]", strconv.Quote(host)))
		if err != nil {
			return nil, err
		}
		cfg.Apps[strings.ToLower(host)] = port
	}

	return cfg, nil
}

func parsePort(raw json.RawMessage, label string) (int, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, err
	}

	number, ok := value.(float64)
	if !ok || number != math.Trunc(number) || number < 1 || number > 65535 {
		return 0, fmt.Errorf("%s is not a valid port: %s", label, string(raw))
	}

	return int(number), nil
}
