package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxRemoteFrame = 16 << 20

var ErrSessionExpired = errors.New("mcp: remote session expired")

type remoteTransport struct {
	client            *http.Client
	endpoint          *url.URL
	headers           http.Header
	legacy            bool
	ctx               context.Context
	cancel            context.CancelFunc
	next              atomic.Int64
	mu                sync.Mutex
	protocol, session string
	expired, closed   bool
	pending           map[string]chan jsonrpcMessage
}

func newRemote(ctx context.Context, cfg ServerConfig) (rpcTransport, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("mcp: invalid remote URL")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme != "https" && (u.Scheme != "http" || !(strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback())) {
		return nil, errors.New("mcp: remote URL requires HTTPS except on loopback")
	}
	h := make(http.Header)
	for key, value := range cfg.Headers {
		key = http.CanonicalHeaderKey(key)
		switch key {
		case "Accept", "Content-Type", "Mcp-Session-Id", "Mcp-Protocol-Version", "Host", "Content-Length", "Transfer-Encoding":
			return nil, errors.New("mcp: reserved remote header")
		}
		missing := false
		value = os.Expand(value, func(key string) string { v, ok := os.LookupEnv(key); missing = missing || !ok; return v })
		if missing {
			return nil, errors.New("mcp: missing remote header environment variable")
		}
		h.Set(key, value)
	}
	life, cancel := context.WithCancel(context.Background())
	r := &remoteTransport{client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, endpoint: u, headers: h, legacy: cfg.Transport == "sse", ctx: life, cancel: cancel, pending: make(map[string]chan jsonrpcMessage)}
	if r.legacy {
		if err := r.connectLegacy(ctx); err != nil {
			cancel()
			return nil, err
		}
	}
	return r, nil
}

func (r *remoteTransport) setProtocol(v string) { r.mu.Lock(); r.protocol = v; r.mu.Unlock() }

func (r *remoteTransport) request(ctx context.Context, method string, endpoint *url.URL, payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), nil)
	if err != nil {
		return nil, errors.New("mcp: invalid HTTP request")
	}
	if payload != nil {
		req.Body = io.NopCloser(bytes.NewReader(payload))
		req.ContentLength = int64(len(payload))
	}
	req.Header = r.headers.Clone()
	req.Header.Set("Accept", "text/event-stream")
	if method == http.MethodPost {
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
	}
	r.mu.Lock()
	session := r.session
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	if r.protocol != "" && !r.legacy {
		req.Header.Set("Mcp-Protocol-Version", r.protocol)
	}
	r.mu.Unlock()
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("mcp: remote HTTP request failed")
	}
	if resp.StatusCode == http.StatusNotFound && session != "" && !r.legacy {
		resp.Body.Close()
		r.mu.Lock()
		r.expired = true
		r.mu.Unlock()
		return nil, ErrSessionExpired
	}
	return resp, nil
}

func mediaType(resp *http.Response) string {
	t, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return t
}

func streamEvents(body io.Reader, visit func(kind string, data []byte) bool) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 4096), maxRemoteFrame)
	var kind string
	var data []byte
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			if len(data) > 0 && visit(kind, data[:len(data)-1]) {
				return nil
			}
			kind = ""
			data = data[:0]
			continue
		}
		field, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			kind = string(value)
		case "data":
			if len(data)+len(value)+1 > maxRemoteFrame {
				return errors.New("mcp: SSE event too large")
			}
			data = append(data, value...)
			data = append(data, '\n')
		}
	}
	if sc.Err() != nil {
		return errors.New("mcp: SSE stream read failed")
	}
	return io.EOF
}

