package server

import (
	"bufio"
	"context"
	"errors"
	"io"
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

func TestLivePlan(t *testing.T) {
	for _, path := range []string{chatPath, messagesPath} {
		t.Run(path, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(New(Options{Key: "fixture-key"}, func(ctx context.Context, _ []Message) (string, error) {
				if err := PlanObserver(ctx)([]PlanItem{{Content: "step", Status: "in_progress"}}); err != nil {
					return "", err
				}
				select {
				case <-release:
					return "final answer", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+path, strings.NewReader(`{"model":"fixture","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer fixture-key")
			req.Header.Set("X-Api-Key", "fixture-key")
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("unexpected response: %s %v", res.Status, res.Header)
			}
			reader := bufio.NewReader(res.Body)
			for _, want := range []string{"event: plan\n", `data: {"items":[{"content":"step","status":"in_progress"}],"type":"plan"}` + "\n", "\n"} {
				line, err := reader.ReadString('\n')
				if err != nil || line != want {
					t.Fatalf("read %q (%v), want %q", line, err, want)
				}
			}
			close(release)
			rest, err := io.ReadAll(reader)
			end := "data: [DONE]\n\n"
			if path == messagesPath {
				end = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
			}
			if err != nil || !strings.Contains(string(rest), "final answer") || !strings.HasSuffix(string(rest), end) {
				t.Fatalf("read %q (%v), want final answer and %q", rest, err, end)
			}
		})
	}
}

func TestPlanStreamFailure(t *testing.T) {
	for _, path := range []string{chatPath, messagesPath} {
		for _, started := range []bool{false, true} {
			h := New(Options{Key: "fixture-key"}, func(ctx context.Context, _ []Message) (string, error) {
				if started {
					if err := PlanObserver(ctx)(nil); err != nil {
						return "", err
					}
				}
				return "", errors.New("private upstream detail")
			})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, requestFor(path, `{"stream":true,"max_tokens":32,`+input[1:]))
			body := w.Body.String()
			if strings.Contains(body, "private upstream") || !strings.Contains(body, "completion failed") {
				t.Fatalf("%s: unexpected error %q", path, body)
			}
			if started {
				if w.Code != 200 || !strings.HasPrefix(body, "event: plan\n") || !strings.Contains(body, `"items":[]`) || !strings.Contains(body, "\n\nevent: error\n") || strings.Contains(body, "[DONE]") || strings.Contains(body, "message_stop") {
					t.Fatalf("%s: unexpected committed response %d %q", path, w.Code, body)
				}
			} else if w.Code != 502 || w.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("%s: unexpected uncommitted response %d %q", path, w.Code, body)
			}
		}
	}
}
func TestLiveText(t *testing.T) {
	for _, path := range []string{chatPath, messagesPath} {
		t.Run(path, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(New(Options{Key: "fixture-key"}, func(ctx context.Context, _ []Message) (string, error) {
				if err := TextObserver(ctx)("first fragment"); err != nil {
					return "", err
				}
				select {
				case <-release:
					return "first fragmentsecond fragment", TextObserver(ctx)("second fragment")
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+path, strings.NewReader(`{"model":"fixture","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer fixture-key")
			req.Header.Set("X-Api-Key", "fixture-key")
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("unexpected response: %s %v", res.Status, res.Header)
			}
			reader := bufio.NewReader(res.Body)
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatalf("live delta did not arrive before runner completed: %v", err)
				}
				if strings.Contains(line, "first fragment") {
					break
				}
			}
			close(release)
			rest, err := io.ReadAll(reader)
			end := "data: [DONE]\n\n"
			if path == messagesPath {
				end = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
			}
			if err != nil || strings.Contains(string(rest), "first fragment") || strings.Count(string(rest), "second fragment") != 1 || !strings.HasSuffix(string(rest), end) {
				t.Fatalf("read %q (%v), want second delta once and %q", rest, err, end)
			}
		})
	}
}
