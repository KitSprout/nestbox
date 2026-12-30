package plugin

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
)

// What the plugin is called, and the names Claude Code derives from it.
const (
	// pluginName is the manifest's name; Claude Code names a plugin loaded
	// through CLAUDE_CODE_PLUGIN_DIRS <name>@inline, and the service settings
	// file enables it by that name.
	pluginName = "nestbox"
	// serverName is the tool process's key in .mcp.json; Claude Code names
	// its tools mcp__plugin_<plugin>_<server>__<tool>.
	serverName = "nestbox"
	// confirmTool is the full name of the tool that confirms a change, and
	// confirmEvent what the hook program is run with before it (hook.ConfirmEvent).
	confirmTool  = "mcp__plugin_" + pluginName + "_" + serverName + "__" + coredecl.ToolConfirm
	confirmEvent = "ChangesConfirm"
	// waitEvent is what the hook program is run with to wait for something that is to begin
	// a turn (hook.WaitEvent).
	waitEvent = "Wait"
	// Shell is the executable every hook entry runs.
	Shell = hooktext.Shell
)

// Claude Code's limits on a hook entry, in seconds.
const (
	hookTimeoutSeconds             = int(api.HookTimeout / time.Second)
	hookTimeoutSessionStartSeconds = int(api.HookTimeoutSessionStart / time.Second)
	wakeTimeoutSeconds             = int(api.WakeTimeout / time.Second)
)

// Modes of what the plugin writes: the plugin folder holds only text Claude
// Code reads.
const fileMode = 0o600

// hookGroup is one group of hook entries the plugin registers: a Claude Code
// hook event, which is also the hook program's argument.
type hookGroup struct {
	Event   string
	Matcher string // "": every occurrence
	Run     string // what the hook program is run with; "": the event
	Async   bool   // Claude Code does not wait for it
	Rewake  bool   // it runs beside the session, which it wakes by its exit status 2
	Seconds int
}

// hookEvents are the hook events the plugin declares: those a module can
// ask to be told of. hookGroups says how each is registered.
var hookEvents = []decl.HookEvent{
	{Name: decl.HookSessionStart, Doc: "A session starts, or starts anew after it was resumed, cleared or compacted."},
	{Name: decl.HookUserPromptSubmit, Doc: "A prompt was given to the session, before its turn starts."},
	{Name: decl.HookStop, Doc: "A turn ended."},
	{Name: decl.HookStopFailure, Doc: "A turn ended with an error of the service behind Claude."},
	{Name: decl.HookInterrupt, Doc: "The user interrupted a turn."},
	{Name: decl.HookSubagentStart, Doc: "A subagent starts."},
	{Name: decl.HookSubagentStop, Doc: "A subagent ended."},
	{Name: decl.HookNotification, Doc: "A question or a permission request waits for the user, or was answered."},
	{Name: decl.HookPreToolUse, Doc: "A tool is about to run."},
	{Name: decl.HookPostToolUse, Doc: "The user answered a question that Claude asked with its tool."},
	{Name: decl.HookConfigChange, Doc: "One of Claude Code's settings files changed while the session ran."},
	{Name: decl.HookSessionEnd, Doc: "A session ended."},
}

// hookGroups are the always-on hook events. No group decides or blocks
// anything; one writes the text of a question that Claude Code asks
// anyway. The self-test event is not among them: only the warden runs it.
var hookGroups = []hookGroup{
	{Event: decl.HookSessionStart, Seconds: hookTimeoutSessionStartSeconds},
	{Event: decl.HookSessionStart, Run: waitEvent, Rewake: true, Seconds: wakeTimeoutSeconds},
	{Event: decl.HookUserPromptSubmit, Seconds: hookTimeoutSeconds},
	// Armed at each prompt too, that of a wake among them, so that the next one waits.
	{Event: decl.HookUserPromptSubmit, Run: waitEvent, Rewake: true, Seconds: wakeTimeoutSeconds},
	{Event: decl.HookStop, Seconds: hookTimeoutSeconds},
	{Event: decl.HookStopFailure, Seconds: hookTimeoutSeconds},
	{Event: decl.HookInterrupt, Seconds: hookTimeoutSeconds},
	{Event: decl.HookSubagentStart, Seconds: hookTimeoutSeconds},
	{Event: decl.HookSubagentStop, Seconds: hookTimeoutSeconds},
	{Event: decl.HookNotification, Matcher: "permission_prompt|elicitation_dialog", Seconds: hookTimeoutSeconds},
	{Event: decl.HookNotification, Matcher: "elicitation_complete|elicitation_response", Seconds: hookTimeoutSeconds},
	{Event: decl.HookPreToolUse, Matcher: "*", Async: true, Seconds: hookTimeoutSeconds},
	// Claude Code waits for this one, before the one tool whose question it writes.
	{Event: decl.HookPreToolUse, Matcher: confirmTool, Run: confirmEvent, Seconds: hookTimeoutSeconds},
	{Event: decl.HookPostToolUse, Matcher: question.Tool, Seconds: hookTimeoutSeconds},
	{Event: decl.HookConfigChange, Seconds: hookTimeoutSeconds},
	{Event: decl.HookSessionEnd, Seconds: hookTimeoutSeconds},
}

