package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/njcx/prajnaeye/internal/tools"
)

// Manager owns the set of connected MCP servers.
type Manager struct {
	mu      sync.Mutex
	clients []*Client
}

// NewManager creates an empty manager.
func NewManager() *Manager { return &Manager{} }

// ConnectAll connects to every enabled server and registers its tools.
// Failures are collected and returned as a slice of errors so one broken
// server does not prevent the agent from starting.
func (m *Manager) ConnectAll(ctx context.Context, cfgs []ServerConfig, reg *tools.Registry) []error {
	var errs []error
	for _, cfg := range cfgs {
		if cfg.Disabled {
			continue
		}
		client, err := Start(ctx, cfg)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		infos, err := client.ListTools(ctx)
		if err != nil {
			errs = append(errs, err)
			_ = client.Close()
			continue
		}
		for _, info := range infos {
			reg.Register(&bridgedTool{client: client, info: info, exposed: client.ToolPrefix() + info.Name})
		}
		m.mu.Lock()
		m.clients = append(m.clients, client)
		m.mu.Unlock()
	}
	return errs
}

// Clients returns the connected clients.
func (m *Manager) Clients() []*Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Client, len(m.clients))
	copy(out, m.clients)
	return out
}

// Close shuts down every connected server.
func (m *Manager) Close() error {
	m.mu.Lock()
	clients := m.clients
	m.clients = nil
	m.mu.Unlock()
	var first error
	for _, c := range clients {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// bridgedTool adapts an MCP tool to the agent tool interface.
type bridgedTool struct {
	client  *Client
	info    ToolInfo
	exposed string
}

func (t *bridgedTool) Name() string { return t.exposed }

func (t *bridgedTool) Description() string {
	desc := t.info.Description
	if desc == "" {
		desc = t.info.Name
	}
	return fmt.Sprintf("%s (MCP server: %s)", desc, t.client.Name())
}

func (t *bridgedTool) Schema() map[string]any {
	if len(t.info.InputSchema) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	var schema map[string]any
	if err := json.Unmarshal(t.info.InputSchema, &schema); err != nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return schema
}

func (t *bridgedTool) Run(ctx context.Context, args json.RawMessage) (tools.Result, error) {
	out, isErr, err := t.client.CallTool(ctx, t.info.Name, args)
	if err != nil {
		return tools.Result{
			Output:  fmt.Sprintf("mcp %s: %v", t.client.Name(), err),
			IsError: true,
		}, nil
	}
	return tools.Result{
		Output:  out,
		IsError: isErr,
		Display: fmt.Sprintf("%s/%s", t.client.Name(), t.info.Name),
	}, nil
}
