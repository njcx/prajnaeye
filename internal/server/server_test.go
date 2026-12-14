package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const input = `{"model":"fixture","messages":[{"role":"user","content":"hello"}]}`

func requestFor(path, body string) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	if path == messagesPath {
		r.Header.Set("x-api-key", "fixture-key")
	} else {
		r.Header.Set("Authorization", "Bearer fixture-key")
	}
	return r
}

func TestProtocols(t *testing.T) {
	for _, tc := range []struct{ path, body, start, end, jsonResult string }{
		{chatPath, `{"model":"fixture","messages":[{"role":"system","content":"instructions"},{"role":"user","content":[{"type":"text","text":"hel"},{"type":"text","text":"lo"}]},{"role":"assistant","content":"prior"}]}`, "data: {", "data: [DONE]\n\n", `"finish_reason":"stop"`},
		{messagesPath, `{"model":"fixture","max_tokens":256,"system":[{"type":"text","text":"instructions"}],"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"prior"}]}`, "event: message_start", "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", `"stop_reason":"end_turn"`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			h := New(Options{Key: "fixture-key", Model: "fixture"}, func(ctx context.Context, msgs []Message) (string, error) {
				want := []Message{{"system", "instructions"}, {"user", "hello"}, {"assistant", "prior"}}
				if !reflect.DeepEqual(msgs, want) {
					t.Errorf("messages = %#v", msgs)
				}
				if tc.path == messagesPath && MaxTokens(ctx) != 256 {
					t.Error("max_tokens not passed")
				}
				return "line 1\nline 2", nil
			})
			for _, stream := range []bool{false, true} {
				body := tc.body
				if stream {
					body = `{"stream":true,` + body[1:]
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, requestFor(tc.path, body))
				s := w.Body.String()
				if w.Code != 200 || !strings.Contains(s, `line 1\nline 2`) {
					t.Fatalf("status %d: %s", w.Code, s)
				}
				if stream {
					if w.Header().Get("Content-Type") != "text/event-stream" || !w.Flushed || !strings.HasPrefix(s, tc.start) || !strings.HasSuffix(s, tc.end) {
						t.Errorf("unexpected stream: %s", s)
					}
				} else if !strings.Contains(s, tc.jsonResult) {
					t.Errorf("unexpected JSON: %s", s)
				}
			}
		})
	}
}

func TestRejection(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, wrongHeader, kind string
		status                              int
		limit                               int64
	}{
		{"chat auth", chatPath, input, "x-api-key", "invalid_api_key", 401, 0},
		{"messages auth", messagesPath, input, "Authorization", "authentication_error", 401, 0},
		{"tools", chatPath, `{"model":"fixture","tools":[],"messages":[{"role":"user","content":"hello"}]}`, "", "tools", 400, 0},
		{"image", messagesPath, `{"model":"fixture","max_tokens":1,"messages":[{"role":"user","content":[{"type":"image"}]}]}`, "", "invalid_request_error", 400, 0},
		{"tool history", chatPath, `{"model":"fixture","messages":[{"role":"assistant","content":"hello","tool_calls":[]}]}`, "", "tool_calls", 400, 0},
		{"trailing JSON", chatPath, input + ` {}`, "", "expected one JSON value", 400, 0},
		{"body limit", chatPath, input + " ", "", "too large", 413, int64(len(input))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(Options{Key: "fixture-key", MaxBodyBytes: tc.limit}, func(context.Context, []Message) (string, error) {
				t.Error("runner invoked for rejected request")
				return "", nil
			})
			r := requestFor(tc.path, tc.body)
			if tc.wrongHeader != "" {
				r.Header = make(http.Header)
				r.Header.Set(tc.wrongHeader, "fixture-key")
				if tc.wrongHeader == "Authorization" {
					r.Header.Set("Authorization", "Bearer fixture-key")
				}
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.kind) {
				t.Errorf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestTimeoutAndRedaction(t *testing.T) {
	for _, timeout := range []bool{true, false} {
		h := New(Options{Key: "fixture-key", Timeout: 10 * time.Millisecond}, func(ctx context.Context, _ []Message) (string, error) {
			if timeout {
				<-ctx.Done()
			}
			return "", errors.New("private upstream detail")
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, requestFor(chatPath, input))
		want := 502
		if timeout {
			want = 504
		}
		if w.Code != want || strings.Contains(w.Body.String(), "private") {
			t.Errorf("status %d: %s", w.Code, w.Body.String())
		}
	}
}

func TestConcurrentIsolation(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	defer close(release)
	h := New(Options{Key: "fixture-key", MaxConcurrent: 2}, func(ctx context.Context, m []Message) (string, error) {
		started <- m[0].Content
		select {
		case <-release:
			return m[0].Content, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	for _, text := range []string{"first", "second"} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan *httptest.ResponseRecorder, 1)
		r := requestFor(chatPath, strings.Replace(input, "hello", text, 1)).WithContext(ctx)
		go func() { w := httptest.NewRecorder(); h.ServeHTTP(w, r); done <- w }()
		select {
		case got := <-started:
			if got != text {
				t.Fatalf("runner got %q, want %q", got, text)
			}
		case <-time.After(time.Second):
			t.Fatal("runner did not start")
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, requestFor(chatPath, input))
	if w.Code != 429 {
		t.Errorf("overload status = %d", w.Code)
	}
	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest("GET", "/healthz", nil))
	if health.Code != 200 || !strings.Contains(health.Body.String(), `"status":"ok"`) {
		t.Errorf("health status %d: %s", health.Code, health.Body.String())
	}
}
