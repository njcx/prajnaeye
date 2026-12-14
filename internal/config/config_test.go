package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAppliesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Provider.Kind != ProviderOpenAI {
		t.Fatalf("kind = %q", cfg.Provider.Kind)
	}
	if cfg.Agent.MaxTurns != 100 || cfg.Provider.MaxTokens != 8192 {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if !Bool(cfg.Tools.EnableBash, false) {
		t.Fatal("bash should default to enabled")
	}
	if cfg.Agent.CompactThreshold <= 0 {
		t.Fatalf("compact threshold = %v", cfg.Agent.CompactThreshold)
	}
}

func TestLoadParsesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prajnaeye.json")
	content := `{
  "provider": {"kind": "anthropic", "model": "claude-sonnet-4-5", "api_key": "sk-test", "max_tokens": 4096},
  "agent": {"name": "prajnaeye", "max_turns": 7, "system_prompt": "be precise"},
  "tools": {"enable_bash": false, "bash_timeout_seconds": 30},
  "mcp_servers": [{"name": "fs", "command": "npx", "args": ["-y", "server-fs"]}]
}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Provider.Kind != ProviderAnthropic || cfg.Provider.Model != "claude-sonnet-4-5" {
		t.Fatalf("provider = %+v", cfg.Provider)
	}
	if cfg.Provider.MaxTokens != 4096 {
		t.Fatalf("max tokens = %d", cfg.Provider.MaxTokens)
	}
	if cfg.Agent.MaxTurns != 7 || cfg.Agent.SystemPrompt != "be precise" {
		t.Fatalf("agent = %+v", cfg.Agent)
	}
	if Bool(cfg.Tools.EnableBash, true) {
		t.Fatal("bash should be disabled")
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "fs" {
		t.Fatalf("mcp = %+v", cfg.MCPServers)
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("PRAJNAEYE_API_KEY", "env-key")
	t.Setenv("PRAJNAEYE_MODEL", "gpt-4o")
	t.Setenv("PRAJNAEYE_MAX_TURNS", "12")

	cfg, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Provider.APIKey != "env-key" {
		t.Fatalf("api key = %q", cfg.Provider.APIKey)
	}
	if cfg.Provider.Model != "gpt-4o" {
		t.Fatalf("model = %q", cfg.Provider.Model)
	}
	if cfg.Agent.MaxTurns != 12 {
		t.Fatalf("max turns = %d", cfg.Agent.MaxTurns)
	}
}

func TestSkillDirsIncludesDefaults(t *testing.T) {
	cfg := Default()
	dirs := cfg.SkillDirs("/tmp/ws")
	want := filepath.Join("/tmp/ws", ".prajnaeye", "skills")
	for _, d := range dirs {
		if d == want {
			return
		}
	}
	t.Fatalf("default skill dir missing from %v", dirs)
}
