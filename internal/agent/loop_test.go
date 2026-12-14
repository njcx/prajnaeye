package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/njcx/prajnaeye/internal/llm"
	"github.com/njcx/prajnaeye/internal/memory"
	"github.com/njcx/prajnaeye/internal/tools"
)

// fakeProvider replays a fixed sequence of responses.
type fakeProvider struct {
	responses []*llm.Response
	calls     int
	lastReq   *llm.Request
	err       error
}

func (f *fakeProvider) Name() string  { return "fake" }
func (f *fakeProvider) Model() string { return "fake-1" }

func (f *fakeProvider) Stream(ctx context.Context, req *llm.Request, onDelta llm.StreamHandler) (*llm.Response, error) {
	f.lastReq = req
	if f.err != nil {
		return nil, f.err
	}
	if f.calls >= len(f.responses) {
		return nil, errors.New("fake provider exhausted")
	}
	resp := f.responses[f.calls]
	f.calls++
	if onDelta != nil {
		if t := resp.Text(); t != "" {
			if err := onDelta(llm.Delta{Text: t}); err != nil {
				return nil, err
			}
		}
	}
	return resp, nil
}

func newFakeAgent(t *testing.T, provider llm.Provider, reg *tools.Registry) *Agent {
	t.Helper()
	return New(Options{
		Provider:         provider,
		Registry:         reg,
		Name:             "tester",
		Workspace:        t.TempDir(),
		MaxTurns:         5,
		MaxContextTokens: 100000,
	})
}

func TestAskReturnsTextWithoutTools(t *testing.T) {
	fp := &fakeProvider{responses: []*llm.Response{
		{Message: llm.AssistantMessage(llm.TextBlock("done")), StopReason: llm.StopEndTurn},
	}}
	a := newFakeAgent(t, fp, tools.NewRegistry())

	out, err := a.Ask(context.Background(), "hello")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if out != "done" {
		t.Fatalf("output = %q", out)
	}
	if len(a.Messages()) != 2 {
		t.Fatalf("messages = %d, want 2", len(a.Messages()))
	}
	if !strings.Contains(fp.lastReq.System, "tester") {
		t.Fatalf("system prompt missing name: %q", fp.lastReq.System)
	}
}

func TestAskExecutesToolsAndLoops(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(tools.NewTodoTool())

	var observed []Event
	fp := &fakeProvider{responses: []*llm.Response{
		{
			Message: llm.AssistantMessage(
				llm.TextBlock("planning"),
				llm.ToolUseBlock("t1", "todo_write", json.RawMessage(`{"todos":[{"content":"step","status":"in_progress"}]}`)),
			),
			StopReason: llm.StopToolUse,
		},
		{Message: llm.AssistantMessage(llm.TextBlock("all finished")), StopReason: llm.StopEndTurn},
	}}
	a := New(Options{
		Provider:  fp,
		Registry:  reg,
		Name:      "tester",
		Workspace: t.TempDir(),
		MaxTurns:  5,
		Observer:  func(ev Event) { observed = append(observed, ev) },
	})

	out, err := a.Ask(context.Background(), "do two steps")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if out != "all finished" {
		t.Fatalf("output = %q", out)
	}

	msgs := a.Messages()
	if len(msgs) != 4 {
		t.Fatalf("messages = %d, want 4: %v", len(msgs), msgs)
	}
	results := msgs[2].ToolResults()
	if len(results) != 1 || results[0].ToolUseID != "t1" {
		t.Fatalf("tool result message = %+v", msgs[2])
	}
	if !strings.Contains(results[0].Text, "[-] step") {
		t.Fatalf("tool output = %q", results[0].Text)
	}

	var sawStart, sawResult bool
	for _, ev := range observed {
		switch ev.Kind {
		case EventToolStart:
			sawStart = true
		case EventToolResult:
			sawResult = true
		}
	}
	if !sawStart || !sawResult {
		t.Fatalf("missing tool events: %+v", observed)
	}
}

