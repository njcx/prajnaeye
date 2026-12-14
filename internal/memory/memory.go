// Package memory implements layered project memory backed by AGENT.md style files.
//
// Lookup is hierarchical: a global file in the user config directory, then every
// AGENT.md from the filesystem root down to the workspace root. All discovered
// documents are concatenated into the system prompt, most specific last.
package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultFileNames are the memory filenames probed in every directory.
var DefaultFileNames = []string{"AGENT.md", "agent.md", "CLAUDE.md", "PRAJNAEYE.md"}

// Document is one discovered memory file.
type Document struct {
	Path    string
	Content string
	Scope   string
}

// Store loads and renders memory documents.
type Store struct {
	Root      string
	FileNames []string
	// IncludeGlobal controls whether ~/.config/prajnaeye/AGENT.md is loaded.
	IncludeGlobal bool
	// GlobalPath overrides the global memory file location.
	GlobalPath string
	// MaxBytes caps the rendered memory size, 0 means no cap.
	MaxBytes int
	// TokenBudget is used when MaxBytes is zero: bytes = budget * 4.
	TokenBudget int
}

// NewStore builds a memory store for the given workspace root.
func NewStore(root string) *Store {
	return &Store{
		Root:          root,
		FileNames:     DefaultFileNames,
		IncludeGlobal: true,
		TokenBudget:   6000,
	}
}

// Load discovers and reads every memory document.
func (s *Store) Load() ([]Document, error) {
	var docs []Document

	if s.IncludeGlobal {
		p := s.GlobalPath
		if p == "" {
			p = defaultGlobalPath()
		}
		if p != "" {
			if content, ok := readFirst(p); ok {
				docs = append(docs, Document{Path: p, Content: content, Scope: "global"})
			}
		}
	}

	root, err := filepath.Abs(s.Root)
	if err != nil {
		root = s.Root
	}

	// Collect every ancestor directory from the filesystem root down to the
	// workspace root so nested AGENT.md files are honoured.
	var dirs []string
	for d := root; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i]) < len(dirs[j]) })

	for _, dir := range dirs {
		for _, name := range s.FileNames {
			p := filepath.Join(dir, name)
			info, err := os.Stat(p)
			if err != nil || info.IsDir() {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			content := strings.TrimSpace(string(data))
			if content == "" {
				continue
			}
			scope := "project"
			if dir != root {
				scope = "ancestor"
			}
			docs = append(docs, Document{Path: p, Content: content, Scope: scope})
		}
	}

	// De-duplicate by real path, keeping the last (most specific) copy.
	seen := map[string]int{}
	uniq := make([]Document, 0, len(docs))
	for _, d := range docs {
		key := d.Path
		if resolved, err := filepath.EvalSymlinks(key); err == nil {
			key = resolved
		}
		if idx, ok := seen[key]; ok {
			uniq[idx] = d
			continue
		}
		seen[key] = len(uniq)
		uniq = append(uniq, d)
	}
	return uniq, nil
}

// Render produces the memory section injected into the system prompt.
func (s *Store) Render() (string, error) {
	docs, err := s.Load()
	if err != nil {
		return "", err
	}
	if len(docs) == 0 {
		return "", nil
	}
	limit := s.MaxBytes
	if limit <= 0 {
		budget := s.TokenBudget
		if budget <= 0 {
			budget = 6000
		}
		limit = budget * 4
	}
	var b strings.Builder
	total := 0
	for _, d := range docs {
		header := fmt.Sprintf("\n### %s (%s)\n\n", d.Path, d.Scope)
		body := d.Content
		if total+len(header)+len(body) > limit {
			remaining := limit - total - len(header)
			if remaining <= 0 {
				break
			}
			if remaining > len(body) {
				remaining = len(body)
			}
			body = body[:remaining] + "\n\n... truncated"
		}
		b.WriteString(header)
		b.WriteString(body)
		b.WriteString("\n")
		total += len(header) + len(body)
		if total >= limit {
			break
		}
	}
	if b.Len() == 0 {
		return "", nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func defaultGlobalPath() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "prajnaeye", "AGENT.md")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".prajnaeye", "AGENT.md")
	}
	return ""
}

func readFirst(p string) (string, bool) {
	data, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return "", false
	}
	return s, true
}
