package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FileTools bundles the workspace scoped filesystem tools.
type FileTools struct {
	// Root confines every path to this directory when set.
	Root string
	// MaxReadBytes caps how much a single read returns.
	MaxReadBytes int
}

// NewFileTools builds a filesystem tool set rooted at root.
func NewFileTools(root string) *FileTools {
	return &FileTools{Root: root, MaxReadBytes: 256 * 1024}
}

// Register adds every filesystem tool to the registry.
func (f *FileTools) Register(r *Registry) {
	r.RegisterAll(
		&readFileTool{ft: f},
		&writeFileTool{ft: f},
		&editFileTool{ft: f},
		&listDirTool{ft: f},
		&globTool{ft: f},
		&grepTool{ft: f},
	)
}

func (f *FileTools) resolve(p string) (string, error) {
	if p == "" {
		return "", errors.New("path is required")
	}
	p = strings.TrimSpace(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(f.rootOrCwd(), p)
	}
	p = filepath.Clean(p)
	if f.Root == "" {
		return p, nil
	}
	root, err := filepath.Abs(f.Root)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes workspace root %q", abs, root)
	}
	return abs, nil
}

func (f *FileTools) rootOrCwd() string {
	if f.Root != "" {
		return f.Root
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// ---- read_file ----

type readFileTool struct{ ft *FileTools }

func (t *readFileTool) Name() string { return "Read" }

func (t *readFileTool) Description() string {
	return "Read a UTF-8 text file from the workspace. Returns content with 1-based line numbers. " +
		"Use offset/limit to page through large files."
}

func (t *readFileTool) Schema() map[string]any {
	return NewSchema().
		Prop("file_path", "string", "File path, absolute or relative to the workspace root.").
		Prop("offset", "integer", "1-based first line to return. Defaults to 1.").
		Prop("limit", "integer", "Maximum number of lines to return. Defaults to 2000.").
		Require("file_path").Build()
}

type readFileArgs struct {
	Path   string `json:"file_path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t *readFileTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args readFileArgs
	if err := decodeFileArgs(raw, &args); err != nil {
		return Result{}, err
	}
	abs, err := t.ft.resolve(args.Path)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{}, err
	}
	if info.IsDir() {
		return Result{}, fmt.Errorf("%s is a directory; use list_dir instead", args.Path)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{}, err
	}
	truncatedBytes := false
	if t.ft.MaxReadBytes > 0 && len(data) > t.ft.MaxReadBytes {
		data = data[:t.ft.MaxReadBytes]
		truncatedBytes = true
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	offset := args.Offset
	if offset <= 0 {
		offset = 1
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 2000
	}
	start := offset - 1
	if start > len(lines) {
		start = len(lines)
	}
	end := start + limit
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	for i := start; i < end; i++ {
		fmt.Fprintf(&b, "%6d\t%s\n", i+1, lines[i])
	}
	out := b.String()
	if end < len(lines) {
		out += fmt.Sprintf("\n... %d more lines (total %d). Use offset=%d to continue.\n", len(lines)-end, len(lines), end+1)
	}
	if truncatedBytes {
		out += "\n... file truncated at the configured read limit.\n"
	}
	return Result{Output: out, Display: fmt.Sprintf("read %s (%d lines)", args.Path, end-start)}, nil
}

// ---- write_file ----

type writeFileTool struct{ ft *FileTools }

func (t *writeFileTool) Name() string { return "Write" }

func (t *writeFileTool) Description() string {
	return "Create or overwrite a file with the given content. Parent directories are created automatically."
}

func (t *writeFileTool) Schema() map[string]any {
	return NewSchema().
		Prop("file_path", "string", "File path, absolute or relative to the workspace root.").
		Prop("content", "string", "Complete file content to write.").
		Require("file_path", "content").Build()
}

type writeFileArgs struct {
	Path    string `json:"file_path"`
	Content string `json:"content"`
}

func (t *writeFileTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args writeFileArgs
	if err := decodeFileArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if err := RequireString("content", args.Content); err != nil && args.Content == "" {
		// an empty file is legal, so only the path is validated
	}
	abs, err := t.ft.resolve(args.Path)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return Result{}, err
	}
	existed := false
	if _, err := os.Stat(abs); err == nil {
		existed = true
	}
	if err := os.WriteFile(abs, []byte(args.Content), 0o644); err != nil {
		return Result{}, err
	}
	verb := "created"
	if existed {
		verb = "updated"
	}
	lines := strings.Count(args.Content, "\n")
	if !strings.HasSuffix(args.Content, "\n") && args.Content != "" {
		lines++
	}
	return Result{
		Output:  fmt.Sprintf("%s %s (%d lines, %d bytes)", verb, abs, lines, len(args.Content)),
		Display: fmt.Sprintf("write %s", args.Path),
	}, nil
}

// ---- edit_file ----

type editFileTool struct{ ft *FileTools }

func (t *editFileTool) Name() string { return "Edit" }

func (t *editFileTool) Description() string {
	return "Replace an exact string in a file. old_string must appear exactly once unless replace_all is true. " +
		"Whitespace and indentation must match the file byte for byte."
}

func (t *editFileTool) Schema() map[string]any {
	return NewSchema().
		Prop("file_path", "string", "File to edit.").
		Prop("old_string", "string", "Exact text to replace.").
		Prop("new_string", "string", "Replacement text.").
		Prop("replace_all", "boolean", "Replace every occurrence instead of requiring a unique match.").
		Require("file_path", "old_string", "new_string").Build()
}

type editFileArgs struct {
	Path       string `json:"file_path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

func (t *editFileTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args editFileArgs
	if err := decodeFileArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if err := RequireString("old_string", args.OldString); err != nil {
		return Result{}, err
	}
	abs, err := t.ft.resolve(args.Path)
	if err != nil {
		return Result{}, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{}, err
	}
	content := string(data)
	count := strings.Count(content, args.OldString)
	if count == 0 {
		return Result{}, fmt.Errorf("old_string not found in %s", args.Path)
	}
	if count > 1 && !args.ReplaceAll {
		return Result{}, fmt.Errorf("old_string matches %d locations in %s; add more context or set replace_all", count, args.Path)
	}
	var updated string
	if args.ReplaceAll {
		updated = strings.ReplaceAll(content, args.OldString, args.NewString)
	} else {
		updated = strings.Replace(content, args.OldString, args.NewString, 1)
	}
	if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
		return Result{}, err
	}
	replaced := count
	if !args.ReplaceAll {
		replaced = 1
	}
	return Result{
		Output:  fmt.Sprintf("applied %d replacement(s) in %s", replaced, abs),
		Display: fmt.Sprintf("edit %s", args.Path),
	}, nil
}

// decodeFileArgs accepts the old path key when file_path is absent.
func decodeFileArgs(raw json.RawMessage, dest any) error {
	var fields map[string]json.RawMessage
	if err := DecodeArgs(raw, &fields); err != nil {
		return err
	}
	if path, ok := fields["path"]; ok && fields["file_path"] == nil {
		fields["file_path"] = path
		raw, _ = json.Marshal(fields)
	}
	return DecodeArgs(raw, dest)
}