func TestUnknownToolBecomesErrorResult(t *testing.T) {
	fp := &fakeProvider{responses: []*llm.Response{
		{Message: llm.AssistantMessage(llm.ToolUseBlock("t1", "nope", nil)), StopReason: llm.StopToolUse},
		{Message: llm.AssistantMessage(llm.TextBlock("recovered")), StopReason: llm.StopEndTurn},
	}}
	a := newFakeAgent(t, fp, tools.NewRegistry())

	if _, err := a.Ask(context.Background(), "go"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	results := a.Messages()[2].ToolResults()
	if len(results) != 1 || !results[0].IsError || !strings.Contains(results[0].Text, "unknown tool") {
		t.Fatalf("results = %+v", results)
	}
}

func TestParallelToolExecutionKeepsOrder(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(&echoTool{})
	fp := &fakeProvider{responses: []*llm.Response{
		{Message: llm.AssistantMessage(
			llm.ToolUseBlock("a", "echo", json.RawMessage(`{"value":"first"}`)),
			llm.ToolUseBlock("b", "echo", json.RawMessage(`{"value":"second"}`)),
		), StopReason: llm.StopToolUse},
		{Message: llm.AssistantMessage(llm.TextBlock("ok")), StopReason: llm.StopEndTurn},
	}}
	a := New(Options{
		Provider:      fp,
		Registry:      reg,
		Name:          "tester",
		Workspace:     t.TempDir(),
		MaxTurns:      5,
		ParallelTools: true,
	})

	if _, err := a.Ask(context.Background(), "go"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	results := a.Messages()[2].ToolResults()
	if len(results) != 2 || results[0].ToolUseID != "a" || results[1].ToolUseID != "b" {
		t.Fatalf("results order = %+v", results)
	}
	if results[0].Text != "first" || results[1].Text != "second" {
		t.Fatalf("results content = %+v", results)
	}
}

type echoTool struct{}

func (e *echoTool) Name() string        { return "echo" }
func (e *echoTool) Description() string { return "echo back the value" }
func (e *echoTool) Schema() map[string]any {
	return tools.NewSchema().Prop("value", "string", "value").Require("value").Build()
}
func (e *echoTool) Run(ctx context.Context, raw json.RawMessage) (tools.Result, error) {
	var args struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return tools.Result{}, err
	}
	return tools.TextResult(args.Value), nil
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func TestPromptIncludesMemory(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(dir+"/AGENT.md", "Always write tests first."); err != nil {
		t.Fatal(err)
	}
	mem := memory.NewStore(dir)
	mem.IncludeGlobal = false

	fp := &fakeProvider{responses: []*llm.Response{
		{Message: llm.AssistantMessage(llm.TextBlock("ok")), StopReason: llm.StopEndTurn},
	}}
	a := New(Options{
		Provider:  fp,
		Registry:  tools.NewRegistry(),
		Memory:    mem,
		Name:      "tester",
		Workspace: dir,
	})
	b := &PromptBuilder{Memory: mem, Workspace: dir}
	prompt := b.Build("tester")
	if !strings.Contains(prompt, "Always write tests first.") {
		t.Fatalf("memory missing from prompt: %s", prompt)
	}
	_ = a
}

func TestProviderErrorPropagates(t *testing.T) {
	fp := &fakeProvider{err: errors.New("boom")}
	a := newFakeAgent(t, fp, tools.NewRegistry())
	if _, err := a.Ask(context.Background(), "hi"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompactShrinksTranscript(t *testing.T) {
	long := strings.Repeat("x", 4000)
	var responses []*llm.Response
	for i := 0; i < 6; i++ {
		responses = append(responses, &llm.Response{
			Message:    llm.AssistantMessage(llm.TextBlock(long)),
			StopReason: llm.StopEndTurn,
		})
	}
	fp := &fakeProvider{responses: responses}
	a := New(Options{
		Provider:         fp,
		Registry:         tools.NewRegistry(),
		Name:             "tester",
		Workspace:        t.TempDir(),
		MaxContextTokens: 3000,
		CompactThreshold: 0.9,
	})
	for i := 0; i < 6; i++ {
		if _, err := a.Ask(context.Background(), long); err != nil {
			t.Fatalf("ask %d: %v", i, err)
		}
	}
	if got := len(a.Messages()); got > 12 {
		t.Fatalf("transcript not compacted: %d messages", got)
	}
}
