package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/njcx/prajnaeye/internal/llm"
)

// ---- grep ----

type grepTool struct{ ft *FileTools }

func (t *grepTool) Name() string { return "Grep" }

func (t *grepTool) Description() string {
	return "Search file contents with a Go regular expression and return matching lines as path:line:text. " +
		"Use include to restrict the file set, for example *.go."
}

func (t *grepTool) Schema() map[string]any {
	return NewSchema().
		Prop("pattern", "string", "Go regular expression to search for.").
		Prop("path", "string", "File or directory to search. Defaults to the workspace root.").
		Prop("include", "string", "Optional glob filter applied to file names, e.g. *.go.").
		Prop("ignore_case", "boolean", "Case insensitive match.").
		Prop("max_results", "integer", "Maximum matching lines to return. Defaults to 200.").
		Prop("context_lines", "integer", "Lines of surrounding context to include. Defaults to 0.").
		Require("pattern").Build()
}

type grepArgs struct {
	Pattern      string `json:"pattern"`
	Path         string `json:"path"`
	Include      string `json:"include"`
	IgnoreCase   bool   `json:"ignore_case"`
	MaxResults   int    `json:"max_results"`
	ContextLines int    `json:"context_lines"`
}

func (t *grepTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args grepArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if err := RequireString("pattern", args.Pattern); err != nil {
		return Result{}, err
	}
	if args.MaxResults <= 0 {
		args.MaxResults = 200
	}
	expr := args.Pattern
	if args.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return Result{}, fmt.Errorf("invalid regexp: %w", err)
	}

	base := args.Path
	if base == "" {
		base = "."
	}
	root, err := t.ft.resolve(base)
	if err != nil {
		return Result{}, err
	}

	var files []string
	info, err := os.Stat(root)
	if err != nil {
		return Result{}, err
	}
	if info.IsDir() {
		err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "vendor", ".idea", "dist", "build":
					return filepath.SkipDir
				}
				return nil
			}
			if args.Include != "" {
				ok, err := filepath.Match(args.Include, filepath.Base(p))
				if err != nil || !ok {
					return nil
				}
			}
			if info, err := d.Info(); err == nil && info.Size() > 4*1024*1024 {
				return nil // skip very large files
			}
			files = append(files, p)
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	} else {
		files = append(files, root)
	}
	sort.Strings(files)

	var (
		out      strings.Builder
		hits     int
		fileHits int
	)
	for _, file := range files {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		default:
		}
		count, err := grepFile(&out, file, re, args, &hits)
		if err != nil || count == 0 {
			continue
		}
		fileHits++
		if hits >= args.MaxResults {
			break
		}
	}
	result := out.String()
	if result == "" {
		result = fmt.Sprintf("no matches for %q", args.Pattern)
	} else if hits >= args.MaxResults {
		result += fmt.Sprintf("\n... truncated at %d matching lines", args.MaxResults)
	}
	return Result{Output: result, Display: fmt.Sprintf("grep %s (%d hits in %d files)", args.Pattern, hits, fileHits)}, nil
}

func grepFile(out *strings.Builder, path string, re *regexp.Regexp, args grepArgs, hits *int) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	matched := map[int]bool{}
	for i, line := range lines {
		if re.MatchString(line) {
			for d := -args.ContextLines; d <= args.ContextLines; d++ {
				j := i + d
				if j >= 0 && j < len(lines) {
					matched[j] = true
				}
			}
		}
	}
	if len(matched) == 0 {
		return 0, nil
	}
	idx := make([]int, 0, len(matched))
	for i := range matched {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	count := 0
	last := -2
	for _, i := range idx {
		if *hits >= args.MaxResults {
			return count, nil
		}
		if last >= 0 && i != last+1 {
			out.WriteString("--\n")
		}
		marker := "-"
		if re.MatchString(lines[i]) {
			marker = ":"
			count++
			*hits++
		}
		fmt.Fprintf(out, "%s%s%d%s%s\n", path, marker, i+1, marker, lines[i])
		last = i
	}
	return count, nil
}

// ---- bash ----

// BashTool executes shell commands.
type BashTool struct {
	// Root is the working directory used when the model omits one.
	Root string
	// TimeoutSeconds caps a single command, 0 disables the cap.
	TimeoutSeconds int
	// OutputLimit caps captured bytes per stream.
	OutputLimit int
	// Enabled gates execution entirely; nil means enabled.
	Enabled *bool
	// Denied lists substrings that reject a command outright.
	Denied []string
}

// NewBashTool builds a bash tool rooted at root.
func NewBashTool(root string) *BashTool {
	enabled := true
	return &BashTool{
		Root:           root,
		TimeoutSeconds: 120,
		OutputLimit:    128 * 1024,
		Enabled:        &enabled,
		Denied:         []string{"rm -rf /", "mkfs", ":(){ :|:& };:"},
	}
}

// Name implements Tool.
func (b *BashTool) Name() string { return "Bash" }

// Description implements Tool.
func (b *BashTool) Description() string {
	return "Run a bash command in the workspace and return combined stdout/stderr plus the exit code. " +
		"Prefer dedicated file tools for reading and editing. Commands run non-interactively; never start long-running " +
		"foreground servers without backgrounding them."
}

// Schema implements Tool.
func (b *BashTool) Schema() map[string]any {
	return NewSchema().
		Prop("command", "string", "Bash command to execute.").
		Prop("cwd", "string", "Working directory, relative to the workspace root. Optional.").
		Prop("timeout_seconds", "integer", "Hard timeout for the command. Optional.").
		Require("command").Build()
}

type bashArgs struct {
	Command        string `json:"command"`
	Cwd            string `json:"cwd"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// Run implements Tool.
func (b *BashTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	return b.exec(ctx, raw)
}

func (b *BashTool) exec(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args bashArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if err := RequireString("command", args.Command); err != nil {
		return Result{}, err
	}
	if b.Enabled != nil && !*b.Enabled {
		return ErrorResult("bash tool is disabled by configuration"), nil
	}
	for _, d := range b.Denied {
		if d != "" && strings.Contains(args.Command, d) {
			return ErrorResult("command rejected: contains forbidden pattern %q", d), nil
		}
	}
	timeout := args.TimeoutSeconds
	if timeout <= 0 {
		timeout = b.TimeoutSeconds
	}
	runCtx, cancel := contextWithTimeout(ctx, timeout)
	defer cancel()

	return b.runCommand(runCtx, args.Command, b.resolveCwd(args.Cwd))
}

func (b *BashTool) resolveCwd(cwd string) string {
	if cwd != "" {
		if filepath.IsAbs(cwd) {
			return cwd
		}
		if b.Root != "" {
			return filepath.Join(b.Root, cwd)
		}
		return cwd
	}
	if b.Root != "" {
		return b.Root
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// ToolDef returns the llm definition for this tool.
func (b *BashTool) ToolDef() llm.ToolDef {
	schema, _ := json.Marshal(b.Schema())
	return llm.ToolDef{Name: b.Name(), Description: b.Description(), InputSchema: schema}
}