func (r *remoteTransport) connectLegacy(ctx context.Context) error {
	ready := make(chan *url.URL, 1)
	failed := make(chan error, 1)
	origin := r.endpoint
	go func() {
		defer r.cancel()
		resp, err := r.request(r.ctx, http.MethodGet, origin, nil)
		if err != nil {
			failed <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || mediaType(resp) != "text/event-stream" {
			failed <- fmt.Errorf("mcp: invalid legacy SSE response (HTTP %d)", resp.StatusCode)
			return
		}
		established := false
		streamEvents(resp.Body, func(kind string, data []byte) bool {
			if kind == "endpoint" && !established {
				u, err := origin.Parse(string(data))
				if err != nil || u.User != nil || u.Fragment != "" || u.Scheme != origin.Scheme || !strings.EqualFold(u.Hostname(), origin.Hostname()) || effectivePort(u) != effectivePort(origin) {
					failed <- errors.New("mcp: invalid or cross-origin legacy SSE endpoint")
					return true
				}
				established = true
				ready <- u
			} else if kind == "message" || kind == "" {
				var msg jsonrpcMessage
				if json.Unmarshal(data, &msg) == nil && msg.JSONRPC == "2.0" && msg.Method == "" {
					r.mu.Lock()
					ch := r.pending[string(msg.ID)]
					delete(r.pending, string(msg.ID))
					r.mu.Unlock()
					if ch != nil {
						ch <- msg
					}
				}
			}
			return false
		})
	}()
	select {
	case u := <-ready:
		r.endpoint = u
		return nil
	case err := <-failed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ctx.Done():
		select {
		case err := <-failed:
			return err
		default:
			return ErrClosed
		}
	}
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (r *remoteTransport) startListening() {
	if r.legacy {
		return
	}
	go func() {
		resp, err := r.request(r.ctx, http.MethodGet, r.endpoint, nil)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && mediaType(resp) == "text/event-stream" {
			_ = streamEvents(resp.Body, func(string, []byte) bool { return false })
		}
	}()
}

func (r *remoteTransport) call(ctx context.Context, method string, params, result any) error {
	return r.send(ctx, method, params, result, true)
}
func (r *remoteTransport) notify(ctx context.Context, method string, params any) error {
	return r.send(ctx, method, params, nil, false)
}
func (r *remoteTransport) send(ctx context.Context, method string, params, result any, call bool) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	msg := jsonrpcMessage{JSONRPC: "2.0", Method: method, Params: raw}
	if call {
		msg.ID = json.RawMessage(fmt.Sprint(r.next.Add(1)))
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.expired {
		r.mu.Unlock()
		return ErrSessionExpired
	}
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return ErrClosed
	}
	var ch chan jsonrpcMessage
	id := string(msg.ID)
	if call && r.legacy {
		ch = make(chan jsonrpcMessage, 1)
		r.pending[id] = ch
	}
	r.mu.Unlock()
	if ch != nil {
		defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	resp, err := r.request(ctx, http.MethodPost, r.endpoint, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mcp: remote POST returned HTTP %d", resp.StatusCode)
	}
	if !r.legacy && method == "initialize" {
		r.mu.Lock()
		r.session = resp.Header.Get("Mcp-Session-Id")
		r.mu.Unlock()
	}
	if !call {
		return nil
	}
	var reply jsonrpcMessage
	switch {
	case r.legacy:
		select {
		case reply = <-ch:
		case <-r.ctx.Done():
			return ErrClosed
		case <-ctx.Done():
			if r.ctx.Err() != nil {
				return ErrClosed
			}
			return ctx.Err()
		}
	case mediaType(resp) == "application/json":
		body, e := io.ReadAll(io.LimitReader(resp.Body, maxRemoteFrame+1))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil || len(body) > maxRemoteFrame || json.Unmarshal(body, &reply) != nil {
			return errors.New("mcp: invalid JSON response")
		}
	case mediaType(resp) == "text/event-stream":
		err = streamEvents(resp.Body, func(kind string, data []byte) bool {
			var candidate jsonrpcMessage
			if (kind == "" || kind == "message") && json.Unmarshal(data, &candidate) == nil && candidate.JSONRPC == "2.0" && candidate.Method == "" && string(candidate.ID) == id {
				reply = candidate
				return true
			}
			return false
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("mcp: response stream ended: %w", err)
		}
	default:
		return errors.New("mcp: unsupported response content type")
	}
	if reply.JSONRPC != "2.0" || reply.Method != "" || string(reply.ID) != id {
		return errors.New("mcp: invalid JSON-RPC response")
	}
	if reply.Error != nil {
		return &rpcError{Code: reply.Error.Code, Message: "remote server returned an error"}
	}
	if len(reply.Result) == 0 {
		return errors.New("mcp: missing JSON-RPC result")
	}
	if result == nil {
		return nil
	}
	if json.Unmarshal(reply.Result, result) != nil {
		return errors.New("mcp: invalid remote JSON-RPC result")
	}
	return nil
}

func (r *remoteTransport) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	terminate := !r.legacy && r.session != "" && !r.expired
	r.mu.Unlock()
	r.cancel()
	if !terminate {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := r.request(ctx, http.MethodDelete, r.endpoint, nil)
	if errors.Is(err, ErrSessionExpired) {
		return nil
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("mcp: remote DELETE returned HTTP %d", resp.StatusCode)
	}
	return nil
}
