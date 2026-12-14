package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Anthropic implements the Messages API adapter.
type Anthropic struct {
	http      *Client
	model     string
	maxTokens int
	version   string
}

// DefaultAnthropicVersion is the Messages API version header value.
const DefaultAnthropicVersion = "2023-06-01"

// NewAnthropic builds an Anthropic provider.
func NewAnthropic(apiKey, baseURL, model string, maxTokens int) *Anthropic {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	c := NewClient(apiKey, baseURL)
	c.Headers = map[string]string{
		"x-api-key":         apiKey,
		"anthropic-version": DefaultAnthropicVersion,
	}
	return &Anthropic{http: c, model: model, maxTokens: maxTokens, version: DefaultAnthropicVersion}
}

// Name implements Provider.
func (a *Anthropic) Name() string { return "anthropic" }

// Model implements Provider.
func (a *Anthropic) Model() string { return a.model }

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   any             `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	System        string             `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	Stream        bool               `json:"stream"`
	Temperature   *float64           `json:"temperature,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Thinking      *anthropicThinking `json:"thinking,omitempty"`
}

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens"`
}

// toAnthropicMessages converts neutral messages into the Messages API shape.
func toAnthropicMessages(msgs []Message) ([]anthropicMessage, error) {
	out := make([]anthropicMessage, 0, len(msgs))
	for _, m := range msgs {
		role := string(m.Role)
		if m.Role == RoleSystem {
			continue // system prompts are hoisted into the top level field
		}
		am := anthropicMessage{Role: role}
		for _, blk := range m.Content {
			switch blk.Type {
			case BlockText:
				if strings.TrimSpace(blk.Text) == "" {
					continue
				}
				am.Content = append(am.Content, anthropicBlock{Type: "text", Text: blk.Text})
			case BlockThinking:
				if strings.TrimSpace(blk.Text) == "" {
					continue
				}
				am.Content = append(am.Content, anthropicBlock{Type: "thinking", Thinking: blk.Text, Signature: blk.Signature})
			case BlockToolUse:
				input := blk.Input
				if len(input) == 0 {
					input = json.RawMessage("{}")
				}
				am.Content = append(am.Content, anthropicBlock{Type: "tool_use", ID: blk.ID, Name: blk.Name, Input: input})
			case BlockToolResult:
				am.Content = append(am.Content, anthropicBlock{
					Type:      "tool_result",
					ToolUseID: blk.ToolUseID,
					Content:   blk.Text,
					IsError:   blk.IsError,
				})
			default:
				return nil, fmt.Errorf("anthropic: unsupported block type %q", blk.Type)
			}
		}
		if len(am.Content) == 0 {
			continue
		}
		out = append(out, am)
	}
	if len(out) == 0 {
		return nil, errors.New("anthropic: no messages to send")
	}
	return out, nil
}

