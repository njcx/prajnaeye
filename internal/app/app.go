package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/njcx/prajnaeye/internal/agent"
	"github.com/njcx/prajnaeye/internal/config"
	"github.com/njcx/prajnaeye/internal/llm"
	"github.com/njcx/prajnaeye/internal/mcp"
	"github.com/njcx/prajnaeye/internal/memory"
	"github.com/njcx/prajnaeye/internal/skills"
	"github.com/njcx/prajnaeye/internal/tools"
)

// App wires configuration, provider, tools, memory and skills into an agent.
type App struct {
	Config    *config.Config
	Agent     *agent.Agent
	Registry  *tools.Registry
	Skills    *skills.Library
	Memory    *memory.Store
	MCP       *mcp.Manager
	Todo      *tools.TodoTool
	Store     *agent.Store
	Workspace string
}

// Options controls app construction.
type Options struct {
	// ConfigPath overrides config discovery.
	ConfigPath string
	// Workspace is the agent root, defaults to the process working directory.
	Workspace string
	// Observer receives agent events.
	Observer agent.Observer
	// SessionPath overrides the persisted transcript location.
	SessionPath string
	// Resume loads the persisted transcript before starting.
	Resume bool
	// NoMCP skips MCP server startup.
	NoMCP bool
	// NoSkills skips skill discovery.
	NoSkills bool
}

// New builds an App from configuration and options.
func New(ctx context.Context, opts Options) (*App, error) {
	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return nil, err
	}

	workspace := opts.Workspace
	if workspace == "" {
		if wd, err := os.Getwd(); err == nil {
			workspace = wd
		}
	}
	if abs, err := filepath.Abs(workspace); err == nil {
		workspace = abs
	}

	provider, err := buildProvider(cfg)
	if err != nil {
		return nil, err
	}

	reg := tools.NewRegistry()
	files := tools.NewFileTools(workspace)
	files.Register(reg)

	bashEnabled := config.Bool(cfg.Tools.EnableBash, true)
	bash := tools.NewBashTool(workspace)
	bash.Enabled = &bashEnabled
	bash.TimeoutSeconds = cfg.Tools.BashTimeoutSecs
	if len(cfg.Tools.BashDenied) > 0 {
		bash.Denied = cfg.Tools.BashDenied
	}
	reg.Register(bash)

	reg.Register(tools.NewAskUserQuestionTool())
	if config.Bool(cfg.Tools.EnableWebFetch, false) {
		reg.Register(tools.NewWebFetch())
	}
	if key := strings.TrimSpace(os.Getenv("BRAVE_SEARCH_API_KEY")); key != "" && config.Bool(cfg.Tools.EnableWebSearch, true) {
		reg.Register(tools.NewWebSearch(key))
	}

	var todo *tools.TodoTool
	if config.Bool(cfg.Tools.EnableTodo, true) {
		todo = tools.NewTodoTool()
		reg.RegisterAll(todo, tools.NewTaskListTool(todo))
	}

	var memStore *memory.Store
	if config.Bool(cfg.Memory.Enabled, true) {
		memStore = memory.NewStore(workspace)
		memStore.TokenBudget = cfg.Memory.TokenBudget
	}

	var lib *skills.Library
	if !opts.NoSkills && config.Bool(cfg.Skills.Enabled, true) {
		found, err := skills.LoadAll(cfg.SkillDirs(workspace))
		if err == nil && len(found) > 0 {
			lib = skills.NewLibrary(found)
			reg.Register(skills.NewTool(lib))
		}
	}

	mgr := mcp.NewManager()
	if !opts.NoMCP && len(cfg.MCPServers) > 0 {
		// MCP failures are non fatal: report and continue with built-in tools.
		if errs := mgr.ConnectAll(ctx, cfg.MCPServers, reg); len(errs) > 0 {
			for _, e := range errs {
				fmt.Fprintf(os.Stderr, "warning: %v\n", e)
			}
		}
	}

	sessionPath := opts.SessionPath
	if sessionPath == "" {
		sessionPath = filepath.Join(workspace, ".prajnaeye", "session.json")
	}
	store := agent.NewStore(sessionPath)

	maxTokens := cfg.Provider.MaxTokens
	a := agent.New(agent.Options{
		Provider:         provider,
		Registry:         reg,
		Memory:           memStore,
		Skills:           lib,
		SystemPrompt:     cfg.Agent.SystemPrompt,
		Name:             cfg.Agent.Name,
		Workspace:        workspace,
		MaxTurns:         cfg.Agent.MaxTurns,
		MaxContextTokens: cfg.Agent.MaxContextTokens,
		CompactThreshold: cfg.Agent.CompactThreshold,
		ParallelTools:    true,
		Temperature:      cfg.Provider.Temperature,
		ThinkingBudget:   cfg.Provider.ThinkingBudget,
		MaxTokens:        maxTokens,
		Observer:         opts.Observer,
		Store:            store,
	})

	if opts.Resume {
		msgs, usage, err := store.Load()
		if err == nil && len(msgs) > 0 {
			a.SetMessages(msgs)
			_ = usage
		}
	}

	return &App{
		Config:    cfg,
		Agent:     a,
		Registry:  reg,
		Skills:    lib,
		Memory:    memStore,
		MCP:       mgr,
		Todo:      todo,
		Store:     store,
		Workspace: workspace,
	}, nil
}

