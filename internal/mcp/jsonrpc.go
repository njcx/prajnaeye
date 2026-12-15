package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// jsonrpcMessage is the union of request, response and notification frames.
type jsonrpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// ErrClosed is returned when the transport has shut down.
var ErrClosed = errors.New("mcp: connection closed")

// codec multiplexes JSON-RPC frames over a bidirectional stream.
type codec struct {
	r  io.Reader
	w  io.Writer
	mw sync.Mutex

	nextID atomic.Int64

	mu      sync.Mutex
	pending map[string]chan jsonrpcMessage
	closed  bool

	notifyMu sync.Mutex
	notify   func(method string, params json.RawMessage)

	done chan struct{}
	err  error
}

func newCodec(r io.Reader, w io.Writer) *codec {
	return &codec{
		r:       r,
		w:       w,
		pending: map[string]chan jsonrpcMessage{},
		done:    make(chan struct{}),
	}
}

// setNotificationHandler registers a callback for server initiated notifications.
func (c *codec) setNotificationHandler(fn func(method string, params json.RawMessage)) {
	c.notifyMu.Lock()
	c.notify = fn
	c.notifyMu.Unlock()
}

// readLoop dispatches frames until EOF.
func (c *codec) readLoop() {
	sc := bufio.NewScanner(c.r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg jsonrpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		c.dispatch(msg)
	}
	c.shutdown(sc.Err())
}

func (c *codec) dispatch(msg jsonrpcMessage) {
	// A response carries an id and no method.
	if msg.Method == "" && len(msg.ID) > 0 {
		key := string(msg.ID)
		c.mu.Lock()
		ch, ok := c.pending[key]
		if ok {
			delete(c.pending, key)
		}
		c.mu.Unlock()
		if ok {
			ch <- msg
		}
		return
	}
	if msg.Method != "" && len(msg.ID) == 0 {
		c.notifyMu.Lock()
		fn := c.notify
		c.notifyMu.Unlock()
		if fn != nil {
			fn(msg.Method, msg.Params)
		}
	}
	// Server to client requests (e.g. sampling) are ignored by this client.
}

func (c *codec) shutdown(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	pending := c.pending
	c.pending = map[string]chan jsonrpcMessage{}
	c.err = err
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
	close(c.done)
}

// call sends a request and waits for the matching response.
func (c *codec) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := c.nextID.Add(1)
	idRaw, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	msg := jsonrpcMessage{JSONRPC: "2.0", ID: idRaw, Method: method, Params: rawParams}
	frame, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}

	ch := make(chan jsonrpcMessage, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	c.pending[string(idRaw)] = ch
	c.mu.Unlock()

	c.mw.Lock()
	werr := ctx.Err()
	if werr == nil {
		_, werr = c.w.Write(append(frame, '\n'))
	}
	c.mw.Unlock()
	if werr != nil {
		c.mu.Lock()
		delete(c.pending, string(idRaw))
		c.mu.Unlock()
		return nil, werr
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, string(idRaw))
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, ErrClosed
	case resp, ok := <-ch:
		if !ok {
			return nil, ErrClosed
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

// notify sends a one-way notification.
func (c *codec) notifyServer(method string, params any) error {
	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	msg := jsonrpcMessage{JSONRPC: "2.0", Method: method, Params: rawParams}
	frame, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.mw.Lock()
	defer c.mw.Unlock()
	_, err = c.w.Write(append(frame, '\n'))
	return err
}
