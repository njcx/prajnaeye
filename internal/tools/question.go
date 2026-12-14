package tools

import (
	"context"
	"encoding/json"
	"strings"
)

type Question struct {
	Text    string   `json:"question"`
	Mode    string   `json:"mode"`
	Options []string `json:"options"`
}

// QuestionPrompt returns zero-based selections, or a cancellation.
type QuestionPrompt func(context.Context, Question) ([]int, bool, error)
type questionKey struct{}
type questionSession struct {
	prompt QuestionPrompt
	gate   chan struct{}
}

func WithQuestionPrompt(ctx context.Context, prompt QuestionPrompt) context.Context {
	return context.WithValue(ctx, questionKey{}, questionSession{prompt, make(chan struct{}, 1)})
}

type AskUserQuestionTool struct{}

func NewAskUserQuestionTool() *AskUserQuestionTool { return &AskUserQuestionTool{} }
func (*AskUserQuestionTool) Name() string          { return "AskUserQuestion" }
func (*AskUserQuestionTool) Description() string {
	return "Ask the user to select one or several options or confirm yes/no. Cancellation or unavailable input is not consent."
}
func (*AskUserQuestionTool) Schema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"question", "mode"}, "properties": map[string]any{
		"question": map[string]any{"type": "string"}, "mode": map[string]any{"type": "string", "enum": []string{"single", "multiple", "confirm"}},
		"options": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "At least two options for single/multiple choice; omit for confirmation."}}}
}
func (*AskUserQuestionTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var q Question
	if err := DecodeArgs(raw, &q); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(q.Text) == "" {
		return ErrorResult("question cannot be blank"), nil
	}
	switch q.Mode {
	case "confirm":
		if len(q.Options) != 0 {
			return ErrorResult("omit options for confirmation"), nil
		}
		q.Options = []string{"Yes", "No"}
	case "single", "multiple":
		if len(q.Options) < 2 {
			return ErrorResult("provide at least two options"), nil
		}
		seen := map[string]bool{}
		for i, o := range q.Options {
			o = strings.TrimSpace(o)
			if o == "" || seen[o] {
				return ErrorResult("options must be nonblank and distinct"), nil
			}
			seen[o] = true
			q.Options[i] = o
		}
	default:
		return ErrorResult("mode must be single, multiple, or confirm"), nil
	}
	session, ok := ctx.Value(questionKey{}).(questionSession)
	if !ok || session.prompt == nil {
		return ErrorResult("interactive input is unavailable; no answer was given"), nil
	}
	select {
	case session.gate <- struct{}{}:
		defer func() { <-session.gate }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	indices, cancelled, err := session.prompt(ctx, q)
	if err != nil {
		return Result{}, err
	}
	if cancelled {
		return Result{Output: `{"cancelled":true}`, Display: "question: cancelled"}, nil
	}
	if len(indices) == 0 || (q.Mode != "multiple" && len(indices) != 1) {
		return ErrorResult("invalid selection count"), nil
	}
	answers := make([]string, 0, len(indices))
	seen := map[int]bool{}
	for _, i := range indices {
		if i < 0 || i >= len(q.Options) || seen[i] {
			return ErrorResult("invalid selection"), nil
		}
		seen[i] = true
		answers = append(answers, q.Options[i])
	}
	output, err := json.Marshal(struct {
		Answers []string `json:"answers"`
	}{answers})
	if err != nil {
		return Result{}, err
	}
	return Result{Output: string(output), Display: "question: answered"}, nil
}
