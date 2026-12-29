package claude

import (
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// OpHere is the query nestbox claude opens Claude Code by.
const OpHere = "claude_here"

var keyRemoteControl = settings.Bool("claude.remote_control", true, decl.Host,
	settings.Confirm(decl.AtOnce),
	settings.Doc("Open Claude Code with Remote Control on when you run `nestbox claude`."),
	settings.Details("With it on, the session you open in the terminal is also in the Claude app. It says nothing about a "+
		"`claude` you run yourself; Claude Code's own setting `remoteControlAtStartup` does."),
	settings.Example("false", "Open sessions that stay in the terminal."))

// RemoteControl says whether nestbox claude opens with Remote Control on, for
// the command when the warden does not answer.
func RemoteControl(s *settings.Set) bool { return keyRemoteControl.Get(s) }

// HereArgs name the place nestbox claude was run in.
type HereArgs struct {
	Dir string `json:"dir"`
}

// HereReply is the listed folder that holds the place ("" when none does)
// and what nestbox claude opens there: the Claude Code version in use and
// its executable ("" when there is none), Claude Code's config folder when
// install set one, whether Remote Control is on, and the names of that
// version's own commands, none while they are not known.
type HereReply struct {
	Folder        string   `json:"folder"`
	Version       string   `json:"version"`
	Exe           string   `json:"exe"`
	ConfigDir     string   `json:"config_dir"`
	RemoteControl bool     `json:"remote_control"`
	Commands      []string `json:"commands,omitempty"`
}

// here answers with the version in use, during a rollout too: the one being
// tried has not proven itself yet.
func (m *Part) here(call *core.Call) {
	var a HereArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	lay := m.c.Layout()
	r := HereReply{Version: m.active, RemoteControl: keyRemoteControl.Get(m.c.Settings())}
	if m.active != "" {
		r.Exe = lay.ClaudeExe(m.active)
		if f, known := records.Capability(m.c, m.active, "command_names"); known {
			r.Commands = f.Detail
		}
	}
	if lay.ConfigDirFromEnv {
		r.ConfigDir = lay.ConfigDir
	}
	r.Folder = core.FolderAt(m.c, a.Dir)
	call.Reply(r)
}

var commandClaude = decl.Command{Name: "claude", Brief: "open Claude Code here", Group: "claude",
	Synopsis: "nestbox claude [<argument>...]", Kind: decl.CommandAction, PassArgs: true,
	Help: "Open Claude Code in the current folder, in the version nestbox verified and with Remote Control on. The " +
		"folder, or one above it, must be listed; nestbox add lists it.",
	Details: "Every argument goes to Claude Code as you type it, `--json` and `--plain` too. Only `--help` or `-h` as the first one " +
		"is nestbox's own; `nestbox claude -- --help` shows Claude Code's.\n\n" +
		"`claude.remote_control` turns Remote Control off for these sessions. It is also left out with `-p` and for Claude " +
		"Code's own commands, such as `mcp` and `doctor`.\n\n" +
		"`nestbox sessions` lists the session until you close it. It has nestbox's tools only while `plugin.by_hand` is on, and it does not keep the " +
		"folder's service from restarting.\n\n" +
		"When Claude Code closes it names the command that goes on with the conversation, `claude --resume <id>`. Where nestbox's " +
		"Claude Code is the only one, type `nestbox claude --resume <id>`.\n\n" +
		"While nestbox is not running the command still opens Claude Code, so you can use it to find out why.",
	Examples: []decl.Example{
		{Line: "nestbox claude", Doc: "Open Claude Code in the current folder."},
		{Line: "nestbox claude --continue", Doc: "Go on with the folder's latest conversation."},
		{Line: "nestbox claude mcp list", Doc: "Run one of Claude Code's own commands."},
	}}