// Stream implements Provider.
func (a *Anthropic) Stream(ctx context.Context, req *Request, onDelta StreamHandler) (*Response, error) {
	model := req.Model
	if model == "" {
		model = a.model
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = a.maxTokens
	}
	system := req.System
	var sysParts []string
	if system != "" {
		sysParts = append(sysParts, system)
	}
	for _, m := range req.Messages {
		if m.Role == RoleSystem {
			if t := m.Text(); t != "" {
				sysParts = append(sysParts, t)
			}
		}
	}
	anthropicMsgs, err := toAnthropicMessages(req.Messages)
	if err != nil {
		return nil, err
	}

	body := anthropicRequest{
		Model:         model,
		MaxTokens:     maxTokens,
		System:        strings.Join(sysParts, "\n\n"),
		Messages:      anthropicMsgs,
		Stream:        true,
		Temperature:   req.Temperature,
		StopSequences: req.StopSequences,
	}
	for _, t := range req.Tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		body.Tools = append(body.Tools, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	if req.ThinkingBudget > 0 {
		body.Thinking = &anthropicThinking{Type: "enabled", BudgetTokens: req.ThinkingBudget}
		// Anthropic requires temperature=1 when thinking is enabled.
		one := 1.0
		body.Temperature = &one
		if body.MaxTokens <= req.ThinkingBudget {
			body.MaxTokens = req.ThinkingBudget + 4096
		}
	}

	url := a.http.BaseURL + "/v1/messages"
	stream, err := a.http.PostStream(ctx, url, body, func(r *http.Request) {
		r.Header.Set("x-api-key", a.http.APIKey)
		r.Header.Set("anthropic-version", a.version)
	})
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	return a.consume(stream, onDelta)
}

type anthropicEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Model string `json:"model"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
		Text  string          `json:"text"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *Anthropic) consume(stream *StreamReader, onDelta StreamHandler) (*Response, error) {
	var (
		blocks   = map[int]*ContentBlock{}
		order    []int
		jsonBuf  = strings.Builder{}
		usage    Usage
		model    string
		stop     StopReason
		curIndex = -1
	)

	ensure := func(i int) *ContentBlock {
		if b, ok := blocks[i]; ok {
			return b
		}
		b := &ContentBlock{Type: BlockText}
		blocks[i] = b
		order = append(order, i)
		return b
	}

	emit := func(d Delta) error {
		if onDelta == nil {
			return nil
		}
		return onDelta(d)
	}

	for {
		ev, err := stream.Next()
		if err != nil {
			if errors.Is(err, ErrStreamClosed) {
				break
			}
			return nil, err
		}
		if ev.Data == "" {
			continue
		}
		var payload anthropicEvent
		if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
			continue
		}
		switch payload.Type {
		case "message_start":
			if payload.Message != nil {
				model = payload.Message.Model
				usage.InputTokens = payload.Message.Usage.InputTokens
			}
		case "content_block_start":
			if payload.ContentBlock == nil {
				continue
			}
			curIndex = payload.Index
			b := ensure(payload.Index)
			switch payload.ContentBlock.Type {
			case "tool_use":
				b.Type = BlockToolUse
				b.ID = payload.ContentBlock.ID
				b.Name = payload.ContentBlock.Name
				jsonBuf.Reset()
			case "thinking":
				b.Type = BlockThinking
			case "redacted_thinking":
				b.Type = BlockThinking
				b.Text = "[redacted thinking]"
			default:
				b.Type = BlockText
			}
		case "content_block_delta":
			if payload.Delta == nil {
				continue
			}
			b := ensure(payload.Index)
			switch payload.Delta.Type {
			case "text_delta":
				b.Text += payload.Delta.Text
				if err := emit(Delta{Text: payload.Delta.Text}); err != nil {
					return nil, err
				}
			case "thinking_delta":
				b.Text += payload.Delta.Thinking
				if err := emit(Delta{Thinking: payload.Delta.Thinking}); err != nil {
					return nil, err
				}
			case "signature_delta":
				b.Signature += payload.Delta.Signature
			case "input_json_delta":
				jsonBuf.WriteString(payload.Delta.PartialJSON)
			}
		case "content_block_stop":
			if b, ok := blocks[curIndex]; ok && b.Type == BlockToolUse {
				raw := strings.TrimSpace(jsonBuf.String())
				if raw == "" {
					raw = "{}"
				}
				b.Input = json.RawMessage(raw)
				jsonBuf.Reset()
			}
		case "message_delta":
			if payload.Delta != nil && payload.Delta.StopReason != "" {
				stop = mapAnthropicStop(payload.Delta.StopReason)
			}
			if payload.Usage != nil {
				usage.OutputTokens = payload.Usage.OutputTokens
			}
		case "error":
			return nil, fmt.Errorf("anthropic stream error: %s", ev.Data)
		case "message_stop":
			goto done
		}
	}

done:
	resp := &Response{StopReason: stop, Usage: usage, Model: model}
	resp.Message.Role = RoleAssistant
	for _, i := range order {
		b := blocks[i]
		if b.Type == BlockText && strings.TrimSpace(b.Text) == "" {
			continue
		}
		if b.Type == BlockThinking && strings.TrimSpace(b.Text) == "" {
			continue
		}
		resp.Message.Content = append(resp.Message.Content, *b)
	}
	if resp.StopReason == "" {
		if resp.Message.HasToolUse() {
			resp.StopReason = StopToolUse
		} else {
			resp.StopReason = StopEndTurn
		}
	}
	return resp, nil
}

func mapAnthropicStop(s string) StopReason {
	switch s {
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxToken
	case "end_turn", "stop_sequence":
		return StopEndTurn
	default:
		return StopEndTurn
	}
}
