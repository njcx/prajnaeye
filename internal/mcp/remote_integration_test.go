package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/njcx/prajnaeye/internal/tools"
)

func TestManagerRemoteTransports(t *testing.T) {
	for _, transport := range []string{"streamable-http", "sse"} {
		t.Run(transport, func(t *testing.T) {
			legacy := transport == "sse"
			version := "2025-03-26"
			if legacy {
				version = "2024-11-05"
			}
			const session = "fixture-session"
			t.Setenv("PRAJNAEYE_TEST_MCP_TOKEN", "fixture-token")
			responses := make(chan string, 4)
			stop := make(chan struct{})
			var mu sync.Mutex
			var methods []string
			record := func(method string) {
				mu.Lock()
				defer mu.Unlock()
				methods = append(methods, method)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Errorf("%s %s: missing fixture authorization", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if !legacy && r.Method == http.MethodGet && r.URL.Path == "/mcp" {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				if legacy && r.Method == http.MethodGet && r.URL.Path == "/mcp" {
					record("GET")
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: endpoint\ndata: /messages?session=fixture-session\n\n")
					flusher := w.(http.Flusher)
					flusher.Flush()
					for {
						select {
						case response := <-responses:
							fmt.Fprintf(w, "event: message\ndata: %s\n\n", response)
							flusher.Flush()
						case <-r.Context().Done():
							return
						case <-stop:
							return
						}
					}
				}
				if !legacy && r.URL.Path == "/mcp" && r.Method == http.MethodDelete {
					record("DELETE")
					if r.Header.Get("Mcp-Session-Id") != session || r.Header.Get("Mcp-Protocol-Version") != version {
						t.Error("DELETE did not carry the negotiated session and protocol")
					}
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Method != http.MethodPost || (legacy && r.URL.RequestURI() != "/messages?session="+session) || (!legacy && r.URL.Path != "/mcp") {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
					http.NotFound(w, r)
					return
				}
				var req struct {
					Version string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Method  string          `json:"method"`
					Params  struct {
						ProtocolVersion string            `json:"protocolVersion"`
						Name            string            `json:"name"`
						Arguments       map[string]string `json:"arguments"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Version != "2.0" {
					t.Errorf("invalid JSON-RPC request: version=%q, error=%v", req.Version, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				record(req.Method)
				if !legacy {
					accept := r.Header.Get("Accept")
					if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
						t.Errorf("%s: Accept = %q", req.Method, accept)
					}
					if req.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") != session || r.Header.Get("Mcp-Protocol-Version") != version) {
						t.Errorf("%s did not carry the negotiated session and protocol", req.Method)
					}
				}
				var result string
				switch req.Method {
				case "initialize":
					if !legacy && req.Params.ProtocolVersion != version {
						t.Errorf("initialize proposed %q, want %q", req.Params.ProtocolVersion, version)
					}
					if !legacy {
						w.Header().Set("Mcp-Session-Id", session)
					}
					result = fmt.Sprintf(`{"protocolVersion":%q,"serverInfo":{"name":"fixture","version":"1.0"},"capabilities":{"tools":{}}}`, version)
				case "notifications/initialized":
					if len(req.ID) != 0 {
						t.Errorf("notification included ID %s", req.ID)
					}
					w.WriteHeader(http.StatusAccepted)
					return
				case "tools/list":
					result = `{"tools":[{"name":"shout","description":"uppercase text","inputSchema":{"type":"object"}}]}`
				case "tools/call":
					if req.Params.Name != "shout" || req.Params.Arguments["text"] != "hello" {
						t.Errorf("unexpected tools/call params: %+v", req.Params)
					}
					result = `{"content":[{"type":"text","text":"HELLO"}]}`
				default:
					t.Errorf("unexpected JSON-RPC method %q", req.Method)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
				switch {
				case legacy:
					select {
					case responses <- response:
					case <-r.Context().Done():
					}
					w.WriteHeader(http.StatusAccepted)
				case req.Method == "tools/call":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", response)
					w.(http.Flusher).Flush()
					// A client must return on the matching response, not wait for EOF.
					select {
					case <-r.Context().Done():
					case <-stop:
					}
				default:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, response)
				}
			}))
			defer srv.Close()
			defer close(stop)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mgr := NewManager()
			defer mgr.Close()
			reg := tools.NewRegistry()
			cfg := ServerConfig{Name: "remote", Transport: transport, URL: srv.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer ${PRAJNAEYE_TEST_MCP_TOKEN}"}}
			if errs := mgr.ConnectAll(ctx, []ServerConfig{cfg}, reg); len(errs) != 0 {
				t.Fatalf("ConnectAll: %v", errs)
			}
			const name = "mcp__remote__shout"
			if names := reg.Names(); !reflect.DeepEqual(names, []string{name}) {
				t.Fatalf("registered tools = %v, want [%s]", names, name)
			}
			if clients := mgr.Clients(); len(clients) != 1 {
				t.Fatalf("connected clients = %d, want 1", len(clients))
			}
			result, err := reg.Call(ctx, name, json.RawMessage(`{"text":"hello"}`))
			if err != nil || result.IsError || result.Output != "HELLO" {
				t.Fatalf("tool result = %+v, err = %v", result, err)
			}
			if err := mgr.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			want := []string{"initialize", "notifications/initialized", "tools/list", "tools/call"}
			if legacy {
				want = append([]string{"GET"}, want...)
			} else {
				want = append(want, "DELETE")
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(methods, want) {
				t.Errorf("wire sequence = %v, want %v", methods, want)
			}
		})
	}
}
