package config

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type ServerConfig struct {
	Model          string   `json:"model"`
	Address        string   `json:"address"`
	KeyEnv         string   `json:"key_env"`
	MaxConcurrent  int      `json:"max_concurrent"`
	MaxBodyBytes   int64    `json:"max_body_bytes"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	AllowTools     []string `json:"allow_tools"`
	DisableTools   []string `json:"disable_tools"`
}

func DefaultServer() ServerConfig {
	return ServerConfig{Model: "prajnaeye-model", Address: "127.0.0.1:8080", KeyEnv: "PRAJNAEYE_SERVER_KEY", MaxConcurrent: 8, MaxBodyBytes: 1 << 20, TimeoutSeconds: 120}
}

func LoadServer(path string, providerEnv bool) (*Config, error) {
	if path == "" {
		return nil, errors.New("serve requires --config PATH")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, errors.New("invalid server configuration JSON")
	}
	if err := cfg.Server.Validate(); err != nil {
		return nil, err
	}
	if providerEnv {
		cfg.applyEnv()
	}
	cfg.normalize()
	return cfg, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Validate rejects public listeners; terminate HTTPS at a separate reverse proxy.
func (s ServerConfig) Validate() error {
	host, port, err := net.SplitHostPort(s.Address)
	ip, ipErr := netip.ParseAddr(host)
	p, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || ipErr != nil || !ip.IsLoopback() || portErr != nil || p == 0 {
		return errors.New("server.address must be a numeric loopback address and nonzero port")
	}
	if !envName.MatchString(s.KeyEnv) {
		return errors.New("invalid server.key_env")
	}
	switch s.KeyEnv {
	case "PRAJNAEYE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY":
		return errors.New("server.key_env must not name an upstream credential")
	}
	if s.MaxConcurrent < 1 || s.MaxConcurrent > 256 || s.MaxBodyBytes < 1 || s.MaxBodyBytes > 16<<20 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 600 {
		return errors.New("server limits out of range: max_concurrent 1–256, max_body_bytes 1–16777216, timeout_seconds 1–600")
	}
	return nil
}

// ServerKey resolves only the inbound credential and rejects upstream key reuse.
func (c *Config) ServerKey() (string, error) {
	if err := c.Server.Validate(); err != nil {
		return "", err
	}
	key := os.Getenv(c.Server.KeyEnv)
	if key == "" || strings.ContainsAny(key, " \t\r\n") || key == c.Provider.APIKey {
		return "", errors.New("server requires a separate, nonempty inbound key without whitespace")
	}
	return key, nil
}
