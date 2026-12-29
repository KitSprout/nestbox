package view

import (
	"encoding/json"
	"slices"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// Answered is the answer of nestbox settings --json and of the tool that asks
// for it: what Shown holds, its values as JSON and without what only the
// screens use.
type Answered struct {
	Folder     *string        `json:"folder" doc:"the folder it is about: that of --folder, or of the session that asks; null for the answer about the whole host"`
	Nestbox    []Setting      `json:"nestbox" doc:"nestbox's own settings that apply there: for the host those it always shows and those that are set, with autostart, which is no setting; for one folder its own keys and those that are set; all of them with --verbose"`
	NoEffect   []NoEffect     `json:"no_effect" doc:"the settings whose value does not take effect"`
	Folders    []FolderValues `json:"folders" doc:"for the host, the main values in effect in the entry and each folder"`
	Warnings   []string       `json:"warnings" doc:"conditions to look at first, for a person: a file that cannot be read, a value that has no effect, a restart that waits, a permission rule for a nestbox tool that does not exist"`
	ClaudeCode *ClaudeCode    `json:"claude_code" doc:"for one folder, its Claude Code settings"`
}

// Setting is one of nestbox's settings.
type Setting struct {
	Key   string          `json:"key" doc:"the key"`
	Value json.RawMessage `json:"value" doc:"its value in effect, the default when no file sets it; null when it has none" is:"any or null"`
	Level string          `json:"level" doc:"where the value is from: default, host, folder, entry or rules; user for plugin.by_hand, which Claude Code's user settings hold; null for autostart, which the system service manager has" is:"text or null"`
}

// NoEffect is a setting whose value does not take effect.
type NoEffect struct {
	Key    string `json:"key" doc:"the key"`
	Reason string `json:"reason" doc:"why, as a sentence"`
}

// FolderValues are the main values in effect in a folder.
type FolderValues struct {
	Folder         string          `json:"folder" doc:"the folder's short name; entry for the entry"`
	PermissionMode string          `json:"permission_mode" doc:"the permission mode a new session starts in; one that a running session was switched to is not shown" is:"text or null"`
	Sandbox        string          `json:"sandbox" doc:"on or off" is:"text or null"`
	Model          string          `json:"model" doc:"the model set, if one is" is:"text or null"`
	Subscribe      json.RawMessage `json:"subscribe" doc:"its subscriptions, a list as folder.subscribe takes it"`
	Messaging      string          `json:"messaging" doc:"its messaging scope" is:"text or null"`
	Inbound        string          `json:"inbound" doc:"Claude Code's crossSessionInbound, if it is set" is:"text or null"`
	NotRead        []string        `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// ClaudeCode is what holds for Claude Code in one folder.
type ClaudeCode struct {
	Version     string         `json:"claude_version" doc:"the Claude Code version the folder's service runs; null when not known" is:"text or null"`
	Path        string         `json:"path" doc:"the folder's path"`
	Rows        []MainKey      `json:"rows" doc:"its main keys, nestbox's own for the folder included; with --verbose every one of these"`
	OtherKeys   int            `json:"other_keys" doc:"how many further keys some level sets"`
	DeniedTools []string       `json:"denied_tools" doc:"the nestbox tools a deny rule turns off there"`
	Notes       []string       `json:"notes" doc:"remarks for a person"`
	Restart     *Restart       `json:"restart" doc:"the restart that a change waits for; null when none does"`
	Effective   *InEffect      `json:"effective" doc:"with --effective, the settings in effect; else null"`
	Files       []SettingsFile `json:"files" doc:"the Claude Code settings files and what each sets"`
	Args        []string       `json:"args" doc:"the arguments nestbox starts the service with; those of the next start where a restart waits and its until_then is null"`
}

// MainKey is one of a folder's main keys.
type MainKey struct {
	Key     string          `json:"key" doc:"the key"`
	Value   json.RawMessage `json:"value" doc:"its value in effect; when no level sets it, what Claude Code then does, such as default or false; null for a list or an object, and when there is none" is:"any or null"`
	Count   *int            `json:"count" doc:"how many a list or an object holds; null for another value"`
	Levels  []string        `json:"levels" doc:"the levels it comes from, the highest first: user, shared, local, service or managed, or folder, entry or host for nestbox's own; empty for a default"`
	NotRead []string        `json:"not_read" doc:"value, when a settings file that could set it could not be read"`
}

// Restart is what waits for a folder's restart.
type Restart struct {
	WaitsFor   []string  `json:"waits_for" doc:"what it waits for, for a person"`
	NewOptions bool      `json:"new_start_options" doc:"whether it takes new start options"`
	UntilThen  *[]string `json:"until_then" doc:"the start options in use until then, beyond those nestbox always gives; null when they are not known"`
}

// SettingsFile is one Claude Code settings file.
type SettingsFile struct {
	Path     string  `json:"path" doc:"the file"`
	Level    string  `json:"level" doc:"its level: user, shared, local, service or managed"`
	State    string  `json:"state" doc:"read, absent, unknown when it could not be read, or why it was left out"`
	Settings []InKey `json:"settings" doc:"what it sets"`
}

// InKey is a key of a settings file.
type InKey struct {
	Key   string          `json:"key" doc:"the key path; permissions.deny, permissions.ask or permissions.allow for a rule"`
	Value json.RawMessage `json:"value" doc:"its value, as the file has it"`
}

// FromFile is a key in effect and the file it comes from.
type FromFile struct {
	InKey
	File string `json:"file" doc:"the file it comes from"`
}

// Rule is a permission rule in effect and the file it comes from.
type Rule struct {
	Value json.RawMessage `json:"value" doc:"the rule" is:"text"`
	File  string          `json:"file" doc:"the file it comes from"`
}

// InSandbox is the sandbox in effect.
type InSandbox struct {
	InEffect  *bool    `json:"in_effect" doc:"whether it is on"`
	Source    string   `json:"source" doc:"the file it comes from; null when none sets it" is:"text or null"`
	CanBypass *bool    `json:"can_bypass_confirmation" doc:"whether commands can edit nestbox's files"`
	NotRead   []string `json:"not_read" doc:"in_effect and can_bypass_confirmation, when the managed settings could not be read"`
}

// InEffect are the Claude Code settings in effect in a folder.
type InEffect struct {
	Settings    []FromFile `json:"settings" doc:"the keys"`
	Deny        []Rule     `json:"deny" doc:"the deny rules"`
	Ask         []Rule     `json:"ask" doc:"the ask rules"`
	Allow       []Rule     `json:"allow" doc:"the allow rules"`
	Mode        string     `json:"mode" doc:"the permission mode a new session starts in; one that a running session was switched to is not shown" is:"text or null"`
	ModeSource  string     `json:"mode_source" doc:"start_mode (nestbox's setting), settings (a Claude Code settings file) or claude_default" is:"text or null"`
	ModeFile    string     `json:"mode_file" doc:"the file it comes from, if one sets it" is:"text or null"`
	IgnoredMode string     `json:"ignored_mode" doc:"a mode that is set and has no effect, in words" is:"text or null"`
	UnreadFiles []string   `json:"unread_files" doc:"the files left out, since they cannot be read or are not valid JSON, managed settings among them"`
	Sandbox     InSandbox  `json:"sandbox" doc:"the sandbox in effect"`
	CheckedWith string     `json:"checked_with" doc:"the Claude Code version whose rules they were combined by"`
	NotRead     []string   `json:"not_read" doc:"mode, mode_source and mode_file, when a settings file that could set the mode could not be read"`
}

// CommandName is the command whose JSON is Answered.
const CommandName = "settings"

// VerboseFields are the fields of Answered that come only with --verbose.
var VerboseFields = []string{"claude_code.notes", "claude_code.files", "claude_code.args", "claude_code.restart.new_start_options",
	"claude_code.effective.checked_with", "claude_code.effective.sandbox.source", "claude_code.effective.sandbox.can_bypass_confirmation"}

// Answer makes the answer of the reply to a settings query. The host's own keys that
// nothing sets come only with verbose, but for those that the host's answer always has.
func Answer(reply json.RawMessage, verbose bool) (any, error) {
	var s Shown
	if err := json.Unmarshal(reply, &s); err != nil {
		return nil, err
	}
	host := s.Scope == decl.Host.String()
	a := Answered{Nestbox: []Setting{}, NoEffect: []NoEffect{}, Warnings: s.Warnings}
	for _, v := range s.Nestbox {
		if v.Note != "" {
			a.NoEffect = append(a.NoEffect, NoEffect{Key: v.Key, Reason: v.Note})
		}
		if !verbose && !v.Set && v.Scope == decl.Host.String() && !(host && slices.Contains(hostKeys, v.Key)) {
			continue
		}
		x := Setting{Key: v.Key, Value: noEmpty(settings.ValueJSON(v.Value)), Level: v.Level}
		switch {
		case v.Key == KeyAutostart:
			x.Level = ""
		case !v.Set:
			x.Level = "default"
		case x.Level == "":
			x.Level = v.Scope
		}
		a.Nestbox = append(a.Nestbox, x)
	}
	for _, f := range s.Folders {
		x := FolderValues{Folder: f.Folder, PermissionMode: f.PermissionMode, Sandbox: f.Sandbox, Model: f.Model, Subscribe: f.Subscribe,
			Messaging: f.Messaging, Inbound: f.Inbound, NotRead: f.Unread}
		for _, name := range f.Unread {
			*map[string]*string{"permission_mode": &x.PermissionMode, "sandbox": &x.Sandbox, "model": &x.Model, "inbound": &x.Inbound}[name] = ""
		}
		a.Folders = append(a.Folders, x)
	}
	if host {
		return a, nil
	}
	a.Folder = &s.Folder
	c := &ClaudeCode{Version: s.ClaudeVersion, Path: s.Path, OtherKeys: s.OtherKeys, DeniedTools: s.DeniedTools, Notes: s.Notes}
	for _, r := range s.Rows {
		k := MainKey{Key: r.Key, Value: noEmpty(r.JSON), Count: r.Count, Levels: r.Levels}
		if r.Value != "" && r.JSON == nil && r.Count == nil { // a text alone says what is not known
			k.NotRead = []string{"value"}
		}
		c.Rows = append(c.Rows, k)
	}
	if r := s.Running; r != nil {
		c.Args = r.Args
		if r.PendingRestart {
			c.Restart = &Restart{WaitsFor: r.Waiting, NewOptions: r.NewOptions, UntilThen: r.UntilRestart}
		}
	}
	for _, f := range s.Files {
		x := SettingsFile{Path: f.Path, Level: f.Level, State: f.State}
		for _, k := range f.Settings {
			x.Settings = append(x.Settings, InKey{Key: k.Path, Value: k.Value})
		}
		c.Files = append(c.Files, x)
	}
	if e := s.Effective; e != nil {
		c.Effective = inEffect(*e)
	}
	a.ClaudeCode = c
	return a, nil
}

// noEmpty is a value as JSON, nil for an empty text, which is none.
func noEmpty(v json.RawMessage) json.RawMessage {
	if string(v) == `""` {
		return nil
	}
	return v
}

func inEffect(e Effective) *InEffect {
	out := &InEffect{Mode: e.Mode, ModeSource: e.ModeSource, ModeFile: e.ModeFile, IgnoredMode: e.IgnoredMode,
		UnreadFiles: e.UnreadFiles, CheckedWith: e.CheckedWith,
		Sandbox: InSandbox{InEffect: &e.Sandbox.InEffect, Source: e.Sandbox.Source, CanBypass: &e.Sandbox.CanBypass}}
	if e.Sandbox.Unknown {
		out.Sandbox.InEffect, out.Sandbox.CanBypass, out.Sandbox.NotRead = nil, nil, []string{"in_effect", "can_bypass_confirmation"}
	}
	if e.ModeUnread {
		out.Mode, out.ModeSource, out.ModeFile, out.NotRead = "", "", "", []string{"mode", "mode_source", "mode_file"}
	}
	for _, k := range e.Settings {
		out.Settings = append(out.Settings, FromFile{InKey: InKey{Key: k.Path, Value: k.Value}, File: k.File})
	}
	rules := func(from []ShownSetting) (to []Rule) {
		for _, r := range from {
			to = append(to, Rule{Value: r.Value, File: r.File})
		}
		return to
	}
	out.Deny, out.Ask, out.Allow = rules(e.Deny), rules(e.Ask), rules(e.Allow)
	return out
}
