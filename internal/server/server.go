// Package server implements the text-only HTTP compatibility endpoints.
package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Message struct{ Role, Content string }

// Runner receives an independent conversation and must honor context cancellation.
type Runner func(context.Context, []Message) (string, error)

type Options struct {
	Key           string
	Model         string // Optional public model name; the runner always controls upstream routing.
	MaxConcurrent int
	MaxBodyBytes  int64
	Timeout       time.Duration
}

type tokenLimitKey struct{}

// MaxTokens returns the requested output limit, or zero when unspecified.
func MaxTokens(ctx context.Context) int {
	n, _ := ctx.Value(tokenLimitKey{}).(int)
	return n
}

const chatPath = "/v1/chat/completions"
const messagesPath = "/v1/messages"

// New creates a handler without opening a listener or resolving credentials.
func New(opts Options, run Runner) http.Handler {
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = 4
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 1 << 20
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Minute
	}
	slots := make(chan struct{}, opts.MaxConcurrent)
	keyHash := sha256.Sum256([]byte(opts.Key))
	hasKey := strings.TrimSpace(opts.Key) != ""
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		anthropic := r.URL.Path == messagesPath
		fail := func(status int, message string) { writeError(w, anthropic, status, message) }
		switch r.URL.Path {
		case "/healthz":
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				fail(405, "method not allowed")
				return
			}
			writeJSON(w, 200, object{"status": "ok"})
			return
		case chatPath, messagesPath:
		default:
			fail(404, "endpoint not found")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			fail(405, "method not allowed")
			return
		}
		candidate := sha256.Sum256([]byte(credential(r.Header, anthropic)))
		if !hasKey || subtle.ConstantTimeCompare(candidate[:], keyHash[:]) != 1 {
			if !anthropic {
				w.Header().Set("WWW-Authenticate", "Bearer")
			}
			fail(401, "missing or invalid API key")
			return
		}
		if anthropic && r.Header.Get("anthropic-beta") != "" {
			fail(400, "anthropic-beta is not supported")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			fail(429, "too many concurrent requests")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), opts.Timeout)
		defer cancel()
		deadline, _ := ctx.Deadline()
		controller := http.NewResponseController(w)
		if controller.SetReadDeadline(deadline) == nil {
			defer controller.SetReadDeadline(time.Time{})
		}
		body := http.MaxBytesReader(w, r.Body, opts.MaxBodyBytes)
		defer body.Close()
		data, err := io.ReadAll(body)
		if err != nil {
			var oversized *http.MaxBytesError
			switch {
			case errors.As(err, &oversized):
				fail(413, "request body is too large")
			case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
				fail(408, "request body timed out")
			default:
				fail(400, "could not read request body")
			}
			return
		}
		req, messages, err := parseRequest(data, anthropic)
		if err != nil {
			fail(400, err.Error())
			return
		}
		if opts.Model != "" && req.Model != opts.Model {
			fail(404, "requested model is not served")
			return
		}
		if run == nil {
			fail(500, "runner unavailable")
			return
		}
		if ctx.Err() != nil {
			fail(504, "request timed out or was canceled")
			return
		}
		ctx = context.WithValue(ctx, tokenLimitKey{}, req.MaxTokens)
		text, err := run(ctx, messages)
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
			fail(504, "request timed out")
		case ctx.Err() != nil:
			return // Client disconnected.
		case err != nil:
			fail(502, "completion failed")
		default:
			respond(w, anthropic, req.Stream, req.Model, text)
		}
	})
}

func credential(h http.Header, anthropic bool) string {
	if anthropic {
		if values := h.Values("X-Api-Key"); len(values) == 1 {
			return values[0]
		}
	} else if values := h.Values("Authorization"); len(values) == 1 {
		scheme, value, ok := strings.Cut(values[0], " ")
		if ok && strings.EqualFold(scheme, "Bearer") {
			return strings.TrimLeft(value, " ")
		}
	}
	return ""
}

type wireMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}
type request struct {
	Model     string        `json:"model"`
	Stream    bool          `json:"stream"`
	MaxTokens int           `json:"max_tokens"`
	Messages  []wireMessage `json:"messages"`
}
type messagesRequest struct {
	request
	System json.RawMessage `json:"system"`
}

func parseRequest(data []byte, anthropic bool) (request, []Message, error) {
	var in messagesRequest
	var target any = &in.request
	if anthropic {
		target = &in
	}
	if err := strictJSON(data, target); err != nil {
		return request{}, nil, err
	}
	if strings.TrimSpace(in.Model) == "" {
		return request{}, nil, errors.New("model is required")
	}
	if len(in.Messages) == 0 {
		return request{}, nil, errors.New("messages must not be empty")
	}
	if (anthropic && in.MaxTokens <= 0) || in.MaxTokens < 0 {
		return request{}, nil, errors.New("max_tokens must be a positive integer")
	}
	messages := make([]Message, 0, len(in.Messages)+1)
	if len(in.System) != 0 {
		text, err := textContent(in.System)
		if err != nil {
			return request{}, nil, fmt.Errorf("system: %w", err)
		}
		messages = append(messages, Message{"system", text})
	}
	for i, msg := range in.Messages {
		switch msg.Role {
		case "user", "assistant":
		case "system", "developer":
			if !anthropic {
				break
			}
			fallthrough
		default:
			return request{}, nil, fmt.Errorf("messages[%d]: unsupported role", i)
		}
		text, err := textContent(msg.Content)
		if err != nil {
			return request{}, nil, fmt.Errorf("messages[%d]: %w", i, err)
		}
		messages = append(messages, Message{msg.Role, text})
	}
	return in.request, messages, nil
}

func strictJSON(data []byte, target any) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		if strings.HasPrefix(err.Error(), "json: unknown field ") {
			return err
		}
		return errors.New("invalid JSON or field type")
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func textContent(data json.RawMessage) (string, error) {
	var text *string
	if json.Unmarshal(data, &text) == nil && text != nil {
		return *text, nil
	}
	var blocks []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if err := strictJSON(data, &blocks); err != nil {
		return "", fmt.Errorf("expected text content: %w", err)
	}
	if len(blocks) == 0 {
		return "", errors.New("expected nonempty text blocks")
	}
	var out strings.Builder
	for _, block := range blocks {
		if block.Type != "text" || block.Text == nil {
			return "", errors.New("only text blocks are supported")
		}
		out.WriteString(*block.Text)
	}
	return out.String(), nil
}
