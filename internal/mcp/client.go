package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// ServerConfig describes an MCP server connection.
type ServerConfig struct {
	// Name is the logical server identifier.
	Name string `json:"name"`
	// Transport selects stdio (default), streamable-http, or sse.
	Transport string            `json:"transport,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	// Command is the executable to start.
	Command string `json:"command"`
	// Args are passed to the command.
	Args []string `json:"args"`
	// Env holds additional environment variables in KEY=VALUE form.
	Env []string `json:"env"`
	// Dir sets the working directory, optional.
	Dir string `json:"dir"`
	// Disabled skips the server without removing its configuration.
	Disabled bool `json:"disabled"`
	// ToolPrefix overrides the default "mcp__<name>__" prefix.
	ToolPrefix string `json:"tool_prefix"`
	// StartupTimeoutSeconds bounds the initialize handshake.
	StartupTimeoutSeconds int `json:"startup_timeout_seconds"`
}

// ToolInfo mirrors the MCP tool descriptor.
type ToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type listToolsResult struct {
	Tools      []ToolInfo `json:"tools"`
	NextCursor string     `json:"nextCursor"`
}

type callToolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Data string `json:"data"`
		Mime string `json:"mimeType"`
	} `json:"content"`
	IsError           bool `json:"isError"`
	StructuredContent any  `json:"structuredContent"`
}

type rpcTransport interface {
	call(context.Context, string, any, any) error
	notify(context.Context, string, any) error
	setProtocol(string)
	startListening()
	Close() error
}

// Client is a running MCP server session.
type Client struct {
	remote  rpcTransport
	cfg     ServerConfig
	cmd     *exec.Cmd
	codec   *codec
	server  string
	version string

	closeOnce sync.Once
	closeErr  error

	mu    sync.Mutex
	tools []ToolInfo
}

// DefaultToolPrefix computes the namespacing prefix for a server name.
func DefaultToolPrefix(name string) string {
	clean := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(name))
	return "mcp__" + clean + "__"
}

// Start connects to the server and performs the MCP handshake.
func Start(ctx context.Context, cfg ServerConfig) (*Client, error) {
	switch cfg.Transport {
	case "", "stdio":
		if cfg.Command == "" {
			return nil, errors.New("mcp: command is required")
		}
		if cfg.Name == "" {
			cfg.Name = cfg.Command
		}
	case "streamable-http", "sse":
		if cfg.Name == "" {
			return nil, errors.New("mcp: remote server name is required")
		}
	default:
		return nil, errors.New("mcp: unsupported transport")
	}
	if cfg.ToolPrefix == "" {
		cfg.ToolPrefix = DefaultToolPrefix(cfg.Name)
	}
	c := &Client{cfg: cfg}
	timeout := cfg.StartupTimeoutSeconds
	if timeout <= 0 {
		timeout = 30
	}
	initCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	if err := initCtx.Err(); err != nil {
		return nil, err
	}
	var err error
	if cfg.Transport == "" || cfg.Transport == "stdio" {
		err = c.startStdio()
	} else {
		c.remote, err = newRemote(initCtx, cfg)
		if err != nil {
			err = fmt.Errorf("mcp %s: connect: %w", cfg.Name, err)
		}
	}
	if err != nil {
		return nil, err
	}
	// Killing the child also unblocks a handshake write if it never reads stdin.
	stop := func() bool { return true }
	if c.cmd != nil {
		stop = context.AfterFunc(initCtx, func() { _ = c.Close() })
	}
	err = c.initialize(initCtx)
	stop()
	if initCtx.Err() != nil {
		err = initCtx.Err()
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) startStdio() error {
	cfg := c.cfg

	cmd := exec.Command(cfg.Command, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		cmd.Env = append(os.Environ(), cfg.Env...)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("mcp %s: stdin pipe: %w", cfg.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("mcp %s: stdout pipe: %w", cfg.Name, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("mcp %s: stderr pipe: %w", cfg.Name, err)
	}

	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("mcp %s: start: %w", cfg.Name, err)
	}
	go drainStderr(cfg.Name, stderr)

	c.cmd = cmd
	c.codec = newCodec(stdout, stdin)
	go c.codec.readLoop()

	return nil
}

func (c *Client) initialize(ctx context.Context) error {
	protocol := "2024-11-05"
	if c.cfg.Transport == "streamable-http" {
		protocol = "2025-03-26"
	}
	params := map[string]any{
		"protocolVersion": protocol,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "prajnaeye",
			"version": "0.1.0",
		},
	}
	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		return fmt.Errorf("mcp %s: initialize: %w", c.cfg.Name, err)
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &res); err == nil {
		c.server = res.ServerInfo.Name
		c.version = res.ServerInfo.Version
		if c.remote != nil {
			c.remote.setProtocol(res.ProtocolVersion)
		}
	}
	if err := c.notifyInitialized(ctx); err != nil {
		return fmt.Errorf("mcp %s: initialized notification: %w", c.cfg.Name, err)
	}
	if c.remote != nil {
		c.remote.startListening()
	}
	return nil
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.remote == nil {
		return c.codec.call(ctx, method, params)
	}
	var raw json.RawMessage
	err := c.remote.call(ctx, method, params, &raw)
	return raw, err
}

func (c *Client) notifyInitialized(ctx context.Context) error {
	const method = "notifications/initialized"
	params := map[string]any{}
	if c.remote != nil {
		return c.remote.notify(ctx, method, params)
	}
	return c.codec.notifyServer(method, params)
}

// ListTools fetches every tool exposed by the server, following pagination.
func (c *Client) ListTools(ctx context.Context) ([]ToolInfo, error) {
	var all []ToolInfo
	cursor := ""
	cursors := make(map[string]bool)
	names := make(map[string]bool)
	for page := 0; ; page++ {
		if page == 256 {
			return all, fmt.Errorf("mcp %s: tools/list page limit exceeded", c.cfg.Name)
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return all, fmt.Errorf("mcp %s: tools/list: %w", c.cfg.Name, err)
		}
		var res listToolsResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return all, fmt.Errorf("mcp %s: decode tools/list: %w", c.cfg.Name, err)
		}
		for _, tool := range res.Tools {
			if names[tool.Name] {
				return all, fmt.Errorf("mcp %s: duplicate tool name %q", c.cfg.Name, tool.Name)
			}
			names[tool.Name] = true
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		if cursors[res.NextCursor] {
			return all, fmt.Errorf("mcp %s: repeated tools/list cursor", c.cfg.Name)
		}
		cursors[res.NextCursor] = true
		cursor = res.NextCursor
	}
	c.mu.Lock()
	c.tools = all
	c.mu.Unlock()
	return all, nil
}

// Tools returns the cached tool list.
func (c *Client) Tools() []ToolInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ToolInfo, len(c.tools))
	copy(out, c.tools)
	return out
}

// CallTool invokes a tool and flattens its content into text.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	var input any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &input); err != nil {
			return "", true, fmt.Errorf("mcp %s: invalid tool arguments: %w", c.cfg.Name, err)
		}
	}
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": input})
	if err != nil {
		return "", true, err
	}
	var res callToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", true, fmt.Errorf("mcp %s: decode tools/call: %w", c.cfg.Name, err)
	}
	var b strings.Builder
	for _, item := range res.Content {
		switch item.Type {
		case "text":
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(item.Text)
		case "image":
			fmt.Fprintf(&b, "\n[image %s, %d base64 bytes]", item.Mime, len(item.Data))
		case "resource":
			fmt.Fprintf(&b, "\n[resource] %s", item.Data)
		default:
			if item.Text != "" {
				b.WriteString(item.Text)
			}
		}
	}
	if b.Len() == 0 && res.StructuredContent != nil {
		if encoded, err := json.MarshalIndent(res.StructuredContent, "", "  "); err == nil {
			b.Write(encoded)
		}
	}
	out := b.String()
	if out == "" {
		out = "(empty result)"
	}
	return out, res.IsError, nil
}

// ToolPrefix returns the namespacing prefix for this server's tools.
func (c *Client) ToolPrefix() string { return c.cfg.ToolPrefix }

// Name returns the configured server name.
func (c *Client) Name() string { return c.cfg.Name }

// ServerInfo returns the name and version advertised by the server.
func (c *Client) ServerInfo() (string, string) { return c.server, c.version }

// Close terminates the server session.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		if c.remote != nil {
			c.closeErr = c.remote.Close()
		} else if c.cmd != nil && c.cmd.Process != nil {
			c.codec.shutdown(ErrClosed)
			killProcessGroup(c.cmd)
			_ = c.cmd.Wait()
		}
	})
	return c.closeErr
}