// HookEvents are the names of the hook events the plugin registers, once
// each, in the order they are written.
func HookEvents() []string {
	var out []string
	for _, g := range hookGroups {
		if len(out) == 0 || out[len(out)-1] != g.Event {
			out = append(out, g.Event)
		}
	}
	return out
}

// HookArgs are the arguments the shell gets for one event's entry.
func HookArgs(exe, event string) []string { return hooktext.EntryArgs(exe, event) }

// helpBody is the body of the help skill: what nestbox is, what can be done
// from a session and where changes are made. It is loaded only when the
// model uses the skill or the user runs /nestbox:help.
//
//go:embed files/help.md
var helpBody string

// The reference files beside the help skill: the events and the limits, as the
// program's declarations give them (the reference documents of the same names
// are the same text). The skill's body says when to read them; they cost
// nothing until they are read. They are written by the test of the reference
// documents, which also fails when they are out of date.
var (
	//go:embed files/events.md
	helpEvents []byte
	//go:embed files/limits.md
	helpLimits []byte
)

// helpDescription is the skill's fixed cost in every session: its
// one-line description.
const helpDescription = "Show what nestbox is, what can be done from this session and where changes are made."

type hookCommand struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Timeout int      `json:"timeout"`
	Async   bool     `json:"async,omitempty"`
	Rewake  bool     `json:"asyncRewake,omitempty"`
}

type hookEntry struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

// hooksPath is the plugin's file of hook entries, relative to its folder.
const hooksPath = "hooks/hooks.json"

// files is every file of the services' plugin, relative to its folder, with the
// content the executable exe of nestbox version gives it. The content depends
// on those two alone.
func files(exe, version string) (map[string][]byte, error) {
	out, err := toolFiles(exe, version, "nestbox's hooks and tool server; loaded only by services nestbox starts")
	if err != nil {
		return nil, err
	}
	hooks := map[string][]hookEntry{}
	for _, g := range hookGroups {
		args := HookArgs(exe, cmp.Or(g.Run, g.Event))
		if g.Rewake {
			args = hooktext.WaitArgs(exe, g.Run)
		}
		hooks[g.Event] = append(hooks[g.Event], hookEntry{Matcher: g.Matcher, Hooks: []hookCommand{{
			Type: "command", Command: Shell, Args: args, Timeout: g.Seconds, Async: g.Async, Rewake: g.Rewake}}})
	}
	return out, putJSON(out, hooksPath, map[string]any{"hooks": hooks})
}

// toolFiles is files without the hook entries: what the plugin of sessions
// opened by hand holds, described as description.
func toolFiles(exe, version, description string) (map[string][]byte, error) {
	if !filepath.IsAbs(exe) {
		return nil, fmt.Errorf("plugin: the executable %q is not an absolute path", exe)
	}
	if version == "" {
		return nil, errors.New("plugin: no version given")
	}
	type server struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	out := map[string][]byte{
		"skills/help/SKILL.md":  []byte("---\nname: help\ndescription: " + helpDescription + "\n---\n\n" + helpBody),
		"skills/help/events.md": helpEvents,
		"skills/help/limits.md": helpLimits,
	}
	return out, errors.Join(
		putJSON(out, ".claude-plugin/plugin.json", map[string]string{"name": pluginName, "version": version, "description": description}),
		putJSON(out, ".mcp.json", map[string]any{"mcpServers": map[string]server{serverName: {Command: exe, Args: []string{"mcp"}}}}))
}

// putJSON adds the file rel with doc as its content.
func putJSON(out map[string][]byte, rel string, doc any) error {
	b, err := indentJSON(doc)
	if err != nil {
		return fmt.Errorf("plugin: %s: %w", rel, err)
	}
	out[rel] = b
	return nil
}

// indentJSON writes v as indented JSON with a final newline, leaving <, > and
// & as they are.
func indentJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Write puts the plugin of the executable exe of nestbox version into dir,
// creating it. A file that already holds its content is left alone, so
// writing again changes nothing. The signature is what install needs.
func Write(dir, exe, version string) error {
	want, err := files(exe, version)
	if err != nil {
		return err
	}
	return writeFiles(dir, want)
}

func writeFiles(dir string, want map[string][]byte) error {
	for rel, content := range want {
		p := filepath.Join(dir, rel)
		if have, ok, err := fsx.ReadIfExists(p); err == nil && ok && bytes.Equal(have, content) {
			continue
		}
		if err := fsx.EnsureDir(filepath.Dir(p)); err != nil {
			return err
		}
		if err := fsx.WriteFile(p, content, fileMode); err != nil {
			return err
		}
	}
	return nil
}

// InPlace reports whether dir holds every file Write would write for exe and
// version, with that content.
func InPlace(dir, exe, version string) bool {
	want, err := files(exe, version)
	if err != nil {
		return false
	}
	for rel, content := range want {
		have, ok, err := fsx.ReadIfExists(filepath.Join(dir, rel))
		if err != nil || !ok || !bytes.Equal(have, content) {
			return false
		}
	}
	return true
}
