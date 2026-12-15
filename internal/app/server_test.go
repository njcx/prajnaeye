package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/njcx/prajnaeye/internal/config"
	"github.com/njcx/prajnaeye/internal/llm"
)

type requestProvider func(*llm.Request) (*llm.Response, error)

func (requestProvider) Name() string  { return "fake" }
func (requestProvider) Model() string { return "fake" }
func (p requestProvider) Stream(_ context.Context, r *llm.Request, _ llm.StreamHandler) (*llm.Response, error) {
	return p(r)
}

func TestServerRunnerToolPolicyAndIsolation(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		allow, disable, enabled bool
	}{
		{name: "default"}, {name: "allowed", allow: true, enabled: true}, {name: "disabled", allow: true, disable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg config.Config
			if tc.allow {
				cfg.Server.AllowTools = []string{messageCountTool}
			}
			if tc.disable {
				cfg.Server.DisableTools = []string{messageCountTool}
			}
			cfg.Agent.MaxContextTokens = 1 // HTTP requests must not compact supplied history.
			provider := requestProvider(func(r *llm.Request) (*llm.Response, error) {
				if r.System != "" || len(r.Tools) > 1 || (len(r.Tools) == 1 && r.Tools[0].Name != messageCountTool) || (len(r.Tools) == 1) != tc.enabled {
					return nil, fmt.Errorf("unexpected prompt or tool definitions")
				}
				initial := []llm.Message{llm.UserText("first"), llm.AssistantText("reply"), llm.UserText("last")}
				if reflect.DeepEqual(r.Messages, initial) {
					return &llm.Response{Message: llm.AssistantMessage(llm.ToolUseBlock("count", messageCountTool, []byte(`{}`)), llm.ToolUseBlock("forbidden", "Bash", []byte(`{}`))), Usage: llm.Usage{InputTokens: 1}}, nil
				}
				if len(r.Messages) != 5 || !reflect.DeepEqual(r.Messages[:3], initial) {
					return nil, fmt.Errorf("unexpected transcript: %v", r.Messages)
				}
				results := r.Messages[4].ToolResults()
				if len(results) != 2 || !results[1].IsError || results[0].IsError == tc.enabled || (tc.enabled && results[0].Text != "3") {
					return nil, fmt.Errorf("unexpected tool results: %v", results)
				}
				return &llm.Response{Message: llm.AssistantText("done"), Usage: llm.Usage{InputTokens: 1}}, nil
			})
			runner := newServerRunner(&cfg, provider)
			for i := 0; i < 8; i++ {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					t.Parallel()
					text, usage, err := runner.Run(context.Background(), []llm.Message{llm.UserText("first"), llm.AssistantText("reply"), llm.UserText("last")}, nil)
					if err != nil || text != "done" || usage.InputTokens != 2 {
						t.Fatalf("Run = %q, %+v, %v", text, usage, err)
					}
				})
			}
		})
	}
}

func TestValidateServerToolsUnknown(t *testing.T) {
	for _, cfg := range []config.ServerConfig{{AllowTools: []string{"Read"}}, {DisableTools: []string{"Read"}}} {
		if err := ValidateServerTools(&config.Config{Server: cfg}); err == nil {
			t.Fatal("accepted unknown name")
		}
	}
}

func TestServerRunnerSelectedPromptBodies(t *testing.T) {
	cfg := config.Default()
	cfg.Provider.APIKey = "unused-test-key"
	cfg.Agent.SystemPrompt = "base"
	cfg.Server.SkillDir = t.TempDir()
	for name, body := range map[string]string{
		"selected.md":   "---\nname: selected\ndescription: never inject this metadata\n---\nselected prompt",
		"unselected.md": "unselected prompt",
	} {
		if err := os.WriteFile(filepath.Join(cfg.Server.SkillDir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Server.Skills = []string{"selected"}
	r, err := NewServerRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.ConnectMCP(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.opts.Provider = requestProvider(func(req *llm.Request) (*llm.Response, error) {
		if req.System != "base\n\nselected prompt" || len(req.Tools) != 0 {
			return nil, fmt.Errorf("unexpected prompt %q or tools %v", req.System, req.Tools)
		}
		return &llm.Response{Message: llm.AssistantText("done")}, nil
	})
	if _, _, err := r.Run(context.Background(), []llm.Message{llm.UserText("hello")}, nil); err != nil {
		t.Fatal(err)
	}
	cfg.Server.Skills = []string{"missing"}
	if _, err := NewServerRunner(cfg); err == nil {
		t.Fatal("accepted missing selected skill")
	}
}
