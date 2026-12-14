// Package llm defines a provider neutral chat abstraction used by the agent.
//
// Both OpenAI compatible chat completion endpoints and the Anthropic Messages
// API are adapted to the same Message/ContentBlock shape, so the agent loop
// never needs to care which vendor produced a response.
package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Role of a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleSystem    Role = "system"
)

// BlockType identifies a kind of content block.
type BlockType string

const (
	BlockText       BlockType = "text"
	BlockThinking   BlockType = "thinking"
	BlockToolUse    BlockType = "tool_use"
	BlockToolResult BlockType = "tool_result"
)

// ContentBlock is a provider neutral piece of message content.
type ContentBlock struct {
	Type BlockType `json:"type"`

	// Text is set for text and thinking blocks.
	Text string `json:"text,omitempty"`

	// Signature is the opaque reasoning signature returned by Anthropic
	// thinking blocks. It must be echoed back in multi-turn tool use.
	Signature string `json:"signature,omitempty"`

	// ID, Name and Input are set for tool_use blocks.
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`

	// ToolUseID and IsError are set for tool_result blocks.
	ToolUseID string `json:"tool_use_id,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// TextBlock builds a text block.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: BlockText, Text: text}
}

// ThinkingBlock builds a reasoning block.
func ThinkingBlock(text string) ContentBlock {
	return ContentBlock{Type: BlockThinking, Text: text}
}

// ToolUseBlock builds a tool invocation emitted by the model.
func ToolUseBlock(id, name string, input json.RawMessage) ContentBlock {
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	return ContentBlock{Type: BlockToolUse, ID: id, Name: name, Input: input}
}

// ToolResultBlock builds the result of a tool invocation.
func ToolResultBlock(toolUseID, content string, isError bool) ContentBlock {
	return ContentBlock{
		Type:      BlockToolResult,
		ToolUseID: toolUseID,
		Text:      content,
		IsError:   isError,
	}
}

// Message is one turn of the conversation.
type Message struct {
	Role    Role           `json:"role"`
	Content []ContentBlock `json:"content"`
}

// UserText builds a user message containing a single text block.
func UserText(text string) Message {
	return Message{Role: RoleUser, Content: []ContentBlock{TextBlock(text)}}
}

// AssistantText builds an assistant message containing a single text block.
func AssistantText(text string) Message {
	return Message{Role: RoleAssistant, Content: []ContentBlock{TextBlock(text)}}
}

// UserMessage builds a user message from blocks.
func UserMessage(blocks ...ContentBlock) Message {
	return Message{Role: RoleUser, Content: blocks}
}

// AssistantMessage builds an assistant message from blocks.
func AssistantMessage(blocks ...ContentBlock) Message {
	return Message{Role: RoleAssistant, Content: blocks}
}

// Text concatenates every text block of the message.
func (m Message) Text() string {
	var b strings.Builder
	for _, blk := range m.Content {
		switch blk.Type {
		case BlockText, BlockThinking:
			if blk.Type == BlockText {
				b.WriteString(blk.Text)
			}
		}
	}
	return b.String()
}

// Thinking concatenates every thinking block of the message.
func (m Message) Thinking() string {
	var b strings.Builder
	for _, blk := range m.Content {
		if blk.Type == BlockThinking {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

// ToolUses returns every tool_use block of the message.
func (m Message) ToolUses() []ContentBlock {
	var out []ContentBlock
	for _, blk := range m.Content {
		if blk.Type == BlockToolUse {
			out = append(out, blk)
		}
	}
	return out
}

// HasToolUse reports whether the message asks for at least one tool call.
func (m Message) HasToolUse() bool {
	for _, blk := range m.Content {
		if blk.Type == BlockToolUse {
			return true
		}
	}
	return false
}

// ToolResults returns every tool_result block of the message.
func (m Message) ToolResults() []ContentBlock {
	var out []ContentBlock
	for _, blk := range m.Content {
		if blk.Type == BlockToolResult {
			out = append(out, blk)
		}
	}
	return out
}

// Clone returns a deep copy of the message.
func (m Message) Clone() Message {
	cp := Message{Role: m.Role, Content: make([]ContentBlock, len(m.Content))}
	copy(cp.Content, m.Content)
	return cp
}

// String renders a short debug representation of the message.
func (m Message) String() string {
	parts := make([]string, 0, len(m.Content))
	for _, blk := range m.Content {
		switch blk.Type {
		case BlockText:
			parts = append(parts, "text")
		case BlockThinking:
			parts = append(parts, "thinking")
		case BlockToolUse:
			parts = append(parts, "tool_use:"+blk.Name)
		case BlockToolResult:
			parts = append(parts, "tool_result:"+blk.ToolUseID)
		}
	}
	return fmt.Sprintf("%s[%s]", m.Role, strings.Join(parts, ","))
}

// Usage reports token accounting for a single request.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// Total returns the total number of tokens.
func (u Usage) Total() int { return u.InputTokens + u.OutputTokens }

// Add accumulates another usage record.
func (u *Usage) Add(other Usage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
}

// StopReason explains why the model finished a turn.
type StopReason string

const (
	StopEndTurn  StopReason = "end_turn"
	StopToolUse  StopReason = "tool_use"
	StopMaxToken StopReason = "max_tokens"
)

// ToolDef describes a tool exposed to the model.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// Request is a single completion request.
type Request struct {
	Model         string
	System        string
	Messages      []Message
	Tools         []ToolDef
	MaxTokens     int
	Temperature   *float64
	StopSequences []string
	// ThinkingBudget, when > 0, enables extended thinking on providers that support it.
	ThinkingBudget int
}

// Response is the aggregated result of a streamed completion.
type Response struct {
	Message    Message
	StopReason StopReason
	Usage      Usage
	Model      string
}

// Text returns the concatenated text of the response message.
func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	return r.Message.Text()
}

// EstimateTokens is a cheap heuristic used for context budgeting.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	n := len(s) / 4
	if n < 1 {
		n = 1
	}
	return n
}

// EstimateMessagesTokens estimates the token footprint of a message list.
func EstimateMessagesTokens(msgs []Message) int {
	total := 0
	for _, m := range msgs {
		total += 4
		for _, blk := range m.Content {
			total += EstimateTokens(blk.Text)
			total += EstimateTokens(blk.Name)
			total += EstimateTokens(string(blk.Input))
		}
	}
	return total
}
