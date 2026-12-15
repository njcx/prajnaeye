package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerExtensionSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*ServerConfig)
		want   string
	}{
		{"valid", func(*ServerConfig) {}, ""},
		{"relative skills root", func(s *ServerConfig) { s.SkillDir = "skills" }, "skill_dir"},
		{"traversal skill", func(s *ServerConfig) { s.Skills[0] = "../other" }, "server.skills"},
		{"duplicate skill", func(s *ServerConfig) { s.Skills = append(s.Skills, s.Skills[0]) }, "server.skills"},
		{"non HTTP", func(s *ServerConfig) { s.MCP[0].URL = "file:///tmp/mcp" }, "URL"},
		{"credentials", func(s *ServerConfig) { s.MCP[0].URL = "https://user:private@example.test/mcp" }, "URL"},
		{"stdio", func(s *ServerConfig) {
			s.MCP[0].URL = ""
			s.MCP[0].Command = "fixture"
			s.MCP[0].Args = []string{"--stdio"}
		}, ""},
		{"mixed transports", func(s *ServerConfig) { s.MCP[0].Command = "fixture" }, "combine"},
		{"HTTP with args", func(s *ServerConfig) { s.MCP[0].Args = []string{"--stdio"} }, "combine"},
		{"missing transport", func(s *ServerConfig) { s.MCP[0].URL = "" }, "command"},
		{"duplicate ID", func(s *ServerConfig) { s.MCP = append(s.MCP, s.MCP[0]) }, "unique ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultServer()
			s.SkillDir = t.TempDir()
			s.Skills = []string{"weather-summary"}
			s.MCP = []MCPServer{{ID: "weather", URL: "https://example.test/mcp"}}
			tc.change(&s)
			err := s.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Validate() = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestServerMCPRejectsLegacyTools(t *testing.T) {
	var cfg Config
	err := json.Unmarshal([]byte(`{"server":{"mcp":[{"id":"weather","url":"https://example.test/mcp","tools":[]}]}}`), &cfg)
	if err == nil || !strings.Contains(err.Error(), "server.mcp[].tools") {
		t.Fatalf("Unmarshal() = %v; want legacy field error", err)
	}
}

func TestServerMCPDoesNotInheritCLIEndpoints(t *testing.T) {
	var cfg Config
	if err := json.Unmarshal([]byte(`{"mcp_servers":[{"name":"cli","command":"fixture"}]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.MCPServers) != 1 || len(cfg.Server.MCP) != 0 {
		t.Fatalf("CLI and server MCP configuration were not separate")
	}
}