// Close releases MCP servers and other resources.
func (a *App) Close() error {
	if a.MCP != nil {
		return a.MCP.Close()
	}
	return nil
}

// buildProvider creates the configured provider instance.
func buildProvider(cfg *config.Config) (llm.Provider, error) {
	switch cfg.Provider.Kind {
	case config.ProviderAnthropic:
		if cfg.Provider.APIKey == "" {
			return nil, fmt.Errorf("anthropic provider requires an API key (set ANTHROPIC_API_KEY or provider.api_key)")
		}
		if cfg.Provider.Model == "" {
			cfg.Provider.Model = "claude-sonnet-4-5"
		}
		return llm.NewAnthropic(cfg.Provider.APIKey, cfg.Provider.BaseURL, cfg.Provider.Model, cfg.Provider.MaxTokens), nil
	case config.ProviderOpenAI, "":
		if cfg.Provider.APIKey == "" {
			return nil, fmt.Errorf("openai provider requires an API key (set OPENAI_API_KEY, DEEPSEEK_API_KEY or provider.api_key)")
		}
		return llm.NewOpenAIWithReasoning(cfg.Provider.APIKey, cfg.Provider.BaseURL, cfg.Provider.Model, cfg.Provider.MaxTokens, cfg.Provider.ReasoningEffort), nil
	default:
		return nil, fmt.Errorf("unknown provider kind %q (expected openai or anthropic)", cfg.Provider.Kind)
	}
}

// Summary renders a startup banner line.
func (a *App) Summary() string {
	names := a.Registry.Names()
	skillCount := 0
	if a.Skills != nil {
		skillCount = len(a.Skills.List())
	}
	mcpCount := 0
	if a.MCP != nil {
		mcpCount = len(a.MCP.Clients())
	}
	return fmt.Sprintf(
		"%s | model=%s | tools=%d | skills=%d | mcp=%d | workspace=%s",
		a.Config.Agent.Name,
		a.Config.Provider.Model,
		len(names), skillCount, mcpCount, a.Workspace,
	)
}

// ToolsSummary lists the enabled tools for the /tools command.
func (a *App) ToolsSummary() string {
	var b strings.Builder
	for _, def := range a.Registry.Defs() {
		desc := strings.SplitN(def.Description, "\n", 2)[0]
		if len(desc) > 110 {
			desc = desc[:110] + "..."
		}
		fmt.Fprintf(&b, "  %-28s %s\n", def.Name, desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

// MemorySummary lists loaded AGENT.md documents.
func (a *App) MemorySummary() string {
	if a.Memory == nil {
		return "memory is disabled"
	}
	docs, err := a.Memory.Load()
	if err != nil {
		return fmt.Sprintf("memory error: %v", err)
	}
	if len(docs) == 0 {
		return "no AGENT.md files found"
	}
	var b strings.Builder
	for _, d := range docs {
		fmt.Fprintf(&b, "  %s (%s, %d bytes)\n", d.Path, d.Scope, len(d.Content))
	}
	return strings.TrimRight(b.String(), "\n")
}

// SkillSummary lists discovered skills.
func (a *App) SkillSummary() string {
	if a.Skills == nil {
		return "no skills loaded"
	}
	var b strings.Builder
	for _, s := range a.Skills.List() {
		desc := s.Description
		if len(desc) > 100 {
			desc = desc[:100] + "..."
		}
		fmt.Fprintf(&b, "  %-24s %s\n", s.Name, desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Timestamp is a helper for banner rendering.
func Timestamp() string { return time.Now().Format("15:04:05") }
