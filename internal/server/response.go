package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type object map[string]any

func writeJSON(w http.ResponseWriter, status int, result object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}

func writeError(w http.ResponseWriter, anthropic bool, status int, message string) {
	writeJSON(w, status, errorEnvelope(anthropic, status, message))
}

func errorEnvelope(anthropic bool, status int, message string) object {
	kind := "invalid_request_error"
	switch {
	case status == http.StatusUnauthorized && anthropic:
		kind = "authentication_error"
	case status == http.StatusNotFound && anthropic:
		kind = "not_found_error"
	case status == http.StatusRequestEntityTooLarge && anthropic:
		kind = "request_too_large"
	case status == http.StatusTooManyRequests:
		kind = "rate_limit_error"
	case status >= 500 && anthropic:
		kind = "api_error"
	case status >= 500:
		kind = "server_error"
	}
	detail := object{"type": kind, "message": message}
	envelope := object{"error": detail}
	if anthropic {
		envelope["type"] = "error"
	} else {
		detail["param"] = nil
		detail["code"] = nil
		if status == http.StatusUnauthorized {
			detail["code"] = "invalid_api_key"
		}
	}
	return envelope
}

func startSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
}

type completion struct {
	w         http.ResponseWriter
	anthropic bool
	id, model string
	created   int64
}

func newCompletion(w http.ResponseWriter, anthropic bool, model string) *completion {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return nil
	}
	prefix := "chatcmpl-"
	if anthropic {
		prefix = "msg_"
	}
	return &completion{w, anthropic, prefix + hex.EncodeToString(entropy[:]), model, time.Now().Unix()}
}

func (c *completion) chat(kind string, choice object) object {
	choice["index"] = 0
	return object{"id": c.id, "model": c.model, "created": c.created, "object": kind, "choices": []object{choice}}
}

func textBlock(text string) object { return object{"type": "text", "text": text} }
func usage() object                { return object{"input_tokens": 0, "output_tokens": 0} }
func (c *completion) message(content []object, stop any) object {
	return object{"id": c.id, "type": "message", "model": c.model, "role": "assistant", "content": content, "stop_reason": stop, "stop_sequence": nil, "usage": usage()}
}
func (c *completion) json(text string) {
	if c.anthropic {
		writeJSON(c.w, 200, c.message([]object{textBlock(text)}, "end_turn"))
		return
	}
	writeJSON(c.w, 200, c.chat("chat.completion", object{"finish_reason": "stop", "message": object{"role": "assistant", "content": text}}))
}
func (c *completion) chunk(delta object, finish any) bool {
	return writeEvent(c.w, "", c.chat("chat.completion.chunk", object{"delta": delta, "finish_reason": finish}))
}
func (c *completion) event(name string, data object) bool {
	data["type"] = name
	return writeEvent(c.w, name, data)
}
func (c *completion) start() bool {
	if !c.anthropic {
		return c.chunk(object{"role": "assistant", "content": ""}, nil)
	}
	return c.event("message_start", object{"message": c.message([]object{}, nil)}) &&
		c.event("content_block_start", object{"index": 0, "content_block": textBlock("")})
}
func (c *completion) delta(text string) bool {
	if !c.anthropic {
		return c.chunk(object{"content": text}, nil)
	}
	return c.event("content_block_delta", object{"index": 0, "delta": object{"type": "text_delta", "text": text}})
}
func (c *completion) finish() {
	if c.anthropic {
		if c.event("content_block_stop", object{"index": 0}) && c.event("message_delta", object{"delta": object{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": usage()}) {
			c.event("message_stop", object{})
		}
	} else if c.chunk(object{}, "stop") {
		if _, err := io.WriteString(c.w, "data: [DONE]\n\n"); err == nil {
			_ = http.NewResponseController(c.w).Flush()
		}
	}
}

func writeEvent(w http.ResponseWriter, name string, data object) bool {
	encoded, err := json.Marshal(data)
	if err != nil {
		return false
	}
	if name != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", name); err != nil {
			return false
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", encoded); err != nil {
		return false
	}
	err = http.NewResponseController(w).Flush()
	return err == nil || err == http.ErrNotSupported
}
