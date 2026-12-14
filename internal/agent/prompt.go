package agent

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/njcx/prajnaeye/internal/memory"
	"github.com/njcx/prajnaeye/internal/skills"
	"github.com/njcx/prajnaeye/internal/tools"
)

// DefaultSystemPrompt is the base persona used when none is configured.
const DefaultSystemPrompt = `You are {{name}}, a precise and pragmatic software engineering agent running in the user's terminal.

## Operating principles

- Solve the task end to end. Do not stop at a plan when you can execute it.
- Verify your work: run the build, the tests, or the command you changed.
- Prefer reading files before editing them, and follow the conventions already present in the repository.
- Keep changes minimal and scoped to the request. Never rewrite unrelated code.
- When you are unsure, investigate with tools instead of guessing.
- Never invent file contents, command output, or API behavior.

## Tool usage

- Use ` + "`Bash`" + ` for builds, tests, git and system inspection.
- Use ` + "`Read`" + `, ` + "`Write`" + ` and ` + "`Edit`" + ` for source changes; prefer ` + "`Edit`" + ` over a full rewrite.
- Use ` + "`Glob`" + ` and ` + "`Grep`" + ` to locate code instead of guessing paths.
- Use ` + "`TodoWrite`" + ` for tasks with more than three steps and keep the list current.
- Run independent tool calls in the same turn when possible.

## Response style

- Be concise and technical. Report what changed and how it was verified.
- Reference files as ` + "`path/to/file.go:42`" + `.
- Do not pad answers with restatements of the request.`

// PromptBuilder assembles the system prompt from its sources.
type PromptBuilder struct {
	Base      string
	Workspace string
	Memory    *memory.Store
	Skills    *skills.Library
	Registry  *tools.Registry
}

// Build renders the full system prompt.
func (p *PromptBuilder) Build(name string) string {
	base := p.Base
	if strings.TrimSpace(base) == "" {
		base = DefaultSystemPrompt
	}
	base = strings.ReplaceAll(base, "{{name}}", name)

	var b strings.Builder
	b.WriteString(strings.TrimSpace(base))
	b.WriteString("\n\n## Environment\n\n")
	fmt.Fprintf(&b, "- Working directory: %s\n", p.Workspace)
	fmt.Fprintf(&b, "- Platform: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "- Today: %s\n", time.Now().Format("2006-01-02"))
	if wd, err := os.Getwd(); err == nil && wd != p.Workspace {
		fmt.Fprintf(&b, "- Process working directory: %s\n", wd)
	}

	if p.Memory != nil {
		if memText, err := p.Memory.Render(); err == nil && memText != "" {
			b.WriteString("\n## Project memory (AGENT.md)\n\n")
			b.WriteString("These instructions come from AGENT.md files and take precedence over general defaults.\n")
			b.WriteString(memText)
			b.WriteString("\n")
		}
	}

	if p.Skills != nil {
		if idx := p.Skills.Index(); idx != "" {
			b.WriteString("\n## Skills\n\n")
			b.WriteString(idx)
			b.WriteString("\n")
		}
		if act := p.Skills.Render(); act != "" {
			b.WriteString("\n## Active skill instructions\n\n")
			b.WriteString(act)
			b.WriteString("\n")
		}
	}

	if p.Registry != nil {
		names := p.Registry.Names()
		if len(names) > 0 {
			b.WriteString("\n## Available tools\n\n")
			b.WriteString(strings.Join(names, ", "))
			b.WriteString("\n")
		}
	}

	return b.String()
}
