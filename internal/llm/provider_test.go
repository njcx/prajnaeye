package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestOpenAIStreamParsesTextAndToolCalls verifies chunk accumulation.
func TestOpenAIStreamParsesTextAndToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"model":"gpt-test","choices":[{"index":0,"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"lo"}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"comm"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"and\":\"ls\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAI("k", srv.URL, "gpt-test", 512)
	var streamed strings.Builder
	resp, err := p.Stream(context.Background(), &Request{
		Messages: []Message{UserText("hi")},
	}, func(d Delta) error {
		streamed.WriteString(d.Text)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if got := resp.Text(); got != "Hello" {
		t.Fatalf("text = %q, want Hello", got)
	}
	if streamed.String() != "Hello" {
		t.Fatalf("streamed deltas = %q", streamed.String())
	}
	if resp.StopReason != StopToolUse {
		t.Fatalf("stop = %q, want tool_use", resp.StopReason)
	}
	uses := resp.Message.ToolUses()
	if len(uses) != 1 {
		t.Fatalf("tool uses = %d, want 1", len(uses))
	}
	if uses[0].Name != "bash" {
		t.Fatalf("tool name = %q", uses[0].Name)
	}
	if string(uses[0].Input) != `{"command":"ls"}` {
		t.Fatalf("tool input = %s", uses[0].Input)
	}
	if resp.Usage.Total() != 18 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

// TestAnthropicStreamParsesBlocks verifies text, thinking and tool_use.
func TestAnthropicStreamParsesBlocks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "test-key" {
			t.Errorf("x-api-key = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-test\",\"usage\":{\"input_tokens\":9,\"output_tokens\":1}}}",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\"}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"pondering\"}}",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"" + "" + "\"}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"checking\"}}",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"read_file\"}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\\\"\"}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"main.go\\\"}\"}}",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":42}}",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}",
		}
		for _, e := range events {
			fmt.Fprint(w, e, "\n\n")
		}
	}))
	defer srv.Close()

	p := NewAnthropic("test-key", srv.URL, "claude-test", 1024)
	var thinking strings.Builder
	resp, err := p.Stream(context.Background(), &Request{
		Messages: []Message{UserText("check the file")},
	}, func(d Delta) error {
		thinking.WriteString(d.Thinking)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if got := resp.Message.Thinking(); got != "pondering" {
		t.Fatalf("thinking = %q", got)
	}
	if got := resp.Text(); got != "checking" {
		t.Fatalf("text = %q", got)
	}
	uses := resp.Message.ToolUses()
	if len(uses) != 1 || uses[0].Name != "read_file" {
		t.Fatalf("tool uses = %+v", uses)
	}
	if string(uses[0].Input) != `{"path":"main.go"}` {
		t.Fatalf("tool input = %s", uses[0].Input)
	}
	if resp.StopReason != StopToolUse {
		t.Fatalf("stop = %q", resp.StopReason)
	}
	if resp.Usage.InputTokens != 9 || resp.Usage.OutputTokens != 42 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

// TestOpenAIMessagesFlattenToolResults covers the neutral to OpenAI mapping.
func TestOpenAIMessagesFlattenToolResults(t *testing.T) {
	msgs := []Message{
		UserText("do it"),
		AssistantMessage(TextBlock("running"), ToolUseBlock("c1", "bash", []byte(`{"command":"ls"}`))),
		UserMessage(ToolResultBlock("c1", "file.txt", false), TextBlock("also this")),
	}
	out, err := toOpenAIMessages("be nice", msgs)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if out[0].Role != "system" {
		t.Fatalf("first role = %q", out[0].Role)
	}
	if len(out) != 5 {
		t.Fatalf("messages = %d, want 5: %+v", len(out), out)
	}
	if out[2].Role != "assistant" || len(out[2].ToolCalls) != 1 {
		t.Fatalf("assistant = %+v", out[2])
	}
	if out[3].Role != "tool" || out[3].ToolCallID != "c1" {
		t.Fatalf("tool result = %+v", out[3])
	}
}

// TestAnthropicMessagesPreserveThinking covers thinking signature echo.
func TestAnthropicMessagesPreserveThinking(t *testing.T) {
	th := ThinkingBlock("hmm")
	th.Signature = "sig"
	msgs := []Message{
		UserText("go"),
		AssistantMessage(th, ToolUseBlock("t1", "bash", nil)),
		UserMessage(ToolResultBlock("t1", "ok", false)),
	}
	out, err := toAnthropicMessages(msgs)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("messages = %d", len(out))
	}
	if out[1].Content[0].Type != "thinking" || out[1].Content[0].Signature != "sig" {
		t.Fatalf("thinking block = %+v", out[1].Content[0])
	}
	if out[2].Content[0].Type != "tool_result" || out[2].Content[0].ToolUseID != "t1" {
		t.Fatalf("tool result = %+v", out[2].Content[0])
	}
}
