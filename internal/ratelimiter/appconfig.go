package ratelimiter

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"

	"gopkg.in/yaml.v3"
)

const defaultMetricsPort = 8080

type AppConfig struct {
	Server struct {
		Port int `yaml:"port"`
		Host string `yaml:"host"`
		MetricsPort int `yaml:"metrics_port"`
	} `yaml:"server"`
	RateLimiter struct {
		DefaultCapacity int32 `yaml:"default_capacity"`
		DefaultRefillRate float64 `yaml:"default_refill_rate"`
	} `yaml:"ratelimiter"`
	Redis struct {
		Enabled bool `yaml:"enabled"`
		Host string `yaml:"host"`
		Port int `yaml:"port"`
	} `yaml:"redis"`
}

func LoadConfig(filename string) (*AppConfig, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config AppConfig
	config.Server.MetricsPort = defaultMetricsPort

	// Reject unknown keys: a misspelled one would otherwise leave its setting at 0.
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	//Override with environment variables if set
	if host := os.Getenv("REDIS_HOST"); host != "" {
		config.Redis.Host = host
	}
	if enabled := os.Getenv("REDIS_ENABLED"); enabled != "" {
		config.Redis.Enabled, err = strconv.ParseBool(enabled)
		if err != nil {
			return nil, fmt.Errorf("invalid REDIS_ENABLED: %w", err)
		}
	}
	for name, port := range map[string]*int{
		"REDIS_PORT":   &config.Redis.Port,
		"SERVER_PORT":  &config.Server.Port,
		"METRICS_PORT": &config.Server.MetricsPort,
	} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		if *port, err = strconv.Atoi(value); err != nil {
			return nil, fmt.Errorf("invalid %s: %w", name, err)
		}
	}

	if err := config.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &config, nil
}

func (c *AppConfig) validate() error {
	var errs []error
	if c.RateLimiter.DefaultCapacity <= 0 {
		errs = append(errs, fmt.Errorf("ratelimiter.default_capacity must be positive, got %d", c.RateLimiter.DefaultCapacity))
	}
	if rate := c.RateLimiter.DefaultRefillRate; !(rate > 0) || math.IsInf(rate, 0) {
		errs = append(errs, fmt.Errorf("ratelimiter.default_refill_rate must be positive, got %g", rate))
	}
	checkPort := func(name string, port int) {
		if port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("%s must be between 1 and 65535, got %d", name, port))
		}
	}
	checkPort("server.port", c.Server.Port)
	checkPort("server.metrics_port", c.Server.MetricsPort)
	if c.Redis.Enabled {
		checkPort("redis.port", c.Redis.Port)
		if c.Redis.Host == "" {
			errs = append(errs, errors.New("redis.host is required when Redis is enabled"))
		}
	}
	return errors.Join(errs...)
}
