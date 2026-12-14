package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNewWiresMemorySkillsAndTools verifies the whole bootstrap chain.
func TestNewWiresMemorySkillsAndTools(t *testing.T) {
	t.Setenv("PRAJNAEYE_API_KEY", "test-key")
	t.Setenv("PRAJNAEYE_MODEL", "gpt-test")

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "AGENT.md"), []byte("Prefer table driven tests.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(ws, ".prajnaeye", "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: demo\ndescription: A demo skill\n---\n\nDo the demo thing.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := New(context.Background(), Options{
		Workspace:   ws,
		SessionPath: filepath.Join(ws, ".prajnaeye", "session.json"),
		NoMCP:       true,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer a.Close()

	tools := a.Registry.Names()
	for _, want := range []string{"Bash", "Read", "Write", "Edit", "Grep", "Glob", "TodoWrite", "Skill"} {
		found := false
		for _, got := range tools {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("tool %q missing from %v", want, tools)
		}
	}

	if a.Skills == nil || len(a.Skills.List()) != 1 {
		t.Fatalf("skills not loaded: %+v", a.Skills)
	}
	if got := a.Skills.List()[0].Name; got != "demo" {
		t.Fatalf("skill name = %q", got)
	}

	mem := a.MemorySummary()
	if !strings.Contains(mem, "AGENT.md") {
		t.Fatalf("memory summary = %q", mem)
	}

	summary := a.Summary()
	if !strings.Contains(summary, "gpt-test") || !strings.Contains(summary, "skills=1") {
		t.Fatalf("summary = %q", summary)
	}
}

func TestNewRequiresAPIKey(t *testing.T) {
	t.Setenv("PRAJNAEYE_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")

	if _, err := New(context.Background(), Options{Workspace: t.TempDir(), NoMCP: true, NoSkills: true}); err == nil {
		t.Fatal("expected error when no API key is configured")
	}
}
