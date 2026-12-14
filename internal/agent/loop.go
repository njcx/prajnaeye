package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/njcx/prajnaeye/internal/llm"
	"github.com/njcx/prajnaeye/internal/memory"
	"github.com/njcx/prajnaeye/internal/skills"
	"github.com/njcx/prajnaeye/internal/tools"
)

// EventKind classifies agent events delivered to observers.
type EventKind string

const (
	EventText       EventKind = "text"
	EventThinking   EventKind = "thinking"
	EventToolStart  EventKind = "tool_start"
	EventToolResult EventKind = "tool_result"
	EventTurnEnd    EventKind = "turn_end"
	EventCompact    EventKind = "compact"
	EventNotice     EventKind = "notice"
	EventError      EventKind = "error"
)

// Event is emitted by the agent while it works.
type Event struct {
	Kind     EventKind
	Text     string
	ToolName string
	ToolID   string
	Args     json.RawMessage
	Result   *tools.Result
	Turn     int
	Usage    *llm.Usage
}

// Observer receives agent events. Implementations must be safe for
// concurrent use when ParallelTools is enabled.
type Observer func(Event)

// Options configures an Agent.
type Options struct {
	Provider         llm.Provider
	Registry         *tools.Registry
	Memory           *memory.Store
	Skills           *skills.Library
	SystemPrompt     string
	Name             string
	Workspace        string
	MaxTurns         int
	MaxContextTokens int
	CompactThreshold float64
	ParallelTools    bool
	Temperature      *float64
	ThinkingBudget   int
	MaxTokens        int
	Observer         Observer
	Store            *Store
	RequestOnly      bool // omit host environment and preserve supplied history
}

// Agent drives a tool using conversation against a provider.
type Agent struct {
	opts    Options
	builder *PromptBuilder

	mu       sync.Mutex
	messages []llm.Message
	usage    llm.Usage
}

// New creates an agent from options.
func New(opts Options) *Agent {
	if opts.Name == "" {
		opts.Name = "prajnaeye"
	}
	if opts.MaxTurns <= 0 {
		opts.MaxTurns = 100
	}
	if opts.MaxContextTokens <= 0 {
		opts.MaxContextTokens = 120000
	}
	if opts.CompactThreshold <= 0 || opts.CompactThreshold > 1 {
		opts.CompactThreshold = 0.8
	}
	a := &Agent{opts: opts}
	a.builder = &PromptBuilder{
		Base:      opts.SystemPrompt,
		Workspace: opts.Workspace,
		Memory:    opts.Memory,
		Skills:    opts.Skills,
		Registry:  opts.Registry,
	}
	return a
}

// Messages returns a copy of the transcript.
func (a *Agent) Messages() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]llm.Message, len(a.messages))
	copy(out, a.messages)
	return out
}

// Usage returns accumulated token usage.
func (a *Agent) Usage() llm.Usage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usage
}

// Reset clears the transcript.
func (a *Agent) Reset() {
	a.mu.Lock()
	a.messages = nil
	a.usage = llm.Usage{}
	a.mu.Unlock()
}

// SetMessages replaces the transcript.
func (a *Agent) SetMessages(msgs []llm.Message) {
	a.mu.Lock()
	a.messages = append([]llm.Message(nil), msgs...)
	a.mu.Unlock()
}

func (a *Agent) emit(ev Event) {
	if a.opts.Observer != nil {
		a.opts.Observer(ev)
	}
}

// Ask runs one user turn to completion and returns the final assistant text.
func (a *Agent) Ask(ctx context.Context, input string) (string, error) {
	a.mu.Lock()
	a.messages = append(a.messages, llm.UserText(input))
	a.mu.Unlock()

	return a.run(ctx)
}

// Run continues the loop from the current transcript.
func (a *Agent) Run(ctx context.Context) (string, error) { return a.run(ctx) }

func (a *Agent) run(ctx context.Context) (string, error) {
	var finalText string
	for turn := 1; turn <= a.opts.MaxTurns; turn++ {
		if err := ctx.Err(); err != nil {
			return finalText, err
		}
		if !a.opts.RequestOnly {
			a.maybeCompact(ctx)
		}

		resp, err := a.complete(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return finalText, err
			}
			a.emit(Event{Kind: EventError, Text: err.Error(), Turn: turn})
			return finalText, err
		}

		a.mu.Lock()
		a.messages = append(a.messages, resp.Message)
		a.usage.Add(resp.Usage)
		a.mu.Unlock()

		if text := resp.Text(); strings.TrimSpace(text) != "" {
			finalText = text
		}

		toolUses := resp.Message.ToolUses()
		if len(toolUses) == 0 {
			u := resp.Usage
			a.emit(Event{Kind: EventTurnEnd, Turn: turn, Usage: &u})
			a.persist()
			return finalText, nil
		}

		results := a.executeTools(ctx, toolUses, turn)

		a.mu.Lock()
		a.messages = append(a.messages, llm.UserMessage(results...))
		a.mu.Unlock()
	}

	a.emit(Event{Kind: EventNotice, Text: fmt.Sprintf("reached the %d turn limit", a.opts.MaxTurns)})
	a.persist()
	return finalText, nil
}

