package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestServeCheckDoesNotConnectMCP(t *testing.T) {
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer endpoint.Close()
	t.Setenv("PRAJNAEYE_SERVER_KEY", "test-server-key")
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := fmt.Sprintf(`{"provider":{"kind":"openai","api_key":"test-provider-key"},"server":{"mcp":[{"id":"catalog","url":%q},{"id":"local","command":%q}]}}`, endpoint.URL, filepath.Join(t.TempDir(), "nonexistent"))
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{"check", "--check"} {
		if code := runServe([]string{check, "--config", path}); code != 0 {
			t.Fatalf("serve %s returned %d", check, code)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("serve check made %d MCP requests", got)
	}
}
