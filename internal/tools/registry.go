package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/njcx/prajnaeye/internal/llm"
)

// Tool is a callable capability exposed to the model.
type Tool interface {
	Name() string
	Description() string
	// Schema returns the JSON Schema of the tool input object.
	Schema() map[string]any
	// Run executes the tool with raw JSON arguments.
	Run(ctx context.Context, args json.RawMessage) (Result, error)
}

// Result is the outcome of a tool invocation.
type Result struct {
	// Output is what the model sees.
	Output string
	// Display is an optional short summary for the human operator.
	Display string
	IsError bool
}

// TextResult builds a successful plain text result.
func TextResult(s string) Result { return Result{Output: s} }

// ErrorResult builds a failed result.
func ErrorResult(format string, a ...any) Result {
	return Result{Output: fmt.Sprintf(format, a...), IsError: true}
}

// Registry holds the tools available to the agent.
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{tools: map[string]Tool{}}
}

// Register adds a tool, replacing any previous registration with the same name.
func (r *Registry) Register(t Tool) {
	if t == nil {
		return
	}
	name := t.Name()
	if _, exists := r.tools[name]; !exists {
		r.order = append(r.order, name)
	}
	r.tools[name] = t
}

// RegisterAll adds several tools.
func (r *Registry) RegisterAll(ts ...Tool) {
	for _, t := range ts {
		r.Register(t)
	}
}

// Unregister removes a tool by name.
func (r *Registry) Unregister(name string) {
	delete(r.tools, name)
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// Get looks up a tool by name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Names lists registered tool names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// All returns the registered tools in registration order.
func (r *Registry) All() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, n := range r.order {
		if t, ok := r.tools[n]; ok {
			out = append(out, t)
		}
	}
	return out
}

// Defs renders the tool definitions for a completion request.
func (r *Registry) Defs() []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(r.order))
	for _, t := range r.All() {
		schema, err := json.Marshal(t.Schema())
		if err != nil {
			schema = []byte(`{"type":"object","properties":{}}`)
		}
		defs = append(defs, llm.ToolDef{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: schema,
		})
	}
	return defs
}

var legacyToolNames = map[string]string{
	"bash":       "Bash",
	"read_file":  "Read",
	"write_file": "Write",
	"edit_file":  "Edit",
	"grep":       "Grep",
	"glob":       "Glob",
	"todo_write": "TodoWrite",
	"skill":      "Skill",
}

// Call executes a tool by name.
func (r *Registry) Call(ctx context.Context, name string, args json.RawMessage) (Result, error) {
	t, ok := r.Get(name)
	if !ok {
		canonical := legacyToolNames[name]
		if canonical != "" {
			t, ok = r.Get(canonical)
		}
	}
	if !ok {
		return ErrorResult("unknown tool %q, available tools: %s", name, strings.Join(r.Names(), ", ")), nil
	}
	res, err := t.Run(ctx, args)
	if err != nil {
		return ErrorResult("%s: %v", name, err), nil
	}
	return res, nil
}

// SortedNames returns the tool names sorted alphabetically.
func (r *Registry) SortedNames() []string {
	names := r.Names()
	sort.Strings(names)
	return names
}
