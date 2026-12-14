package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/njcx/prajnaeye/internal/agent"
	"github.com/njcx/prajnaeye/internal/config"
	"github.com/njcx/prajnaeye/internal/llm"
	"github.com/njcx/prajnaeye/internal/tools"
)

const messageCountTool = "request_message_count"

// ValidateServerTools validates both lists, including disabled names.
func ValidateServerTools(cfg *config.Config) error {
	for _, list := range [][]string{cfg.Server.AllowTools, cfg.Server.DisableTools} {
		for _, name := range list {
			if name != messageCountTool {
				return fmt.Errorf("unknown server tool %q", name)
			}
		}
	}
	return nil
}

// ServerRunner shares only immutable options and the provider across requests.
type ServerRunner struct {
	opts         agent.Options
	countEnabled bool
}

// NewServerRunner builds the provider without initializing CLI facilities.
func NewServerRunner(cfg *config.Config) (*ServerRunner, error) {
	if err := ValidateServerTools(cfg); err != nil {
		return nil, err
	}
	snapshot := *cfg
	provider, err := buildProvider(&snapshot)
	if err != nil {
		return nil, err
	}
	return newServerRunner(&snapshot, provider), nil
}

func newServerRunner(cfg *config.Config, provider llm.Provider) *ServerRunner {
	var enabled bool
	for _, name := range cfg.Server.AllowTools {
		enabled = enabled || name == messageCountTool
	}
	for _, name := range cfg.Server.DisableTools {
		if name == messageCountTool {
			enabled = false
		}
	}
	var temperature *float64
	if cfg.Provider.Temperature != nil {
		value := *cfg.Provider.Temperature
		temperature = &value
	}
	return &ServerRunner{countEnabled: enabled, opts: agent.Options{
		Provider: provider, RequestOnly: true,
		Name: cfg.Agent.Name, SystemPrompt: strings.TrimSpace(cfg.Agent.SystemPrompt),
		MaxTurns: cfg.Agent.MaxTurns, MaxTokens: cfg.Provider.MaxTokens,
		MaxContextTokens: cfg.Agent.MaxContextTokens, CompactThreshold: cfg.Agent.CompactThreshold,
		Temperature: temperature, ThinkingBudget: cfg.Provider.ThinkingBudget,
	}}
}

// Run processes the supplied transcript in a fresh in-memory agent.
func (r *ServerRunner) Run(ctx context.Context, messages []llm.Message, observer agent.Observer) (string, llm.Usage, error) {
	opts := r.opts
	if limit, ok := ctx.Value(serverTokenLimit{}).(int); ok && limit > 0 && limit < opts.MaxTokens {
		opts.MaxTokens = limit
	}
	opts.Observer = observer
	opts.Registry = tools.NewRegistry()
	if r.countEnabled {
		opts.Registry.Register(requestMessageCount(len(messages)))
	}
	a := agent.New(opts)
	a.SetMessages(messages)
	text, err := a.Run(ctx)
	return text, a.Usage(), err
}

type requestMessageCount int

func (requestMessageCount) Name() string { return messageCountTool }
func (requestMessageCount) Description() string {
	return "Count the messages in the original HTTP request."
}
func (requestMessageCount) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
}
func (count requestMessageCount) Run(ctx context.Context, args json.RawMessage) (tools.Result, error) {
	if err := ctx.Err(); err != nil {
		return tools.Result{}, err
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(args, &input); err != nil || input == nil || len(input) != 0 {
		return tools.ErrorResult("expected an empty JSON object"), nil
	}
	return tools.TextResult(strconv.Itoa(int(count))), nil
}

type serverTokenLimit struct{}

// WithServerTokenLimit applies a per-request ceiling below the configured maximum.
func WithServerTokenLimit(ctx context.Context, limit int) context.Context {
	return context.WithValue(ctx, serverTokenLimit{}, limit)
}
