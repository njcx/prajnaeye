package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAllParsesFrontMatter(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "pdf", "---\nname: pdf-tools\ndescription: Extract text from PDFs\nwhen_to_use: when the user attaches a pdf\n---\n\nUse pdftotext.\n")
	writeSkill(t, root, "plain", "# Plain skill\n\nNo front matter here.\n")

	found, err := LoadAll([]string{root})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("skills = %d, want 2: %+v", len(found), found)
	}
	var pdf *Skill
	for i := range found {
		if found[i].Name == "pdf-tools" {
			pdf = &found[i]
		}
	}
	if pdf == nil {
		t.Fatalf("pdf-tools not parsed: %+v", found)
	}
	if pdf.Description != "Extract text from PDFs" {
		t.Fatalf("description = %q", pdf.Description)
	}
	if pdf.WhenToUse != "when the user attaches a pdf" {
		t.Fatalf("when_to_use = %q", pdf.WhenToUse)
	}
	if !strings.Contains(pdf.Body, "Use pdftotext") {
		t.Fatalf("body = %q", pdf.Body)
	}
}

func TestActivationInjectsBody(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "style", "---\nname: style\ndescription: House style\n---\n\nUse tabs, not spaces.\n")
	found, _ := LoadAll([]string{root})
	lib := NewLibrary(found)

	if strings.Contains(lib.Render(), "Use tabs") {
		t.Fatal("inactive skill leaked into prompt")
	}
	if _, err := lib.Activate("style"); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if !strings.Contains(lib.Render(), "Use tabs, not spaces.") {
		t.Fatalf("active render = %q", lib.Render())
	}
	if !strings.Contains(lib.Index(), "style") {
		t.Fatalf("index = %q", lib.Index())
	}
	lib.Deactivate("style")
	if strings.Contains(lib.Render(), "Use tabs") {
		t.Fatal("deactivate did not remove body")
	}
	if _, err := lib.Activate("missing"); err == nil {
		t.Fatal("expected error for unknown skill")
	}
}

func TestSkillToolActions(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "sec", "---\nname: sec\ndescription: Security review\n---\n\nCheck for injection.\n")
	found, _ := LoadAll([]string{root})
	tool := NewTool(NewLibrary(found))

	res, err := tool.Run(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(res.Output, "sec") {
		t.Fatalf("list output = %q", res.Output)
	}

	res, err = tool.Run(context.Background(), json.RawMessage(`{"action":"activate","name":"sec"}`))
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if !strings.Contains(res.Output, "Check for injection") {
		t.Fatalf("activate output = %q", res.Output)
	}

	res, _ = tool.Run(context.Background(), json.RawMessage(`{"action":"activate","name":"ghost"}`))
	if !res.IsError {
		t.Fatalf("expected error for unknown skill: %+v", res)
	}
}
