package cli

import (
	"context"
	"fmt"
	"github.com/njcx/prajnaeye/internal/tools"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/njcx/prajnaeye/internal/app"
	"github.com/njcx/prajnaeye/internal/config"
)

// repl runs an interactive session until EOF or /exit.
func repl(ctx context.Context, a *app.App, r *Renderer, autoYes bool) int {
	banner(a)

	editor := NewLineEditor()
	ctx = tools.WithQuestionPrompt(ctx, questionPrompt(editor))

	for {
		line, err := editor.ReadLine("\033[1;35m›\033[0m ")
		if err != nil {
			fmt.Println()
			return 0
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		switch {
		case line == "/exit", line == "/quit", line == ":q":
			return 0
		case line == "/help", line == "/?":
			printHelp(a)
			continue
		case line == "/tools":
			fmt.Println(a.ToolsSummary())
			continue
		case line == "/tasks":
			fmt.Println(a.Todo.Summary())
			continue
		case line == "/memory":
			fmt.Println(a.MemorySummary())
			continue
		case line == "/skills":
			fmt.Println(a.SkillSummary())
			continue
		case line == "/clear":
			a.Agent.Reset()
			fmt.Println("conversation cleared")
			continue
		case line == "/usage":
			u := a.Agent.Usage()
			fmt.Printf("tokens: input=%d output=%d total=%d\n", u.InputTokens, u.OutputTokens, u.Total())
			continue
		case strings.HasPrefix(line, "/"):
			fmt.Printf("unknown command %q, try /help\n", line)
			continue
		}

		if _, err := a.Agent.Ask(ctx, line); err != nil {
			if ctx.Err() != nil {
				return 130
			}
			fmt.Fprintf(os.Stderr, "\033[31m%v\033[0m\n", err)
		}
		fmt.Println()
	}
}

func banner(a *app.App) {
	fmt.Printf("\033[1;35mprajnaeye\033[0m \033[2m%s\033[0m\n", a.Summary())
	fmt.Println("\033[2mtype /help for commands, /exit to quit\033[0m")
	fmt.Println()
}

func printHelp(a *app.App) {
	fmt.Print(`commands:
  /help      show this help
  /tools     list available tools
  /tasks     show current task progress
  /skills    list discovered skills
  /memory    list loaded AGENT.md files
  /usage     show token usage
  /clear     reset the conversation
  /exit      quit

`)
}

// configLoad loads config and normalises provider aliases.
func configLoad(path string) (*config.Config, error) {
	return config.Load(path)
}

// configProviderKind maps a CLI provider flag to a provider kind.
func configProviderKind(s string) config.ProviderKind {
	switch strings.ToLower(s) {
	case "anthropic", "claude":
		return config.ProviderAnthropic
	default:
		return config.ProviderOpenAI
	}
}

func questionPrompt(editor *LineEditor) tools.QuestionPrompt {
	return func(ctx context.Context, q tools.Question) ([]int, bool, error) {
		printable := func(s string) string {
			return strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return ' '
				}
				return r
			}, s)
		}
		fmt.Println(printable(q.Text))
		for i, option := range q.Options {
			fmt.Printf("  %d) %s\n", i+1, printable(option))
		}
		prompt := "Choose a number (or cancel): "
		if q.Mode == "multiple" {
			prompt = "Choose comma-separated numbers (or cancel): "
		}
		if q.Mode == "confirm" {
			prompt = "Confirm yes/no (or cancel): "
		}
		for {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			line, err := editor.ReadLine(prompt)
			if err != nil {
				return nil, true, nil
			}
			line = strings.ToLower(strings.TrimSpace(line))
			if line == "cancel" || line == "/cancel" {
				return nil, true, nil
			}
			if q.Mode == "confirm" {
				switch line {
				case "yes", "y":
					line = "1"
				case "no", "n":
					line = "2"
				}
			}
			parts := strings.Split(line, ",")
			if q.Mode != "multiple" && len(parts) > 1 {
				fmt.Println("Enter one choice.")
				continue
			}
			indices := make([]int, 0, len(parts))
			seen := map[int]bool{}
			for _, part := range parts {
				n, err := strconv.Atoi(strings.TrimSpace(part))
				if err != nil || n < 1 || n > len(q.Options) || seen[n] {
					break
				}
				seen[n] = true
				indices = append(indices, n-1)
			}
			if len(indices) == len(parts) {
				return indices, false, nil
			}
			fmt.Println("Enter valid, distinct choices or cancel.")
		}
	}
}
