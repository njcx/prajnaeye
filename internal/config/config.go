// Package config loads prajnaeye configuration from TOML-like JSON files and
// environment variables.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/njcx/prajnaeye/internal/mcp"
)

// ProviderKind enumerates supported backends.
type ProviderKind string

const (
	ProviderOpenAI    ProviderKind = "openai"
	ProviderAnthropic ProviderKind = "anthropic"
)

// Config is the full agent configuration.
type Config struct {
	Server     ServerConfig       `json:"server"`
	Provider   ProviderConfig     `json:"provider"`
	Agent      AgentConfig        `json:"agent"`
	Tools      ToolsConfig        `json:"tools"`
	Memory     MemoryConfig       `json:"memory"`
	Skills     SkillsConfig       `json:"skills"`
	MCPServers []mcp.ServerConfig `json:"mcp_servers"`
}

// ProviderConfig selects and authenticates a model backend.
type ProviderConfig struct {
	Kind            ProviderKind `json:"kind"`
	Model           string       `json:"model"`
	APIKey          string       `json:"api_key"`
	BaseURL         string       `json:"base_url"`
	MaxTokens       int          `json:"max_tokens"`
	Temperature     *float64     `json:"temperature"`
	ThinkingBudget  int          `json:"thinking_budget"`
	ReasoningEffort string       `json:"reasoning_effort"`
}

// AgentConfig tunes the agent loop.
type AgentConfig struct {
	Name             string  `json:"name"`
	SystemPrompt     string  `json:"system_prompt"`
	MaxTurns         int     `json:"max_turns"`
	MaxContextTokens int     `json:"max_context_tokens"`
	CompactThreshold float64 `json:"compact_threshold"`
	StreamOutput     *bool   `json:"stream_output"`
}

// ToolsConfig gates built-in tools.
type ToolsConfig struct {
	EnableBash      *bool    `json:"enable_bash"`
	BashTimeoutSecs int      `json:"bash_timeout_seconds"`
	BashDenied      []string `json:"bash_denied_patterns"`
	EnableTodo      *bool    `json:"enable_todo"`
	EnableWebFetch  *bool    `json:"enable_web_fetch"`
	EnableWebSearch *bool    `json:"enable_web_search"`
}

// MemoryConfig controls AGENT.md loading.
type MemoryConfig struct {
	Enabled     *bool `json:"enabled"`
	TokenBudget int   `json:"token_budget"`
}

// SkillsConfig controls skill discovery.
type SkillsConfig struct {
	Enabled *bool    `json:"enabled"`
	Dirs    []string `json:"dirs"`
}

// Default returns a config with sensible defaults applied.
func Default() *Config {
	yes := true
	return &Config{
		Server: DefaultServer(),
		Provider: ProviderConfig{
			Kind:      ProviderOpenAI,
			Model:     "gpt-4o-mini",
			MaxTokens: 8192,
		},
		Agent: AgentConfig{
			Name:             "prajnaeye",
			MaxTurns:         100,
			MaxContextTokens: 120000,
			CompactThreshold: 0.8,
			StreamOutput:     boolPtr(yes),
		},
		Tools: ToolsConfig{
			EnableBash:      boolPtr(yes),
			EnableTodo:      boolPtr(yes),
			BashTimeoutSecs: 120,
		},
		Memory: MemoryConfig{Enabled: boolPtr(yes), TokenBudget: 6000},
		Skills: SkillsConfig{Enabled: boolPtr(yes)},
	}
}

// DefaultPaths lists config file candidates in precedence order.
func DefaultPaths() []string {
	var out []string
	if wd, err := os.Getwd(); err == nil {
		out = append(out,
			filepath.Join(wd, "prajnaeye.json"),
			filepath.Join(wd, ".prajnaeye", "config.json"),
		)
	}
	if dir, err := os.UserConfigDir(); err == nil {
		out = append(out, filepath.Join(dir, "prajnaeye", "config.json"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".prajnaeye", "config.json"))
	}
	return out
}

