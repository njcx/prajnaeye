package cli

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/njcx/prajnaeye/internal/agent"
	"github.com/njcx/prajnaeye/internal/app"
	"github.com/njcx/prajnaeye/internal/config"
	"github.com/njcx/prajnaeye/internal/llm"
	"github.com/njcx/prajnaeye/internal/server"
)

func runServe(args []string) int {
	mode := "serve"
	if len(args) > 0 && (args[0] == "check" || args[0] == "status") {
		mode, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	check := fs.Bool("check", false, "validate configuration without connecting MCP")
	path := fs.String("config", "", "explicit service configuration file")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: prajnaeye serve [check|status] --config PATH")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *path == "" || (*check && mode == "status") {
		fs.Usage()
		return 2
	}
	if *check {
		mode = "check"
	}
	fail := func(err error) int { fmt.Fprintf(os.Stderr, "serve %s: %v\n", mode, err); return 1 }
	cfg, err := config.LoadServer(*path, mode != "status")
	if err != nil {
		return fail(err)
	}
	if mode == "status" {
		c := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		defer c.CloseIdleConnections()
		res, err := c.Get("http://" + cfg.Server.Address + "/healthz")
		if err != nil {
			return fail(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fail(fmt.Errorf("health check returned HTTP %d", res.StatusCode))
		}
		fmt.Println("healthy")
		return 0
	}
	key, err := cfg.ServerKey()
	if err != nil {
		return fail(err)
	}
	runner, err := app.NewServerRunner(cfg)
	if err != nil {
		return fail(err)
	}
	if mode == "check" {
		fmt.Println("configuration OK")
		return 0
	}
	defer runner.Close()
	if err := runner.ConnectMCP(context.Background()); err != nil {
		return fail(err)
	}
	timeout := time.Duration(cfg.Server.TimeoutSeconds) * time.Second
	handler := server.New(server.Options{Key: key, Model: cfg.Server.Model, MaxConcurrent: cfg.Server.MaxConcurrent, MaxBodyBytes: cfg.Server.MaxBodyBytes, Timeout: timeout}, func(ctx context.Context, in []server.Message) (string, error) {
		messages := make([]llm.Message, len(in))
		for i, m := range in {
			messages[i] = llm.Message{Role: llm.Role(m.Role), Content: []llm.ContentBlock{llm.TextBlock(m.Content)}}
		}
		var observer agent.Observer
		if sink := server.TextObserver(ctx); sink != nil {
			observer = func(ev agent.Event) {
				if ev.Kind == agent.EventText {
					_ = sink(ev.Text)
				}
			}
		}
		text, _, err := runner.Run(app.WithServerTokenLimit(ctx, server.MaxTokens(ctx)), messages, observer)
		return text, err
	})
	if err := serveHTTP(cfg.Server.Address, timeout, handler); err != nil {
		return fail(err)
	}
	return 0
}
