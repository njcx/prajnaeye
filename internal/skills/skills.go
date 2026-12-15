package skills

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Skill is a reusable capability described by a SKILL.md file.
type Skill struct {
	// Name uniquely identifies the skill.
	Name string
	// Description is shown to the model in the skill index.
	Description string
	// WhenToUse optionally documents trigger conditions.
	WhenToUse string
	// Body is the full skill instructions, injected on activation.
	Body string
	// Dir is the directory containing SKILL.md.
	Dir string
	// Path is the resolved SKILL.md location.
	Path string
	// Files lists sibling resources bundled with the skill.
	Files []string
	// Enabled gates activation.
	Enabled bool
}

var promptName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

var frontMatterRe = regexp.MustCompile(`(?s)^---\s*\n(.*?)\n---\s*\n?(.*)$`)

// LoadAll discovers skills beneath each root directory.
// A skill lives in <root>/<name>/SKILL.md or <root>/<name>.md.
func LoadAll(roots []string) ([]Skill, error) {
	var out []Skill
	seen := map[string]bool{}
	for _, root := range roots {
		if root == "" {
			continue
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			var path string
			if e.IsDir() {
				path = filepath.Join(root, e.Name(), "SKILL.md")
				if _, err := os.Stat(path); err != nil {
					continue
				}
			} else {
				if !strings.HasSuffix(e.Name(), ".md") || e.Name() == "README.md" {
					continue
				}
				path = filepath.Join(root, e.Name())
			}
			skill, err := loadSkill(path)
			if err != nil {
				continue
			}
			if seen[skill.Name] {
				continue
			}
			seen[skill.Name] = true
			out = append(out, *skill)
		}
	}
	return out, nil
}

func loadSkill(path string) (*Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := parseSkill(path, data)

	if entries, err := os.ReadDir(s.Dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || e.Name() == "SKILL.md" {
				continue
			}
			s.Files = append(s.Files, e.Name())
		}
	}
	return s, nil
}

// LoadPromptBodies reads only explicitly selected, regular skill files from a trusted root.
func LoadPromptBodies(root string, names []string) ([]string, error) {
	var bodies []string
	for _, name := range names {
		if !promptName.MatchString(name) {
			return nil, fmt.Errorf("invalid skill name %q", name)
		}
		dir := filepath.Join(root, name)
		path := filepath.Join(root, name+".md")
		if info, err := os.Lstat(dir); err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("invalid skill directory for %q", name)
			}
			path = filepath.Join(dir, "SKILL.md")
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cannot inspect skill %q", name)
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("skill %q must be a regular file", name)
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("cannot open skill %q", name)
		}
		const maxSize = 64 << 10
		data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
		f.Close()
		if err != nil || len(data) > maxSize {
			return nil, fmt.Errorf("cannot read skill %q or skill exceeds 64 KiB", name)
		}
		skill := parseSkill(path, data)
		if !skill.Enabled || skill.Body == "" {
			return nil, fmt.Errorf("skill %q is disabled or empty", name)
		}
		bodies = append(bodies, skill.Body)
	}
	return bodies, nil
}

func parseSkill(path string, data []byte) *Skill {
	content := string(data)

	s := &Skill{Path: path, Dir: filepath.Dir(path), Enabled: true}
	body := content
	if m := frontMatterRe.FindStringSubmatch(content); m != nil {
		meta := parseFrontMatter(m[1])
		body = m[2]
		if v := meta["name"]; v != "" {
			s.Name = v
		}
		s.Description = meta["description"]
		s.WhenToUse = meta["when_to_use"]
		if meta["when-to-use"] != "" && s.WhenToUse == "" {
			s.WhenToUse = meta["when-to-use"]
		}
		if v := meta["enabled"]; v == "false" || v == "no" || v == "0" {
			s.Enabled = false
		}
	}
	if s.Name == "" {
		base := filepath.Base(s.Dir)
		if base == "." || base == string(filepath.Separator) {
			base = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		s.Name = base
	}
	s.Body = strings.TrimSpace(body)

	return s
}

// parseFrontMatter reads a shallow YAML-ish block of key: value pairs.
// Multi-line values are supported via indented continuation lines.
func parseFrontMatter(raw string) map[string]string {
	out := map[string]string{}
	var key string
	var buf []string
	flush := func() {
		if key != "" {
			out[key] = strings.TrimSpace(strings.Join(buf, " "))
		}
		key = ""
		buf = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t") {
			if key != "" {
				buf = append(buf, trimmed)
			}
			continue
		}
		k, v, found := strings.Cut(trimmed, ":")
		if !found {
			continue
		}
		flush()
		key = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if v != "" {
			buf = []string{v}
		}
	}
	flush()
	return out
}

// Library holds loaded skills.
type Library struct {
	skills []Skill
	active map[string]bool
}

// NewLibrary builds a library from discovered skills.
func NewLibrary(skills []Skill) *Library {
	return &Library{skills: skills, active: map[string]bool{}}
}

// List returns all skills.
func (l *Library) List() []Skill { return l.skills }

// Get finds a skill by name.
func (l *Library) Get(name string) (Skill, bool) {
	for _, s := range l.skills {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return Skill{}, false
}

// Activate marks a skill as active and returns it.
func (l *Library) Activate(name string) (Skill, error) {
	s, ok := l.Get(name)
	if !ok {
		return Skill{}, fmt.Errorf("unknown skill %q", name)
	}
	if !s.Enabled {
		return Skill{}, fmt.Errorf("skill %q is disabled", name)
	}
	l.active[s.Name] = true
	return s, nil
}

// Deactivate removes a skill from the active set.
func (l *Library) Deactivate(name string) {
	delete(l.active, name)
}

// Active returns the active skills sorted by name.
func (l *Library) Active() []Skill {
	var out []Skill
	for _, s := range l.skills {
		if l.active[s.Name] {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Index renders the compact skill index injected into every system prompt.
func (l *Library) Index() string {
	if len(l.skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Available skills (call the `Skill` tool with the skill name to load one):\n")
	for _, s := range l.skills {
		if !s.Enabled {
			continue
		}
		desc := s.Description
		if desc == "" {
			desc = "(no description)"
		}
		fmt.Fprintf(&b, "- %s: %s\n", s.Name, desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Render produces the body of every active skill for prompt injection.
func (l *Library) Render() string {
	active := l.Active()
	if len(active) == 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range active {
		fmt.Fprintf(&b, "## Skill: %s\n\n%s\n\n", s.Name, s.Body)
		if len(s.Files) > 0 {
			fmt.Fprintf(&b, "Bundled files in %s: %s\n\n", s.Dir, strings.Join(s.Files, ", "))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
