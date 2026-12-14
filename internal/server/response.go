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
	writeJSON(w, status, envelope)
}

// The runner returns final text only; SSE frames that text rather than forwarding
// intermediate model output or tool activity.
func respond(w http.ResponseWriter, anthropic, stream bool, model, text string) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		writeError(w, anthropic, 500, "could not create response identifier")
		return
	}
	id := hex.EncodeToString(entropy[:])
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
	}
	if anthropic {
		respondMessages(w, stream, "msg_"+id, model, text)
	} else {
		respondChat(w, stream, "chatcmpl-"+id, model, text)
	}
}

func respondChat(w http.ResponseWriter, stream bool, id, model, text string) {
	created := time.Now().Unix()
	frame := func(kind string, choice object) object {
		choice["index"] = 0
		return object{"id": id, "model": model, "created": created, "object": kind, "choices": []object{choice}}
	}
	if !stream {
		writeJSON(w, 200, frame("chat.completion", object{"finish_reason": "stop", "message": object{"role": "assistant", "content": text}}))
		return
	}
	for _, choice := range []object{
		{"delta": object{"role": "assistant", "content": ""}, "finish_reason": nil},
		{"delta": object{"content": text}, "finish_reason": nil},
		{"delta": object{}, "finish_reason": "stop"},
	} {
		if !writeEvent(w, "", frame("chat.completion.chunk", choice)) {
			return
		}
	}
	if _, err := io.WriteString(w, "data: [DONE]\n\n"); err == nil {
		_ = http.NewResponseController(w).Flush()
	}
}

func respondMessages(w http.ResponseWriter, stream bool, id, model, text string) {
	block := func(text string) object { return object{"type": "text", "text": text} }
	// The runner does not report usage; zero counters are compatibility placeholders.
	usage := object{"input_tokens": 0, "output_tokens": 0}
	msg := object{"id": id, "type": "message", "model": model, "role": "assistant", "stop_sequence": nil, "usage": usage}
	if !stream {
		msg["content"] = []object{block(text)}
		msg["stop_reason"] = "end_turn"
		writeJSON(w, 200, msg)
		return
	}
	msg["content"] = []object{}
	msg["stop_reason"] = nil
	for _, event := range []struct {
		name string
		data object
	}{
		{"message_start", object{"message": msg}},
		{"content_block_start", object{"index": 0, "content_block": block("")}},
		{"content_block_delta", object{"index": 0, "delta": object{"type": "text_delta", "text": text}}},
		{"content_block_stop", object{"index": 0}},
		{"message_delta", object{"delta": object{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": usage}},
		{"message_stop", object{}},
	} {
		event.data["type"] = event.name
		if !writeEvent(w, event.name, event.data) {
			return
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