// complete issues one streaming completion and forwards deltas to observers.
func (a *Agent) complete(ctx context.Context) (*llm.Response, error) {
	system := a.opts.SystemPrompt
	if a.opts.RequestOnly {
		system = strings.ReplaceAll(system, "{{name}}", a.opts.Name)
	} else {
		system = a.builder.Build(a.opts.Name)
	}

	a.mu.Lock()
	msgs := make([]llm.Message, len(a.messages))
	copy(msgs, a.messages)
	a.mu.Unlock()

	req := &llm.Request{
		System:         system,
		Messages:       msgs,
		MaxTokens:      a.opts.MaxTokens,
		Temperature:    a.opts.Temperature,
		ThinkingBudget: a.opts.ThinkingBudget,
	}
	if a.opts.Registry != nil {
		req.Tools = a.opts.Registry.Defs()
	}

	handler := func(d llm.Delta) error {
		if d.Text != "" {
			a.emit(Event{Kind: EventText, Text: d.Text})
		}
		if d.Thinking != "" {
			a.emit(Event{Kind: EventThinking, Text: d.Thinking})
		}
		return ctx.Err()
	}
	return a.opts.Provider.Stream(ctx, req, handler)
}

// executeTools runs every requested tool and returns the result blocks in the
// same order the model requested them.
func (a *Agent) executeTools(ctx context.Context, uses []llm.ContentBlock, turn int) []llm.ContentBlock {
	results := make([]llm.ContentBlock, len(uses))
	if a.opts.Registry == nil {
		for i, u := range uses {
			results[i] = llm.ToolResultBlock(u.ID, "no tools are configured", true)
		}
		return results
	}

	runOne := func(i int, u llm.ContentBlock) {
		a.emit(Event{Kind: EventToolStart, ToolName: u.Name, ToolID: u.ID, Args: u.Input, Turn: turn})
		start := time.Now()
		res, err := a.opts.Registry.Call(ctx, u.Name, u.Input)
		if err != nil {
			res = tools.ErrorResult("%v", err)
		}
		out := res.Output
		if out == "" {
			out = "(no output)"
		}
		results[i] = llm.ToolResultBlock(u.ID, out, res.IsError)
		a.emit(Event{
			Kind:     EventToolResult,
			ToolName: u.Name,
			ToolID:   u.ID,
			Result:   &res,
			Turn:     turn,
			Text:     time.Since(start).Round(time.Millisecond).String(),
		})
	}

	if a.opts.ParallelTools && len(uses) > 1 {
		var wg sync.WaitGroup
		for i, u := range uses {
			wg.Add(1)
			go func(i int, u llm.ContentBlock) {
				defer wg.Done()
				runOne(i, u)
			}(i, u)
		}
		wg.Wait()
		return results
	}

	for i, u := range uses {
		runOne(i, u)
	}
	return results
}

// maybeCompact trims the transcript when it approaches the context budget.
func (a *Agent) maybeCompact(ctx context.Context) {
	a.mu.Lock()
	tokens := llm.EstimateMessagesTokens(a.messages)
	a.mu.Unlock()

	limit := int(float64(a.opts.MaxContextTokens) * a.opts.CompactThreshold)
	if tokens < limit {
		return
	}

	a.mu.Lock()
	msgs := a.messages
	if len(msgs) <= 4 {
		a.mu.Unlock()
		return
	}
	// Keep the first user message for grounding and the most recent turns.
	keepFrom := len(msgs) - 8
	if keepFrom < 2 {
		keepFrom = 2
	}
	head := msgs[:1]
	tail := msgs[keepFrom:]
	summary := llm.UserText(summarizeDropped(msgs[1:keepFrom]))
	rebuilt := make([]llm.Message, 0, len(head)+1+len(tail))
	rebuilt = append(rebuilt, head...)
	rebuilt = append(rebuilt, summary)
	rebuilt = append(rebuilt, tail...)
	a.messages = rebuilt
	a.mu.Unlock()

	a.emit(Event{
		Kind: EventCompact,
		Text: fmt.Sprintf("context compacted from ~%d to ~%d tokens", tokens, llm.EstimateMessagesTokens(rebuilt)),
	})
}

func summarizeDropped(msgs []llm.Message) string {
	var b strings.Builder
	b.WriteString("[conversation summary] Earlier turns were compacted to save context. Key points:\n")
	for _, m := range msgs {
		text := strings.TrimSpace(m.Text())
		if text == "" {
			continue
		}
		if len(text) > 400 {
			text = text[:400] + "..."
		}
		fmt.Fprintf(&b, "- %s: %s\n", m.Role, text)
	}
	return b.String()
}

func (a *Agent) persist() {
	if a.opts.Store == nil {
		return
	}
	a.mu.Lock()
	msgs := make([]llm.Message, len(a.messages))
	copy(msgs, a.messages)
	usage := a.usage
	a.mu.Unlock()
	_ = a.opts.Store.Save(msgs, usage)
}
