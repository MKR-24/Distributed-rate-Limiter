package ratelimiter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `
server: {port: 50051, host: "0.0.0.0"}
ratelimiter: {default_capacity: 100, default_refill_rate: 1.67}
redis: {enabled: true, host: "localhost", port: 6379}
`

func loadConfig(t *testing.T, content string) (*AppConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(path)
}

func TestLoadConfig_DefaultsAndOverrides(t *testing.T) {
	config, err := loadConfig(t, validConfig)
	if err != nil {
		t.Fatal(err)
	}
	if config.Server.MetricsPort != 8080 {
		t.Errorf("got metrics port %d, want the default 8080", config.Server.MetricsPort)
	}

	t.Setenv("REDIS_HOST", "redis")
	t.Setenv("REDIS_ENABLED", "false")
	t.Setenv("METRICS_PORT", "9000")
	config, err = loadConfig(t, validConfig)
	if err != nil {
		t.Fatal(err)
	}
	if config.Redis.Host != "redis" || config.Redis.Enabled || config.Server.MetricsPort != 9000 {
		t.Errorf("environment variables were not applied: %+v", config)
	}
}

func TestLoadConfig_RejectsInvalidValues(t *testing.T) {
	for name, replace := range map[string][2]string{
		"misspelled key":    {"default_capacity", "default-capacity"},
		"zero capacity":     {"default_capacity: 100", "default_capacity: 0"},
		"negative rate":     {"default_refill_rate: 1.67", "default_refill_rate: -1"},
		"rate not a number": {"default_refill_rate: 1.67", "default_refill_rate: .nan"},
		"infinite rate":     {"default_refill_rate: 1.67", "default_refill_rate: .inf"},
		"port out of range": {"port: 50051", "port: 70000"},
		"missing host":      {`host: "localhost"`, `host: ""`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(t, strings.Replace(validConfig, replace[0], replace[1], 1)); err == nil {
				t.Error("expected an error")
			}
		})
	}

	t.Run("invalid environment variable", func(t *testing.T) {
		t.Setenv("REDIS_PORT", "tcp://10.0.0.1:6379")
		if _, err := loadConfig(t, validConfig); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestLoadConfig_ShippedFileIsValid(t *testing.T) {
	if _, err := LoadConfig("../../config/config.yaml"); err != nil {
		t.Error(err)
	}
}
