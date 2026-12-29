package versions

import (
	"encoding/json"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// OpVersion is the query by which nestbox version asks how the versions stand, and
// ToolVersion the tool that gives the same.
const (
	OpVersion   = "version_show"
	ToolVersion = "version_show"
)

// VersionArgs are its arguments.
type VersionArgs struct {
	// Check looks for new versions of both programs first and changes nothing.
	Check bool `json:"check,omitempty"`
}

func declareVersion(d *decl.Decl) {
	d.Op(decl.Op{Name: OpVersion, Kind: decl.Query, Args: VersionArgs{}, Reply: api.VersionForm{},
		Doc: "Show how the versions of nestbox and Claude Code stand; with check once new ones were looked for, of which none is fetched."})
	d.Tool(decl.Tool{Name: ToolVersion, Op: OpVersion, Command: "version", Confirm: decl.NoConfirm, Group: "version",
		Description: "Show the versions of nestbox and Claude Code: in use, available, the last check, a switch under way and the last one; " +
			"with check new ones are looked for first, and none is fetched.",
		Schema: json.RawMessage(`{"type":"object","properties":{"check":{"type":"boolean","description":"Look for new versions first; nothing is fetched or changed."}}}`)})
	d.Noun("version", "The versions of nestbox and Claude Code.")
	d.Command(decl.Command{Name: "version", JSON: api.VersionForm{}, Schema: 2, Brief: "show the versions of nestbox and Claude Code",
		Verbose: []string{"claude_code.missing", "nestbox.last_switch.asked_by", "nestbox.last_switch.stage", "nestbox.last_switch.code", "nestbox.last_switch.detail",
			"claude_code.last_switch.asked_by", "claude_code.last_switch.stage", "claude_code.last_switch.code", "claude_code.last_switch.detail"},
		Examples: []decl.Example{
			{Line: "nestbox version", Doc: "See the versions, as a bug report asks for them."},
			{Line: "nestbox version --check", Doc: "Look for new versions first."},
			{Line: "nestbox version --json", Doc: "Print them for a script."},
		},
		Flags:    []decl.Flag{{Name: "check", Doc: "look for new versions of both programs first; nothing is fetched or changed"}},
		Synopsis: "nestbox version [--check] [--json]",
		Kind:     decl.CommandQuery, Op: OpVersion, Group: "version",
		Render: func(reply json.RawMessage, out decl.Out) error { return textfmt.Version(reply, out, time.Local) },
		Help: "Show the versions of nestbox and Claude Code: the one in use, a newer one that is available, the last check, a switch " +
			"that is under way and how the last one went.",
		Details: "The first line is the version of the command itself. While nestbox does not run it is all there is, with the switch that " +
			"the host's record names.\n\n" +
			"With `--check` both programs are looked for on their release sites first, also with `update.claude` and `update.nestbox` set to off. " +
			"It counts as a check, a failed one too; nothing is downloaded, and `nestbox update run` updates."})
}

// version answers the query.
func (m *Module) version(c core.Core, call *core.Call) {
	var a VersionArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	answer := func() {
		r := api.VersionForm{Version: c.Version(), Words: []string{}, Nestbox: m.nestbox.Versions(), ClaudeCode: m.claude.Versions()}
		// What the version in use lacks is another module's part of the status.
		b, _ := json.Marshal(c.Status().Host["claude_code.missing"].Value)
		_ = json.Unmarshal(b, &r.ClaudeCode.Missing)
		if r.ClaudeCode.Missing == nil {
			r.ClaudeCode.Missing = []api.Missing{}
		}
		call.Reply(r)
	}
	if !a.Check {
		answer()
		return
	}
	call.Later()
	left := 2
	done := func() {
		if left--; left == 0 {
			answer()
		}
	}
	m.claude.Look(done)
	m.nestbox.Look(done)
}
