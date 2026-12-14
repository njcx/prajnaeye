package llm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Event is a decoded server-sent event.
type Event struct {
	Event string
	Data  string
}

// ErrStreamClosed signals that the SSE stream ended normally.
var ErrStreamClosed = errors.New("stream closed")

// StreamReader incrementally decodes server-sent events from a reader.
type StreamReader struct {
	scanner *bufio.Scanner
	closer  io.Closer
}

// NewStreamReader wraps a reader in an SSE decoder.
func NewStreamReader(r io.Reader) *StreamReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	return &StreamReader{scanner: sc}
}

// NewStreamReaderCloser wraps a reader and closes it when done.
func NewStreamReaderCloser(r io.ReadCloser) *StreamReader {
	sr := NewStreamReader(r)
	sr.closer = r
	return sr
}

// Next returns the next event, or ErrStreamClosed when the stream ends.
func (s *StreamReader) Next() (Event, error) {
	var ev Event
	var data strings.Builder
	for {
		if !s.scanner.Scan() {
			if err := s.scanner.Err(); err != nil {
				return ev, err
			}
			if data.Len() > 0 {
				ev.Data = data.String()
				return ev, nil
			}
			return ev, ErrStreamClosed
		}
		line := s.scanner.Text()
		if line == "" {
			if data.Len() > 0 {
				ev.Data = data.String()
				return ev, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // comment / heartbeat
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			ev.Event = value
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
		}
	}
}

// Close releases the underlying stream.
func (s *StreamReader) Close() error {
	if s.closer != nil {
		return s.closer.Close()
	}
	return nil
}

// Client performs authenticated streaming HTTP requests against a provider.
type Client struct {
	HTTP       *http.Client
	APIKey     string
	BaseURL    string
	Headers    map[string]string
	MaxRetries int
}

// NewClient creates a streaming HTTP client.
func NewClient(apiKey, baseURL string) *Client {
	return &Client{
		HTTP: &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				MaxIdleConns:        50,
				IdleConnTimeout:     90 * time.Second,
				TLSHandshakeTimeout: 15 * time.Second,
			},
		},
		APIKey:     apiKey,
		BaseURL:    strings.TrimRight(baseURL, "/"),
		MaxRetries: 2,
	}
}

// HTTPError is returned when the provider answers with a non-2xx status.
type HTTPError struct {
	StatusCode int
	Body       string
}

func (e *HTTPError) Error() string {
	msg := strings.TrimSpace(e.Body)
	if len(msg) > 1200 {
		msg = msg[:1200] + "..."
	}
	return strings.TrimSpace(strings.Join([]string{
		"provider error", httpStatusText(e.StatusCode), msg,
	}, ": "))
}

// Retryable reports whether the error is worth retrying.
func (e *HTTPError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500
}

func httpStatusText(code int) string {
	if t := http.StatusText(code); t != "" {
		return t
	}
	return "status " + itoa(code)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// PostStream sends a JSON body and returns a decoded SSE stream.
func (c *Client) PostStream(ctx context.Context, url string, body any, mutate func(*http.Request)) (*StreamReader, error) {
	payload, err := jsonMarshal(body)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 800 * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		for k, v := range c.Headers {
			req.Header.Set(k, v)
		}
		if mutate != nil {
			mutate(req)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			defer resp.Body.Close()
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			httpErr := &HTTPError{StatusCode: resp.StatusCode, Body: string(data)}
			if httpErr.Retryable() && attempt < c.MaxRetries {
				lastErr = httpErr
				continue
			}
			return nil, httpErr
		}
		return NewStreamReaderCloser(resp.Body), nil
	}
	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	return nil, lastErr
}
