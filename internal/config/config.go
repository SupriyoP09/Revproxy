package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// hold the everything the proxy needs to run
type Config struct {
	Port        string
	SercetToken string
	Origins     []*url.URL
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

	raw := os.Getenv("ORIGINS_SERVERS")
	if raw == "" {
		raw = "http://127.0.0.1:8080,http://127.0.0.1:8081,http://127.0.0.1:8082"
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

	return &Config{
		Port:        port,
		SercetToken: token,
		Origins:     origins,
	}, nil
}
