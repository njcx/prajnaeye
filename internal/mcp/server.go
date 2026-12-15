package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sync/atomic"
	"time"

	"regexp"

	"github.com/njcx/prajnaeye/internal/tools"
)

const serverMaxBody = 1 << 20

// ServerMCP describes an administrator-configured service transport.
type ServerMCP struct {
	ID, URL, Command string
	Args             []string
}

var toolComponent = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type ServerConnections struct {
	client    *http.Client
	cancel    context.CancelFunc
	ctx       context.Context
	tools     []serverTool
	local     []*Client
	endpoints []*serverHTTPEndpoint
}

type serverHTTPEndpoint struct {
	owner                  *ServerConnections
	url, protocol, session string
	id                     atomic.Uint64
}

func (e *serverHTTPEndpoint) discover(ctx context.Context) ([]ToolInfo, error) {
	var out []ToolInfo
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 8; page++ {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result listToolsResult
		if err := e.post(ctx, "tools/list", params, &result); err != nil {
			return nil, err
		}
		out = append(out, result.Tools...)
		cursor = result.NextCursor
		if cursor == "" {
			return out, nil
		}
		if len(cursor) > 1024 || seen[cursor] {
			return nil, errors.New("invalid MCP listing cursor")
		}
		seen[cursor] = true
	}
	return nil, errors.New("MCP listing exceeds page limit")
}

