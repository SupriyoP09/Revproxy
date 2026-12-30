package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// hold the everything the proxy needs to run
type Config struct {
	Port           string
	SecretToken    string
	Origins        []*url.URL
	HealthPath     string
	HealthInterval time.Duration
}

// Load reads the configuration from environment variables and returns a Config struct.
func Load() (*Config, error) {
	token := os.Getenv("SECRET_TOKEN")
	if token == "" {
		return nil, fmt.Errorf("SECRET_TOKEN is not set")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8081" // default port if not set
	}

	raw := os.Getenv("ORIGIN_SERVERS")
	if raw == "" {
		raw = "http://127.0.0.1:8000,http://127.0.0.1:8001,http://127.0.0.1:8002"
	}

	var origins []*url.URL
	for _, addr := range strings.Split(raw, ",") {
		u, err := url.Parse(strings.TrimSpace(addr))
		// checking if the url is valid and has a scheme and host
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("invalid origin: %s", addr)
		}
		origins = append(origins, u)
	}

	healthPath := os.Getenv("HEALTH_CHECK_PATH")
	if healthPath == "" {
		healthPath = "/health"
	}

	interval := 5 * time.Second
	if v := os.Getenv("HEALTH_CHECK_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("invalid HEALTH_CHECK_INTERVAL: %q", v)
		}
		interval = d
	}

	return &Config{
		Port:           port,
		SecretToken:    token,
		Origins:        origins,
		HealthPath:     healthPath,
		HealthInterval: interval,
	}, nil
}
