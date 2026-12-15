package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/njcx/prajnaeye/internal/tools"
)

// fakeServerScript implements a minimal MCP stdio server in bash+python.
const fakeServerScript = `#!/usr/bin/env python3
import sys, json

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"fake","version":"1.0"},"capabilities":{}}})
    elif method == "notifications/initialized":
        continue
    elif method == "tools/list":
        send({"jsonrpc":"2.0","id":mid,"result":{"tools":[{"name":"shout","description":"uppercase text","inputSchema":{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}}]}})
    elif method == "tools/call":
        text = msg.get("params",{}).get("arguments",{}).get("text","")
        send({"jsonrpc":"2.0","id":mid,"result":{"content":[{"type":"text","text":text.upper()}],"isError":False}})
    else:
        send({"jsonrpc":"2.0","id":mid,"error":{"code":-32601,"message":"unknown method"}})
`

func writeServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "server.py")
	if err := os.WriteFile(path, []byte(fakeServerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMCPConnectListAndCall(t *testing.T) {
	script := writeServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := Start(ctx, ServerConfig{Name: "fake", Command: "python3", Args: []string{script}})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer client.Close()

	infos, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(infos) != 1 || infos[0].Name != "shout" {
		t.Fatalf("tools = %+v", infos)
	}

	out, isErr, err := client.CallTool(ctx, "shout", json.RawMessage(`{"text":"hi"}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if isErr || out != "HI" {
		t.Fatalf("call output = %q err=%v", out, isErr)
	}

	if name, version := client.ServerInfo(); name != "fake" || version != "1.0" {
		t.Fatalf("server info = %s %s", name, version)
	}
}

func TestMCPManagerRegistersTools(t *testing.T) {
	script := writeServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	reg := tools.NewRegistry()
	mgr := NewManager()
	defer mgr.Close()

	errs := mgr.ConnectAll(ctx, []ServerConfig{
		{Name: "fake", Command: "python3", Args: []string{script}},
		{Name: "broken", Command: "/nonexistent/binary"},
	}, reg)
	if len(errs) != 1 {
		t.Fatalf("expected one failure, got %d: %v", len(errs), errs)
	}

	names := reg.Names()
	if len(names) != 1 || names[0] != "mcp__fake__shout" {
		t.Fatalf("registered tools = %v", names)
	}
	res, err := reg.Call(ctx, "mcp__fake__shout", json.RawMessage(`{"text":"ok"}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if res.Output != "OK" {
		t.Fatalf("output = %q", res.Output)
	}
	if len(mgr.Clients()) != 1 {
		t.Fatalf("clients = %d", len(mgr.Clients()))
	}
}

func TestStdioCancellationAndConcurrentClose(t *testing.T) {
	c, err := Start(context.Background(), ServerConfig{Name: "fixture", Command: "python3", Args: []string{writeServer(t)}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ListTools(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListTools: %v", err)
	}
	if _, err := c.ListTools(context.Background()); err != nil {
		t.Fatalf("list after cancellation: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("list after close: %v", err)
	}
}