// ConnectServer initializes administrator-configured services and discovers their tools.
func ConnectServer(ctx context.Context, endpoints []ServerMCP) (*ServerConnections, error) {
	transport := &http.Transport{MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 30 * time.Second}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r := &ServerConnections{ctx: lifetime, cancel: cancel, client: &http.Client{
		Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	startup, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	names := map[string]bool{}
	for _, cfg := range endpoints {
		if err := r.discoverService(startup, cfg, names); err != nil {
			_ = r.Close()
			return nil, fmt.Errorf("MCP endpoint %s: %w", cfg.ID, err)
		}
	}
	return r, nil
}

func (r *ServerConnections) discoverService(ctx context.Context, cfg ServerMCP, names map[string]bool) error {
	var list []ToolInfo
	var remote *serverHTTPEndpoint
	var local *Client
	var err error
	if cfg.URL == "" {
		local, err = Start(ctx, ServerConfig{Name: cfg.ID, Command: cfg.Command, Args: cfg.Args})
		if err != nil {
			return err
		}
		r.local = append(r.local, local)
		list, err = local.ListTools(ctx)
	} else {
		remote = &serverHTTPEndpoint{owner: r, url: cfg.URL}
		r.endpoints = append(r.endpoints, remote)
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := remote.post(ctx, "initialize", map[string]any{
			"protocolVersion": "2025-03-26", "capabilities": map[string]any{},
			"clientInfo": map[string]string{"name": "prajnaeye-server", "version": "1"},
		}, &init); err != nil {
			return err
		}
		switch init.ProtocolVersion {
		case "2025-03-26", "2025-06-18", "2025-11-25":
			remote.protocol = init.ProtocolVersion
		default:
			return errors.New("unsupported MCP protocol")
		}
		if err := remote.post(ctx, "notifications/initialized", nil, nil); err != nil {
			return err
		}
		list, err = remote.discover(ctx)
	}
	if err != nil {
		return err
	}
	for _, info := range list {
		name := "mcp__" + cfg.ID + "__" + info.Name
		if !toolComponent.MatchString(info.Name) || len(name) > 64 || names[name] {
			return fmt.Errorf("invalid or duplicate MCP tool %q", name)
		}
		var schema map[string]any
		if json.Unmarshal(info.InputSchema, &schema) != nil || schema == nil {
			return fmt.Errorf("invalid schema for MCP tool %q", name)
		}
		names[name] = true
		r.tools = append(r.tools, serverTool{name: name, remote: info.Name, description: info.Description, schema: info.InputSchema, endpoint: remote, local: local})
	}
	return nil
}

// Close cancels active requests and closes idle HTTP connections.
func (r *ServerConnections) Close() error {
	r.cancel()
	for _, c := range r.local {
		_ = c.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, e := range r.endpoints {
		if e.session == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, e.url, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Mcp-Session-Id", e.session)
		if e.protocol != "" {
			req.Header.Set("Mcp-Protocol-Version", e.protocol)
		}
		if resp, err := r.client.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	r.client.CloseIdleConnections()
	return nil
}

// Register adds the configured tools without replacing existing registrations.
func (r *ServerConnections) Register(registry *tools.Registry) error {
	if registry == nil || r.ctx.Err() != nil {
		return errors.New("MCP registry unavailable")
	}
	for _, t := range r.tools {
		if _, exists := registry.Get(t.name); exists {
			return fmt.Errorf("duplicate tool %q", t.name)
		}
	}
	budget := &serverBudget{}
	for _, t := range r.tools {
		t.budget = budget
		registry.Register(t)
	}
	return nil
}

type serverBudget struct {
	calls   atomic.Uint64
	started atomic.Pointer[time.Time]
}

type serverTool struct {
	endpoint                  *serverHTTPEndpoint
	budget                    *serverBudget
	name, remote, description string
	schema                    json.RawMessage
	local                     *Client
}

func (t serverTool) Name() string        { return t.name }
func (t serverTool) Description() string { return t.description }
func (t serverTool) Schema() map[string]any {
	var schema map[string]any
	_ = json.Unmarshal(t.schema, &schema)
	return schema
}

func (t serverTool) Run(ctx context.Context, raw json.RawMessage) (tools.Result, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var args map[string]json.RawMessage
	if len(raw) > serverMaxBody || json.Unmarshal(raw, &args) != nil || args == nil {
		return tools.Result{}, errors.New("invalid MCP tool arguments")
	}
	if t.budget.calls.Add(1) > 8 {
		return tools.Result{}, errors.New("MCP call budget exhausted")
	}
	now := time.Now()
	t.budget.started.CompareAndSwap(nil, &now)
	ctx, cancel := context.WithDeadline(ctx, t.budget.started.Load().Add(20*time.Second))
	defer cancel()
	if t.local != nil {
		output, failed, err := t.local.CallTool(ctx, t.remote, raw)
		if len(output) > serverMaxBody {
			return tools.Result{}, errors.New("MCP tool result exceeds size limit")
		}
		return tools.Result{Output: output, IsError: failed}, err
	}
	var result json.RawMessage
	if err := t.endpoint.post(ctx, "tools/call", map[string]any{"name": t.remote, "arguments": args}, &result); err != nil {
		return tools.Result{}, err
	}
	var response callToolResult
	if err := json.Unmarshal(result, &response); err != nil || response.Content == nil {
		return tools.Result{}, errors.New("invalid MCP tool result")
	}
	return tools.Result{Output: string(result), IsError: response.IsError}, nil
}

func (e *serverHTTPEndpoint) post(ctx context.Context, method string, params any, dst any) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if e.owner.ctx.Err() != nil {
		return errors.New("MCP connection closed")
	}
	stop := context.AfterFunc(e.owner.ctx, cancel)
	defer stop()
	body := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		body["params"] = params
	}
	var id uint64
	if dst != nil {
		id = e.id.Add(1)
		body["id"] = id
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid MCP endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if e.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", e.protocol)
	}
	if e.session != "" {
		req.Header.Set("Mcp-Session-Id", e.session)
	}
	resp, err := e.owner.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("MCP HTTP request failed")
	}
	defer resp.Body.Close()
	if dst == nil && resp.StatusCode == http.StatusAccepted {
		return nil
	}
	if resp.StatusCode != http.StatusOK || dst == nil {
		return fmt.Errorf("unexpected MCP HTTP status %d", resp.StatusCode)
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return errors.New("MCP endpoint must return application/json")
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, serverMaxBody+1))
	if err != nil {
		return errors.New("MCP response read failed")
	}
	if len(data) > serverMaxBody {
		return errors.New("MCP response exceeds size limit")
	}
	var reply struct {
		Version string          `json:"jsonrpc"`
		ID      uint64          `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &reply); err != nil || reply.Version != "2.0" || reply.ID != id || len(reply.Error) != 0 || len(reply.Result) == 0 || bytes.Equal(reply.Result, []byte("null")) {
		return errors.New("invalid or failed MCP JSON-RPC response")
	}
	if method == "initialize" {
		e.session = resp.Header.Get("Mcp-Session-Id")
		for _, c := range e.session {
			if c < 0x21 || c > 0x7e {
				return errors.New("invalid MCP session ID")
			}
		}
	}
	if err := json.Unmarshal(reply.Result, dst); err != nil {
		return errors.New("invalid MCP JSON-RPC result")
	}
	return nil
}
