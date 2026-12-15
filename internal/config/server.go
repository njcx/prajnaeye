package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type ServerConfig struct {
	Model          string      `json:"model"`
	Address        string      `json:"address"`
	KeyEnv         string      `json:"key_env"`
	MaxConcurrent  int         `json:"max_concurrent"`
	MaxBodyBytes   int64       `json:"max_body_bytes"`
	TimeoutSeconds int         `json:"timeout_seconds"`
	AllowTools     []string    `json:"allow_tools"`
	DisableTools   []string    `json:"disable_tools"`
	SkillDir       string      `json:"skill_dir"`
	Skills         []string    `json:"skills"`
	MCP            []MCPServer `json:"mcp"`
}

// MCPServer selects one administrator-configured transport.
type MCPServer struct {
	ID      string   `json:"id"`
	URL     string   `json:"url,omitempty"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
}

// UnmarshalJSON rejects legacy allowlists rather than silently broadening access.
func (s *MCPServer) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key := range fields {
		if strings.EqualFold(key, "tools") {
			return errors.New("server.mcp[].tools is no longer supported; remove it only if you trust all tools exposed by the service")
		}
	}
	type plain MCPServer
	return json.Unmarshal(data, (*plain)(s))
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
	if len(s.Skills) > 0 && (!filepath.IsAbs(s.SkillDir) || strings.ContainsRune(s.SkillDir, 0)) {
		return errors.New("server.skill_dir must be an absolute path when skills are configured")
	}
	seen := make(map[string]bool)
	for _, name := range s.Skills {
		if !serverComponent.MatchString(name) || seen[name] {
			return errors.New("server.skills must contain unique skill names")
		}
		seen[name] = true
	}
	return validateMCPServers(s.MCP)
}

func validateMCPServers(servers []MCPServer) error {
	seen := make(map[string]bool)
	for i, s := range servers {
		if !serverComponent.MatchString(s.ID) || seen[s.ID] {
			return fmt.Errorf("server.mcp[%d] requires a valid, unique ID", i)
		}
		seen[s.ID] = true
		if s.URL != "" {
			if s.Command != "" || len(s.Args) != 0 {
				return fmt.Errorf("server.mcp[%d] cannot combine URL with command or args", i)
			}
			u, err := url.Parse(s.URL)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || strings.ContainsAny(s.URL, "?#") {
				return fmt.Errorf("server.mcp[%d] requires an HTTP(S) URL without credentials, query or fragment", i)
			}
			continue
		}
		if strings.TrimSpace(s.Command) == "" || strings.ContainsRune(s.Command, 0) {
			return fmt.Errorf("server.mcp[%d] requires a valid command for stdio", i)
		}
		for _, arg := range s.Args {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("server.mcp[%d] args cannot contain NUL", i)
			}
		}
	}
	return nil
}

var serverComponent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*(?:_[A-Za-z0-9-]+)*$`)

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
