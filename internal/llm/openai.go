package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// OpenAI implements the Chat Completions streaming adapter. It works against
// api.openai.com and any compatible endpoint (DeepSeek, Qwen, vLLM, Ollama,
// OpenRouter, Azure, ...).
type OpenAI struct {
	http              *Client
	model             string
	maxTokens         int
	supportsReasoning bool
	reasoningEffort   string
}

// NewOpenAI builds an OpenAI compatible provider.
func NewOpenAI(apiKey, baseURL, model string, maxTokens int) *OpenAI {
	return NewOpenAIWithReasoning(apiKey, baseURL, model, maxTokens, "")
}

// NewOpenAIWithReasoning builds an OpenAI compatible provider with an
// explicit reasoning_effort override ("" keeps model-based defaults).
func NewOpenAIWithReasoning(apiKey, baseURL, model string, maxTokens int, reasoningEffort string) *OpenAI {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	c := NewClient(apiKey, baseURL)
	if apiKey != "" {
		c.Headers = map[string]string{"Authorization": "Bearer " + apiKey}
	}
	p := &OpenAI{http: c, model: model, maxTokens: maxTokens, reasoningEffort: reasoningEffort}
	p.supportsReasoning = looksLikeReasoningModel(model)
	return p
}

func looksLikeReasoningModel(model string) bool {
	m := strings.ToLower(model)
	for _, prefix := range []string{"o1", "o3", "o4", "deepseek-reasoner", "qwq", "reasoning"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

// Name implements Provider.
func (o *OpenAI) Name() string { return "openai" }

// Model implements Provider.
func (o *OpenAI) Model() string { return o.model }

type oaFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type oaToolCall struct {
	Index    int        `json:"index"`
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaMessage struct {
	Role             string       `json:"role"`
	Content          any          `json:"content,omitempty"`
	ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
	ReasoningContent string       `json:"reasoning_content,omitempty"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type oaRequest struct {
	Model             string      `json:"model"`
	Messages          []oaMessage `json:"messages"`
	Tools             []oaTool    `json:"tools,omitempty"`
	MaxTokens         int         `json:"max_tokens,omitempty"`
	MaxCompletionToks int         `json:"max_completion_tokens,omitempty"`
	Temperature       *float64    `json:"temperature,omitempty"`
	Stop              []string    `json:"stop,omitempty"`
	Stream            bool        `json:"stream"`
	StreamOptions     *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// toOpenAIMessages flattens neutral blocks into chat completion messages.
func toOpenAIMessages(system string, msgs []Message) ([]oaMessage, error) {
	out := make([]oaMessage, 0, len(msgs)+1)
	var sysParts []string
	if system != "" {
		sysParts = append(sysParts, system)
	}
	for _, m := range msgs {
		if m.Role == RoleSystem {
			if t := m.Text(); t != "" {
				sysParts = append(sysParts, t)
			}
		}
	}
	if len(sysParts) > 0 {
		out = append(out, oaMessage{Role: "system", Content: strings.Join(sysParts, "\n\n")})
	}

	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			continue
		case RoleUser:
			// Tool results become role:tool messages, other blocks become user text.
			var textParts []string
			for _, blk := range m.Content {
				switch blk.Type {
				case BlockText:
					if strings.TrimSpace(blk.Text) != "" {
						textParts = append(textParts, blk.Text)
					}
				case BlockToolResult:
					content := blk.Text
					if blk.IsError {
						content = "ERROR: " + content
					}
					out = append(out, oaMessage{Role: "tool", ToolCallID: blk.ToolUseID, Content: content})
				}
			}
			if len(textParts) > 0 {
				out = append(out, oaMessage{Role: "user", Content: strings.Join(textParts, "\n\n")})
			}
		case RoleAssistant:
			msg := oaMessage{Role: "assistant"}
			if t := m.Text(); strings.TrimSpace(t) != "" {
				msg.Content = t
			}
			if th := m.Thinking(); strings.TrimSpace(th) != "" {
				msg.ReasoningContent = th
			}
			for _, blk := range m.ToolUses() {
				args := "{}"
				if len(blk.Input) > 0 {
					args = string(blk.Input)
				}
				msg.ToolCalls = append(msg.ToolCalls, oaToolCall{
					ID:       blk.ID,
					Type:     "function",
					Function: oaFunction{Name: blk.Name, Arguments: args},
				})
			}
			if msg.Content == nil && len(msg.ToolCalls) == 0 {
				continue
			}
			out = append(out, msg)
		default:
			return nil, fmt.Errorf("openai: unsupported role %q", m.Role)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("openai: no messages to send")
	}
	return out, nil
}

// Stream implements Provider.
func (o *OpenAI) Stream(ctx context.Context, req *Request, onDelta StreamHandler) (*Response, error) {
	model := req.Model
	if model == "" {
		model = o.model
	}
	if model == "" {
		return nil, errors.New("openai: model is required")
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = o.maxTokens
	}

	msgs, err := toOpenAIMessages(req.System, req.Messages)
	if err != nil {
		return nil, err
	}

	includeUsage := true
	body := oaRequest{
		Model:       model,
		Messages:    msgs,
		Stream:      true,
		Temperature: req.Temperature,
		Stop:        req.StopSequences,
		StreamOptions: &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: includeUsage},
	}
	if o.supportsReasoning {
		body.MaxCompletionToks = maxTokens
		body.ReasoningEffort = "medium"
	} else {
		body.MaxTokens = maxTokens
	}
	if o.reasoningEffort != "" {
		body.ReasoningEffort = o.reasoningEffort
	}
	for _, t := range req.Tools {
		tool := oaTool{Type: "function"}
		tool.Function.Name = t.Name
		tool.Function.Description = t.Description
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tool.Function.Parameters = schema
		body.Tools = append(body.Tools, tool)
	}

	url := o.http.BaseURL + "/chat/completions"
	stream, err := o.http.PostStream(ctx, url, body, nil)
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	return o.consume(stream, onDelta)
}

type oaChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role             string       `json:"role"`
			Content          *string      `json:"content"`
			ReasoningContent *string      `json:"reasoning_content"`
			Reasoning        *string      `json:"reasoning"`
			ToolCalls        []oaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func (o *OpenAI) consume(stream *StreamReader, onDelta StreamHandler) (*Response, error) {
	var (
		text      strings.Builder
		thinking  strings.Builder
		usage     Usage
		model     string
		stop      StopReason
		toolCalls = map[int]*ContentBlock{}
		toolOrder []int
		toolArgs  = map[int]*strings.Builder{}
	)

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
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk oaChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil {
			return nil, fmt.Errorf("openai stream error: %s", chunk.Error.Message)
		}
		if chunk.Model != "" {
			model = chunk.Model
		}
		if chunk.Usage != nil {
			usage.InputTokens = chunk.Usage.PromptTokens
			usage.OutputTokens = chunk.Usage.CompletionTokens
		}
		for _, choice := range chunk.Choices {
			d := choice.Delta
			if d.Content != nil && *d.Content != "" {
				text.WriteString(*d.Content)
				if err := emit(Delta{Text: *d.Content}); err != nil {
					return nil, err
				}
			}
			reasoning := ""
			if d.ReasoningContent != nil {
				reasoning = *d.ReasoningContent
			} else if d.Reasoning != nil {
				reasoning = *d.Reasoning
			}
			if reasoning != "" {
				thinking.WriteString(reasoning)
				if err := emit(Delta{Thinking: reasoning}); err != nil {
					return nil, err
				}
			}
			for _, tc := range d.ToolCalls {
				idx := tc.Index
				blk, ok := toolCalls[idx]
				if !ok {
					blk = &ContentBlock{Type: BlockToolUse}
					toolCalls[idx] = blk
					toolOrder = append(toolOrder, idx)
					toolArgs[idx] = &strings.Builder{}
				}
				if tc.ID != "" {
					blk.ID = tc.ID
				}
				if tc.Function.Name != "" {
					blk.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					toolArgs[idx].WriteString(tc.Function.Arguments)
				}
			}
			if choice.FinishReason != nil {
				stop = mapOpenAIFinish(*choice.FinishReason)
			}
		}
	}

	resp := &Response{Usage: usage, Model: model, StopReason: stop}
	resp.Message.Role = RoleAssistant
	if thinking.Len() > 0 {
		resp.Message.Content = append(resp.Message.Content, ThinkingBlock(thinking.String()))
	}
	if text.Len() > 0 {
		resp.Message.Content = append(resp.Message.Content, TextBlock(text.String()))
	}
	for i, idx := range toolOrder {
		blk := toolCalls[idx]
		if blk.ID == "" {
			blk.ID = fmt.Sprintf("call_%d_%s", i, blk.Name)
		}
		args := strings.TrimSpace(toolArgs[idx].String())
		if args == "" {
			args = "{}"
		}
		blk.Input = json.RawMessage(args)
		resp.Message.Content = append(resp.Message.Content, *blk)
	}
	if resp.StopReason == "" {
		if resp.Message.HasToolUse() {
			resp.StopReason = StopToolUse
		} else {
			resp.StopReason = StopEndTurn
		}
	}
	if resp.Usage.Total() == 0 {
		resp.Usage.InputTokens = EstimateMessagesTokens(nil)
	}
	return resp, nil
}

func mapOpenAIFinish(s string) StopReason {
	switch s {
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxToken
	case "stop":
		return StopEndTurn
	default:
		return StopEndTurn
	}
}
