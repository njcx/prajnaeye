package llm

import (
	"context"
	"encoding/json"
)

// Delta is an incremental update emitted while a response streams in.
// Only human readable text and reasoning are surfaced as deltas; tool calls
// are accumulated by the provider and delivered on the final Response.
type Delta struct {
	Text     string
	Thinking string
}

// StreamHandler consumes deltas as they arrive. Returning an error aborts the
// stream.
type StreamHandler func(Delta) error

// Provider is a chat backend that can stream a completion.
type Provider interface {
	// Name identifies the provider, e.g. "openai" or "anthropic".
	Name() string
	// Model returns the model configured for this provider.
	Model() string
	// Stream performs one completion round trip.
	Stream(ctx context.Context, req *Request, onDelta StreamHandler) (*Response, error)
}

// jsonMarshal is a thin wrapper so helpers stay easy to stub in tests.
func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}
