package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// TodoStatus is the lifecycle state of a todo item.
type TodoStatus string

const (
	TodoPending    TodoStatus = "pending"
	TodoInProgress TodoStatus = "in_progress"
	TodoCompleted  TodoStatus = "completed"
)

// TodoItem is a single tracked task.
type TodoItem struct {
	Content string     `json:"content"`
	Status  TodoStatus `json:"status"`
}

// TodoTool maintains a task list the model can update while it works.
type TodoTool struct {
	mu    sync.Mutex
	items []TodoItem
}

// NewTodoTool creates an empty todo tool.
func NewTodoTool() *TodoTool { return &TodoTool{} }

// Name implements Tool.
func (t *TodoTool) Name() string { return "TodoWrite" }

// Description implements Tool.
func (t *TodoTool) Description() string {
	return "Replace the session task list. Use it for multi-step work: write the plan first, then flip items to " +
		"in_progress and completed as you go. Keep exactly one item in_progress at a time."
}

// Schema implements Tool.
func (t *TodoTool) Schema() map[string]any {
	s := NewSchema()
	s.schema["properties"].(map[string]any)["todos"] = map[string]any{
		"type":        "array",
		"description": "The complete updated task list.",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"content": map[string]any{"type": "string", "description": "Task description."},
				"status": map[string]any{
					"type":        "string",
					"description": "pending, in_progress or completed.",
					"enum":        []string{string(TodoPending), string(TodoInProgress), string(TodoCompleted)},
				},
			},
			"required": []string{"content", "status"},
		},
	}
	s.Require("todos")
	return s.Build()
}

type todoArgs struct {
	Todos []TodoItem `json:"todos"`
}

// Run implements Tool.
func (t *TodoTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args todoArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if args.Todos == nil {
		return ErrorResult("todos must be an array; use [] to clear it"), nil
	}
	active := 0
	for i, item := range args.Todos {
		if strings.TrimSpace(item.Content) == "" {
			return ErrorResult("task %d needs a description", i+1), nil
		}
		switch item.Status {
		case TodoPending, TodoCompleted:
		case TodoInProgress:
			active++
		default:
			return ErrorResult("task %d has an invalid status", i+1), nil
		}
	}
	if active > 1 {
		return ErrorResult("only one task may be in progress"), nil
	}
	t.mu.Lock()
	t.items = args.Todos
	items := make([]TodoItem, len(t.items))
	copy(items, t.items)
	t.mu.Unlock()

	return formatTasks(items, "Task list cleared."), nil
}

func formatTasks(items []TodoItem, empty string) Result {
	if len(items) == 0 {
		return Result{Output: empty, Display: "todo: 0/0 done"}
	}
	var b strings.Builder
	done := 0
	for _, it := range items {
		switch it.Status {
		case TodoCompleted:
			done++
			fmt.Fprintf(&b, "[x] %s\n", it.Content)
		case TodoInProgress:
			fmt.Fprintf(&b, "[-] %s\n", it.Content)
		default:
			fmt.Fprintf(&b, "[ ] %s\n", it.Content)
		}
	}
	return Result{
		Output:  strings.TrimRight(b.String(), "\n"),
		Display: fmt.Sprintf("todo: %d/%d done", done, len(items)),
	}
}

// Items returns a copy of the current list.
func (t *TodoTool) Items() []TodoItem {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]TodoItem, len(t.items))
	copy(out, t.items)
	return out
}

// Summary returns a formatted snapshot of the current task list.
func (t *TodoTool) Summary() string {
	if t == nil {
		return "task tracking is disabled"
	}
	return formatTasks(t.Items(), "No tasks.").Output
}

type TaskListTool struct{ todo *TodoTool }

func NewTaskListTool(todo *TodoTool) *TaskListTool { return &TaskListTool{todo: todo} }
func (*TaskListTool) Name() string                 { return "TaskList" }
func (*TaskListTool) Description() string {
	return "Read the current session task list and statuses without changing them."
}
func (*TaskListTool) Schema() map[string]any { return NewSchema().Build() }
func (t *TaskListTool) Run(context.Context, json.RawMessage) (Result, error) {
	return TextResult(t.todo.Summary()), nil
}
