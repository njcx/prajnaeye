package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ---- list_dir ----

type listDirTool struct{ ft *FileTools }

func (t *listDirTool) Name() string { return "list_dir" }

func (t *listDirTool) Description() string {
	return "List directory entries. Directories are suffixed with a slash. Hidden files are included."
}

func (t *listDirTool) Schema() map[string]any {
	return NewSchema().
		Prop("path", "string", "Directory path. Defaults to the workspace root.").
		Prop("depth", "integer", "Recursion depth, 1 means only direct children. Defaults to 1.").
		Build()
}

type listDirArgs struct {
	Path  string `json:"path"`
	Depth int    `json:"depth"`
}

func (t *listDirTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args listDirArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if args.Path == "" {
		args.Path = "."
	}
	if args.Depth <= 0 {
		args.Depth = 1
	}
	dir, err := t.ft.resolve(args.Path)
	if err != nil {
		return Result{}, err
	}
	var lines []string
	truncated := false
	var walk func(p, prefix string, depth int)
	walk = func(p, prefix string, depth int) {
		if depth > args.Depth || truncated {
			return
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			lines = append(lines, prefix+"[error] "+err.Error())
			return
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if len(lines) >= 1000 {
				truncated = true
				return
			}
			name := e.Name()
			if e.IsDir() {
				lines = append(lines, prefix+name+"/")
				walk(filepath.Join(p, name), prefix+name+"/", depth+1)
			} else {
				info, err := e.Info()
				size := int64(0)
				if err == nil {
					size = info.Size()
				}
				lines = append(lines, fmt.Sprintf("%s%s (%d bytes)", prefix, name, size))
			}
		}
	}
	walk(dir, "", 1)
	out := strings.Join(lines, "\n")
	if out == "" {
		out = "(empty directory)"
	}
	if truncated {
		out += "\n... listing truncated at 1000 entries"
	}
	return Result{Output: out, Display: fmt.Sprintf("list %s", args.Path)}, nil
}

// ---- glob ----

type globTool struct{ ft *FileTools }

func (t *globTool) Name() string { return "Glob" }

func (t *globTool) Description() string {
	return "Find files by glob pattern (** supported), sorted by modification time (newest first)."
}

func (t *globTool) Schema() map[string]any {
	return NewSchema().
		Prop("pattern", "string", "Glob pattern such as **/*.go or internal/**/*_test.go.").
		Prop("path", "string", "Directory to search from. Defaults to the workspace root.").
		Build()
}

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
}

type matchWithTime struct {
	path string
	mod  int64
}

func (t *globTool) Run(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args globArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Result{}, err
	}
	if err := RequireString("pattern", args.Pattern); err != nil {
		return Result{}, err
	}
	base := args.Path
	if base == "" {
		base = "."
	}
	root, err := t.ft.resolve(base)
	if err != nil {
		return Result{}, err
	}
	pattern := args.Pattern
	if filepath.IsAbs(pattern) {
		pattern, err = filepath.Rel(root, pattern)
		if err != nil {
			return Result{}, err
		}
	}

	var matches []matchWithTime
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" || name == ".idea" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		ok, err := matchGlob(pattern, rel)
		if err != nil {
			return err
		}
		if ok {
			info, err := d.Info()
			mod := int64(0)
			if err == nil {
				mod = info.ModTime().UnixNano()
			}
			matches = append(matches, matchWithTime{path: p, mod: mod})
		}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].mod > matches[j].mod })
	const limit = 500
	truncated := false
	if len(matches) > limit {
		matches = matches[:limit]
		truncated = true
	}
	lines := make([]string, 0, len(matches))
	for _, m := range matches {
		lines = append(lines, m.path)
	}
	out := strings.Join(lines, "\n")
	if out == "" {
		out = "no files matched " + args.Pattern
	}
	if truncated {
		out += fmt.Sprintf("\n... truncated at %d results", limit)
	}
	return Result{Output: out, Display: fmt.Sprintf("glob %s", args.Pattern)}, nil
}

// matchGlob supports ** across directories on top of filepath.Match.
func matchGlob(pattern, name string) (bool, error) {
	pattern = filepath.ToSlash(pattern)
	name = filepath.ToSlash(name)
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pat, name []string) (bool, error) {
	if len(pat) == 0 {
		return len(name) == 0, nil
	}
	if pat[0] == "**" {
		// ** matches zero or more path segments
		if ok, err := matchSegments(pat[1:], name); err != nil {
			return false, err
		} else if ok {
			return true, nil
		}
		if len(name) == 0 {
			return false, nil
		}
		return matchSegments(pat, name[1:])
	}
	if len(name) == 0 {
		return false, nil
	}
	ok, err := filepath.Match(pat[0], name[0])
	if err != nil || !ok {
		return false, err
	}
	return matchSegments(pat[1:], name[1:])
}