// Load reads the first existing config file and applies the environment.
func Load(path string) (*Config, error) {
	cfg := Default()
	candidates := []string{path}
	if path == "" {
		candidates = DefaultPaths()
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("read config %s: %w", p, err)
		}
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", p, err)
		}
		break
	}
	cfg.applyEnv()
	cfg.normalize()
	return cfg, nil
}

func (c *Config) applyEnv() {
	if v := firstEnv("PRAJNAEYE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY"); v != "" {
		if c.Provider.APIKey == "" {
			c.Provider.APIKey = v
		}
	}
	if v := os.Getenv("PRAJNAEYE_MODEL"); v != "" {
		c.Provider.Model = v
	}
	if v := os.Getenv("PRAJNAEYE_BASE_URL"); v != "" {
		c.Provider.BaseURL = v
	}
	if v := os.Getenv("PRAJNAEYE_PROVIDER"); v != "" {
		c.Provider.Kind = ProviderKind(strings.ToLower(v))
	}
	if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" && c.Provider.Kind == "" {
		c.Provider.Kind = ProviderAnthropic
		if c.Provider.APIKey == "" {
			c.Provider.APIKey = v
		}
	}
	if v := os.Getenv("PRAJNAEYE_MAX_TOKENS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.Provider.MaxTokens = n
		}
	}
	if v := os.Getenv("PRAJNAEYE_TEMPERATURE"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			c.Provider.Temperature = &f
		}
	}
	if v := os.Getenv("PRAJNAEYE_MAX_TURNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.Agent.MaxTurns = n
		}
	}
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func (c *Config) normalize() {
	if c.Provider.Kind == "" {
		if strings.HasPrefix(strings.ToLower(c.Provider.Model), "claude") {
			c.Provider.Kind = ProviderAnthropic
		} else {
			c.Provider.Kind = ProviderOpenAI
		}
	}
	c.Provider.Kind = ProviderKind(strings.ToLower(string(c.Provider.Kind)))
	if c.Provider.MaxTokens <= 0 {
		c.Provider.MaxTokens = 8192
	}
	if c.Agent.MaxTurns <= 0 {
		c.Agent.MaxTurns = 100
	}
	if c.Agent.Name == "" {
		c.Agent.Name = "prajnaeye"
	}
	if c.Agent.MaxContextTokens <= 0 {
		c.Agent.MaxContextTokens = 120000
	}
	if c.Agent.CompactThreshold <= 0 || c.Agent.CompactThreshold > 1 {
		c.Agent.CompactThreshold = 0.8
	}
	if c.Tools.BashTimeoutSecs <= 0 {
		c.Tools.BashTimeoutSecs = 120
	}
	if c.Tools.BashDenied == nil {
		c.Tools.BashDenied = []string{"rm -rf /", "mkfs", ":(){ :|:& };:"}
	}
	if c.Memory.TokenBudget <= 0 {
		c.Memory.TokenBudget = 6000
	}
	if c.Skills.Enabled == nil {
		yes := true
		c.Skills.Enabled = &yes
	}
}

// Bool resolves an optional boolean with a fallback.
func Bool(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

// SkillDirs returns the skill roots including conventional defaults.
func (c *Config) SkillDirs(workspace string) []string {
	dirs := append([]string{}, c.Skills.Dirs...)
	dirs = append(dirs,
		filepath.Join(workspace, ".prajnaeye", "skills"),
		filepath.Join(workspace, "skills"),
	)
	if dir, err := os.UserConfigDir(); err == nil {
		dirs = append(dirs, filepath.Join(dir, "prajnaeye", "skills"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".prajnaeye", "skills"))
	}
	return dirs
}

// Timeout converts the configured bash timeout to a duration.
func (c *Config) BashTimeout() time.Duration {
	return time.Duration(c.Tools.BashTimeoutSecs) * time.Second
}

func boolPtr(v bool) *bool { return &v }
