package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/njcx/prajnaeye/internal/agent"
)

// Renderer prints agent events to a terminal.
type Renderer struct {
	Out          io.Writer
	ShowThinking bool
	ShowTools    bool
	Verbose      bool

	mu            sync.Mutex
	inText        bool
	inThinking    bool
	wroteThinking bool
}

// NewRenderer builds a renderer writing to w.
func NewRenderer(w io.Writer, showThinking, showTools bool) *Renderer {
	return &Renderer{Out: w, ShowThinking: showThinking, ShowTools: showTools}
}

// Event implements agent.Observer.
func (r *Renderer) Event(ev agent.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch ev.Kind {
	case agent.EventThinking:
		if !r.ShowThinking || ev.Text == "" {
			return
		}
		r.closeText()
		if !r.inThinking {
			fmt.Fprint(r.Out, "\n\033[2m")
			r.inThinking = true
		}
		fmt.Fprint(r.Out, strings.ReplaceAll(ev.Text, "\n", "\n  "))

	case agent.EventText:
		if ev.Text == "" {
			return
		}
		r.closeThinking()
		r.inText = true
		fmt.Fprint(r.Out, ev.Text)

	case agent.EventToolStart:
		r.closeThinking()
		r.closeText()
		if !r.ShowTools {
			return
		}
		fmt.Fprintf(r.Out, "\n\033[36m⚙ %s\033[0m", ev.ToolName)
		if summary := summarizeArgs(ev.Args, r.Verbose); summary != "" {
			fmt.Fprintf(r.Out, " \033[2m%s\033[0m", summary)
		}
		fmt.Fprint(r.Out, "\n")

	case agent.EventToolResult:
		if !r.ShowTools || ev.Result == nil {
			return
		}
		status := "\033[32m✓\033[0m"
		if ev.Result.IsError {
			status = "\033[31m✗\033[0m"
		}
		display := ev.Result.Display
		if display == "" {
			display = firstLine(ev.Result.Output, 120)
		}
		fmt.Fprintf(r.Out, "  %s %s \033[2m%s\033[0m\n", status, display, ev.Text)
		if r.Verbose && ev.Result.IsError {
			fmt.Fprintf(r.Out, "\033[2m%s\033[0m\n", indent(ev.Result.Output, "    "))
		}

	case agent.EventCompact:
		r.closeThinking()
		r.closeText()
		fmt.Fprintf(r.Out, "\n\033[33m⚡ %s\033[0m\n", ev.Text)

	case agent.EventNotice:
		r.closeThinking()
		r.closeText()
		fmt.Fprintf(r.Out, "\n\033[33m%s\033[0m\n", ev.Text)

	case agent.EventError:
		r.closeThinking()
		r.closeText()
		fmt.Fprintf(r.Out, "\n\033[31merror: %s\033[0m\n", ev.Text)

	case agent.EventTurnEnd:
		r.closeThinking()
		r.closeText()
		if r.Verbose && ev.Usage != nil {
			fmt.Fprintf(r.Out, "\n\033[2m[tokens in=%d out=%d]\033[0m\n", ev.Usage.InputTokens, ev.Usage.OutputTokens)
		} else {
			fmt.Fprint(r.Out, "\n")
		}
	}
}

func (r *Renderer) closeText() {
	if r.inText {
		fmt.Fprint(r.Out, "\n")
		r.inText = false
	}
}

func (r *Renderer) closeThinking() {
	if r.inThinking {
		fmt.Fprint(r.Out, "\033[0m\n")
		r.inThinking = false
	}
}

// summarizeArgs renders a one line preview of tool arguments.
func summarizeArgs(raw json.RawMessage, verbose bool) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		s := string(raw)
		if len(s) > 100 {
			s = s[:100] + "..."
		}
		return s
	}
	preferred := []string{"command", "path", "pattern", "name", "action", "content", "todos"}
	for _, key := range preferred {
		v, ok := m[key]
		if !ok {
			continue
		}
		s := fmt.Sprint(v)
		s = strings.ReplaceAll(s, "\n", " ⏎ ")
		limit := 100
		if verbose {
			limit = 400
		}
		if len(s) > limit {
			s = s[:limit] + "..."
		}
		if key == "content" || key == "todos" {
			return fmt.Sprintf("(%s)", key)
		}
		return s
	}
	if verbose {
		if encoded, err := json.Marshal(m); err == nil {
			s := string(encoded)
			if len(s) > 400 {
				s = s[:400] + "..."
			}
			return s
		}
	}
	return ""
}

func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}
