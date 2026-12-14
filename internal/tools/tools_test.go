package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	dir := t.TempDir()
	reg := NewRegistry()
	NewFileTools(dir).Register(reg)
	return reg, dir
}

func call(t *testing.T, reg *Registry, name, args string) Result {
	t.Helper()
	res, err := reg.Call(context.Background(), name, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func TestFileToolsRoundTrip(t *testing.T) {
	reg, dir := newTestRegistry(t)

	res := call(t, reg, "Write", `{"file_path":"pkg/a.txt","content":"line1\nline2\nline3\n"}`)
	if res.IsError {
		t.Fatalf("write failed: %s", res.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "pkg", "a.txt")); err != nil {
		t.Fatalf("file not created: %v", err)
	}

	res = call(t, reg, "Read", `{"file_path":"pkg/a.txt","offset":2,"limit":1}`)
	if !strings.Contains(res.Output, "line2") || strings.Contains(res.Output, "line1") {
		t.Fatalf("read output = %q", res.Output)
	}

	res = call(t, reg, "Edit", `{"file_path":"pkg/a.txt","old_string":"line2","new_string":"LINE2"}`)
	if res.IsError {
		t.Fatalf("edit failed: %s", res.Output)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "pkg", "a.txt"))
	if !strings.Contains(string(data), "LINE2") {
		t.Fatalf("edit not applied: %s", data)
	}

	res = call(t, reg, "edit_file", `{"path":"pkg/a.txt","old_string":"missing","new_string":"x"}`)
	if !res.IsError {
		t.Fatalf("expected error for missing old_string, got %q", res.Output)
	}
}

func TestFileToolsRejectEscape(t *testing.T) {
	reg, _ := newTestRegistry(t)
	res, err := reg.Call(context.Background(), "read_file", json.RawMessage(`{"path":"../../etc/passwd"}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected escape rejection, got %q", res.Output)
	}
}

func TestGlobAndGrep(t *testing.T) {
	reg, _ := newTestRegistry(t)
	call(t, reg, "write_file", `{"path":"src/one.go","content":"package src\nfunc Alpha() {}\n"}`)
	call(t, reg, "write_file", `{"path":"src/nested/two.go","content":"package nested\nfunc Beta() {}\n"}`)
	call(t, reg, "write_file", `{"path":"notes.md","content":"# notes\nAlpha is here\n"}`)

	res := call(t, reg, "Glob", `{"pattern":"**/*.go"}`)
	if !strings.Contains(res.Output, "one.go") || !strings.Contains(res.Output, "two.go") {
		t.Fatalf("glob output = %q", res.Output)
	}
	if strings.Contains(res.Output, "notes.md") {
		t.Fatalf("glob included non matching file: %q", res.Output)
	}

	res = call(t, reg, "Grep", `{"pattern":"Alpha","include":"*.go"}`)
	if !strings.Contains(res.Output, "one.go") || !strings.Contains(res.Output, "Alpha") {
		t.Fatalf("grep output = %q", res.Output)
	}
	if strings.Contains(res.Output, "notes.md") {
		t.Fatalf("grep ignored include filter: %q", res.Output)
	}
}

func TestBashTool(t *testing.T) {
	dir := t.TempDir()
	reg := NewRegistry()
	b := NewBashTool(dir)
	reg.Register(b)

	res := call(t, reg, "bash", `{"command":"echo hello && exit 3"}`)
	if !res.IsError {
		t.Fatalf("expected non zero exit to be an error result: %+v", res)
	}
	if !strings.Contains(res.Output, "hello") || !strings.Contains(res.Output, "exit code: 3") {
		t.Fatalf("output = %q", res.Output)
	}

	res = call(t, reg, "bash", `{"command":"pwd"}`)
	if strings.TrimSpace(res.Output) != dir {
		t.Fatalf("pwd = %q, want %q", res.Output, dir)
	}

	res = call(t, reg, "bash", `{"command":"sleep 5","timeout_seconds":1}`)
	if !res.IsError || !strings.Contains(res.Output, "timed out") {
		t.Fatalf("timeout result = %q", res.Output)
	}
}

func TestBashDeniedPattern(t *testing.T) {
	b := NewBashTool(t.TempDir())
	if _, err := b.Run(context.Background(), json.RawMessage(`{"command":"mkfs.ext4 /dev/disk0"}`)); err != nil {
		t.Fatalf("run: %v", err)
	}
	res := call(t, func() *Registry {
		r := NewRegistry()
		r.Register(b)
		return r
	}(), "bash", `{"command":"mkfs.ext4 /dev/disk0"}`)
	if !res.IsError || !strings.Contains(res.Output, "forbidden") {
		t.Fatalf("denied result = %q", res.Output)
	}
}

func TestTodoTool(t *testing.T) {
	todo := NewTodoTool()
	reg := NewRegistry()
	reg.Register(todo)
	res := call(t, reg, "TodoWrite", `{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"}]}`)
	if !strings.Contains(res.Output, "[x] a") || !strings.Contains(res.Output, "[-] b") {
		t.Fatalf("todo output = %q", res.Output)
	}
	if items := todo.Items(); len(items) != 2 || items[0].Status != TodoCompleted {
		t.Fatalf("items = %+v", items)
	}
}

func TestRegistryDefsAndUnknownTool(t *testing.T) {
	reg, _ := newTestRegistry(t)
	defs := reg.Defs()
	if len(defs) == 0 {
		t.Fatal("no defs")
	}
	for _, d := range defs {
		if len(d.InputSchema) == 0 || d.Name == "" {
			t.Fatalf("incomplete def %+v", d)
		}
		var schema map[string]any
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatalf("schema for %s is not JSON: %v", d.Name, err)
		}
		if schema["type"] != "object" {
			t.Fatalf("schema for %s lacks object type", d.Name)
		}
	}
	res := call(t, reg, "nope", `{}`)
	if !res.IsError || !strings.Contains(res.Output, "unknown tool") {
		t.Fatalf("unknown tool result = %q", res.Output)
	}
}
