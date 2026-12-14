package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/njcx/prajnaeye/internal/tools"
)

// Tool exposes skill discovery and activation to the model.
type Tool struct {
	lib *Library
}

// NewTool builds the skill tool for a library.
func NewTool(lib *Library) *Tool { return &Tool{lib: lib} }

// Name implements tools.Tool.
func (t *Tool) Name() string { return "Skill" }

// Description implements tools.Tool.
func (t *Tool) Description() string {
	return "Inspect and activate skills. Actions: list, activate, deactivate, read. " +
		"Activating a skill injects its full instructions into the system prompt for the rest of the session."
}

// Schema implements tools.Tool.
func (t *Tool) Schema() map[string]any {
	return tools.NewSchema().
		PropEnum("action", "Operation to perform.", "list", "activate", "deactivate", "read").
		Prop("name", "string", "Skill name. Required for activate, deactivate and read.").
		Prop("skill", "string", "Skill name to activate.").Build()
}

type skillArgs struct {
	Skill  string `json:"skill"`
	Action string `json:"action"`
	Name   string `json:"name"`
}

// Run implements tools.Tool.
func (t *Tool) Run(ctx context.Context, raw json.RawMessage) (tools.Result, error) {
	var args skillArgs
	if err := tools.DecodeArgs(raw, &args); err != nil {
		return tools.Result{}, err
	}
	if args.Action == "" && args.Skill != "" {
		args.Action, args.Name = "activate", args.Skill
	}
	switch strings.ToLower(args.Action) {
	case "list", "":
		idx := t.lib.Index()
		if idx == "" {
			return tools.TextResult("No skills are installed. Look for SKILL.md files under .prajnaeye/skills or ~/.config/prajnaeye/skills."), nil
		}
		return tools.TextResult(idx), nil
	case "activate":
		if args.Name == "" {
			return tools.Result{}, fmt.Errorf("name is required for activate")
		}
		s, err := t.lib.Activate(args.Name)
		if err != nil {
			return tools.ErrorResult("%v", err), nil
		}
		return tools.Result{
			Output:  fmt.Sprintf("Skill %q is now active. Its instructions are appended to the system prompt.\n\n%s", s.Name, s.Body),
			Display: "activate skill " + s.Name,
		}, nil
	case "deactivate":
		t.lib.Deactivate(args.Name)
		return tools.TextResult(fmt.Sprintf("Skill %q deactivated.", args.Name)), nil
	case "read":
		s, ok := t.lib.Get(args.Name)
		if !ok {
			return tools.ErrorResult("unknown skill %q", args.Name), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n%s\n\n%s\n", s.Name, s.Description, s.Body)
		if len(s.Files) > 0 {
			fmt.Fprintf(&b, "\nBundled files: %s\n", strings.Join(s.Files, ", "))
		}
		return tools.TextResult(b.String()), nil
	default:
		return tools.ErrorResult("unknown action %q", args.Action), nil
	}
}
