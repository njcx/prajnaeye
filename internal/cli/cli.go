package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/njcx/prajnaeye/internal/app"
)

// Run is the process entry point.
func Run(args []string) int {
	if len(args) > 0 && args[0] == "serve" {
		return runServe(args[1:])
	}
	fs := flag.NewFlagSet("prajnaeye", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var (
		prompt      = fs.String("p", "", "run a single prompt non-interactively and exit")
		model       = fs.String("model", "", "override the configured model")
		provider    = fs.String("provider", "", "openai or anthropic")
		baseURL     = fs.String("base-url", "", "override the provider base URL")
		configPath  = fs.String("config", "", "path to a config file")
		workspace   = fs.String("C", "", "workspace directory")
		sessionPath = fs.String("session", "", "session transcript path")
		resume      = fs.Bool("resume", false, "resume the previous session")
		noMCP       = fs.Bool("no-mcp", false, "skip MCP servers")
		noSkills    = fs.Bool("no-skills", false, "skip skill discovery")
		thinking    = fs.Bool("thinking", false, "stream reasoning output")
		showTools   = fs.Bool("show-tools", true, "show tool calls")
		verbose     = fs.Bool("v", false, "verbose tool output")
		yes         = fs.Bool("yes", false, "answer confirmation prompts automatically")
	)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "prajnaeye: a tool using coding agent for the terminal\n\n")
		fmt.Fprintf(os.Stderr, "usage: prajnaeye [flags] [prompt]\n\nflags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	cfg, err := configLoad(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "prajnaeye: %v\n", err)
		return 1
	}
	if *model != "" {
		cfg.Provider.Model = *model
	}
	if *provider != "" {
		cfg.Provider.Kind = configProviderKind(*provider)
	}
	if *baseURL != "" {
		cfg.Provider.BaseURL = *baseURL
	}

	renderer := NewRenderer(os.Stdout, *thinking, *showTools)
	renderer.Verbose = *verbose

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Fprintln(os.Stderr, "\ninterrupted")
		cancel()
	}()

	application, err := app.New(ctx, app.Options{
		ConfigPath:  *configPath,
		Workspace:   *workspace,
		Observer:    renderer.Event,
		SessionPath: *sessionPath,
		Resume:      *resume,
		NoMCP:       *noMCP,
		NoSkills:    *noSkills,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "prajnaeye: %v\n", err)
		return 1
	}
	defer application.Close()

	single := *prompt
	if single == "" && fs.NArg() > 0 {
		single = strings.Join(fs.Args(), " ")
	}
	if single != "" {
		if _, err := application.Agent.Ask(ctx, single); err != nil {
			fmt.Fprintf(os.Stderr, "prajnaeye: %v\n", err)
			return 1
		}
		return 0
	}

	return repl(ctx, application, renderer, *yes)
}
