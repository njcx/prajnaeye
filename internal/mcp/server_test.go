package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/njcx/prajnaeye/internal/tools"
)

func TestServerHTTP(t *testing.T) {
	for _, mode := range []string{"success", "redirect", "oversize", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				var msg struct {
					Method string `json:"method"`
					ID     uint64 `json:"id"`
					Params struct {
						Name      string            `json:"name"`
						Arguments map[string]string `json:"arguments"`
					} `json:"params"`
				}
				if r.Method != http.MethodPost || r.URL.Path != "/mcp" || json.NewDecoder(r.Body).Decode(&msg) != nil {
					t.Error("unexpected HTTP request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if msg.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") != "demo-session" || r.Header.Get("MCP-Protocol-Version") != "2025-03-26") {
					t.Error("missing negotiated headers")
				}
				switch msg.Method {
				case "initialize":
					w.Header().Set("Mcp-Session-Id", "demo-session")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-03-26"}}`, msg.ID)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/list":
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"lookup_hours","inputSchema":{"type":"object"}},{"name":"list_branches","inputSchema":{"type":"object"}}]}}`, msg.ID)
				case "tools/call":
					if msg.Params.Name != "lookup_hours" || len(msg.Params.Arguments) != 1 || msg.Params.Arguments["branch"] != "central" {
						t.Error("unexpected forwarded arguments")
					}
					switch mode {
					case "redirect":
						http.Redirect(w, r, "/never", http.StatusTemporaryRedirect)
					case "oversize":
						fmt.Fprint(w, strings.Repeat("x", serverMaxBody+1))
					case "deadline":
						w.WriteHeader(http.StatusOK)
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
						case <-time.After(2 * time.Second):
							t.Error("request was not canceled")
						}
					default:
						fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"Open today"}]}}`, msg.ID)
					}
				default:
					t.Errorf("unexpected upstream method %q", msg.Method)
				}
			}))
			defer server.Close()
			cfg := []ServerMCP{{ID: "library", URL: server.URL + "/mcp"}}
			connection, err := ConnectServer(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			registry := tools.NewRegistry()
			if err := connection.Register(registry); err != nil {
				t.Fatal(err)
			}
			const name = "mcp__library__lookup_hours"
			if names := registry.Names(); len(names) != 2 || names[1] != "mcp__library__list_branches" || names[0] != name {
				t.Fatalf("unexpected discovered tools: %v", names)
			}
			tool, _ := registry.Get(name)
			for _, invalid := range []string{`null`, `[]`, `{} {}`} {
				if _, err := tool.Run(context.Background(), json.RawMessage(invalid)); err == nil {
					t.Fatalf("accepted invalid arguments: %s", invalid)
				}
			}
			ctx := context.Background()
			if mode == "deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
			}
			result, err := tool.Run(ctx, json.RawMessage(`{"branch":"central"}`))
			if mode == "success" {
				if err != nil || result.IsError || !strings.Contains(result.Output, "Open today") {
					t.Fatalf("unexpected result: %#v, %v", result, err)
				}
			} else if err == nil || result.Output != "" {
				t.Fatalf("expected %s to fail without output; got %#v, %v", mode, result, err)
			}
		})
	}
}

func TestServerStdio(t *testing.T) {
	ctx := context.Background()
	conn, err := ConnectServer(ctx, []ServerMCP{{ID: "text", Command: "python3", Args: []string{writeServer(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reg := tools.NewRegistry()
	if err := conn.Register(reg); err != nil {
		t.Fatal(err)
	}
	tool, ok := reg.Get("mcp__text__shout")
	if !ok || tool.Schema()["properties"] == nil {
		t.Fatal("missing discovered tool or schema")
	}
	got, err := tool.Run(ctx, json.RawMessage(`{"text":"hello"}`))
	if err != nil || got.IsError || got.Output != "HELLO" {
		t.Fatalf("result = %+v, %v", got, err)
	}
}

func TestServerStartupFailureClosesHTTPSession(t *testing.T) {
	var closed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			closed.Store(r.Header.Get("Mcp-Session-Id") == "fixture")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var msg struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "fixture")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-03-26"}}`, msg.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[]}}`, msg.ID)
		}
	}))
	defer server.Close()
	conn, err := ConnectServer(context.Background(), []ServerMCP{{ID: "text", URL: server.URL}, {ID: "missing", Command: filepath.Join(t.TempDir(), "missing")}})
	if err == nil {
		conn.Close()
		t.Fatal("expected startup failure")
	}
	if !closed.Load() {
		t.Fatal("previous HTTP session was not closed")
	}
}
