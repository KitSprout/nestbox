package view

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
)

// Display headings of the Claude Code settings; a key nestbox does not know is
// under "other". The plan of a change words itself by "sandbox" and "other".
const (
	headingMode     = "mode"
	HeadingSandbox  = "sandbox"
	headingRules    = "permission rules"
	headingCross    = "cross-session"
	headingModels   = "models"
	headingPlugins  = "plugins, MCP and hooks"
	headingConnect  = "connectors"
	headingEnv      = "environment"
	HeadingOther    = "other"
	toolPrefix      = "mcp__plugin_nestbox_nestbox"
	noTemporaryMode = "A mode a running session was switched to is not shown; this is the mode a new session starts in."
)

var headingOrder = []string{headingMode, HeadingSandbox, headingRules, headingCross, headingModels, headingPlugins,
	headingConnect, headingEnv, HeadingOther}

// HeadingOf is the display heading of a Claude Code key path.
func HeadingOf(path string) string {
	first, _, _ := strings.Cut(path, ".")
	switch {
	case path == "permissions.defaultMode" || path == "permissions.disableBypassPermissionsMode":
		return headingMode
	case first == "sandbox":
		return HeadingSandbox
	case first == "permissions":
		return headingRules
	case first == "crossSessionInbound" || first == "isolatePeerMachines":
		return headingCross
	case first == "model" || first == "effortLevel" || first == "modelSettings" || first == "availableModels" ||
		first == "enforceAvailableModels":
		return headingModels
	case first == "enabledPlugins" || first == "extraKnownMarketplaces" || first == "mcpServers" ||
		first == "enableAllProjectMcpServers" || first == "enabledMcpjsonServers" ||
		first == "disabledMcpjsonServers" || first == "hooks" || first == "disableAllHooks":
		return headingPlugins
	case first == "disableClaudeAiConnectors":
		return headingConnect
	case first == "env":
		return headingEnv
	}
	return HeadingOther
}

// Shown is the reply to the settings query, which the screens are made from;
// Answered is what its JSON gives.
type Shown struct {
	// Scope is "host" for the settings query with no folder named: the
	// host's nestbox settings alone.
	Scope         string         `json:"scope,omitempty"`
	Folder        string         `json:"folder"`
	Verbose       bool           `json:"verbose,omitempty"` // the text is to list every key
	Nestbox       []NestboxValue `json:"nestbox"`
	ClaudeVersion string         `json:"claude_version,omitempty"`
	Running       *Running       `json:"running,omitempty"`
	Files         []FileSettings `json:"files,omitempty"`
	Effective     *Effective     `json:"effective,omitempty"`
	Notes         []string       `json:"notes,omitempty"`
	// Folders are the overview's rows, with no folder named.
	Folders []FolderRow `json:"folders,omitempty"`
	// Path is the folder's path, for the first line of its screen.
	Path string `json:"path,omitempty"`
	// Rows are a folder's keys as its screen shows them; Warnings the
	// conditions it states first; DeniedTools the nestbox tools a deny
	// rule turns off there.
	Rows []KeyRow `json:"rows,omitempty"`
	// OtherKeys counts the keys set at some level that the screen does not
	// show, being of no kind it is for.
	OtherKeys   int      `json:"other_keys,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	DeniedTools []string `json:"denied_tools,omitempty"`
}

// NestboxValue is one of nestbox's settings as it applies to the folder.
type NestboxValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Set   bool   `json:"set"` // written in a file, not the default
	// Scope is the key's scope: host, folder, entry or rules.
	Scope string `json:"scope,omitempty"`
	// Level is where the value is written: default for none of the files.
	Level string `json:"level,omitempty"`
	// Default is what counts where no file writes it.
	Default string `json:"default,omitempty"`
	// Note says why the value does not take effect; "" when it does.
	Note string `json:"note,omitempty"`
	// Command is what changes a value that is no setting of nestbox's files.
	Command string `json:"command,omitempty"`
}

// Running is what the running service uses beside what the list says.
type Running struct {
	Args           []string `json:"args,omitempty"`
	PendingRestart bool     `json:"pending_restart"`
	Waiting        []string `json:"waiting,omitempty"`
	// NewOptions: the restart that waits takes new start options.
	NewOptions bool `json:"new_start_options,omitempty"`
	// UntilRestart are the start options the service runs with now, until a restart that
	// waits (beyond those nestbox always gives), when they are known.
	UntilRestart *[]string `json:"until_restart,omitempty"`
}

// FileSettings is one Claude Code settings file and what it sets.
type FileSettings struct {
	Path     string         `json:"path"`
	Level    string         `json:"level"`
	State    string         `json:"state"`
	Settings []ShownSetting `json:"settings,omitempty"`
}

// ShownSetting is one key or rule of a file, with its display heading.
type ShownSetting struct {
	Heading string          `json:"heading"`
	Path    string          `json:"key"`
	Value   json.RawMessage `json:"value"`
	File    string          `json:"file,omitempty"`
}

// Effective is the settings in effect for the folder.
type Effective struct {
	Settings      []ShownSetting `json:"settings"`
	Deny          []ShownSetting `json:"deny"`
	Ask           []ShownSetting `json:"ask"`
	Allow         []ShownSetting `json:"allow"`
	Mode          string         `json:"mode"`
	ModeSource    string         `json:"mode_source"`
	ModeFile      string         `json:"mode_file,omitempty"`
	IgnoredMode   string         `json:"ignored_mode,omitempty"`
	ManagedLevel  string         `json:"managed_level"`
	UnreadFiles   []string       `json:"unread_files,omitempty"`
	TemporaryNote string         `json:"temporary_mode_note"`
	Sandbox       SandboxShown   `json:"sandbox"`
	// ModeUnread says a level that could set the mode could not be read.
	ModeUnread bool `json:"mode_unread,omitempty"`
	// CheckedWith is the Claude Code version whose rules combined them.
	CheckedWith string `json:"checked_with,omitempty"`
}

// SandboxShown is the sandbox in effect and the bypass mark.
type SandboxShown struct {
	InEffect  bool   `json:"in_effect"`
	Source    string `json:"source,omitempty"`
	CanBypass bool   `json:"can_bypass_confirmation"`
	Unknown   bool   `json:"unknown,omitempty"`
}

// SandboxOf is the sandbox in effect among settings.
func SandboxOf(e ccsettings.Effective) SandboxShown {
	st := ccsettings.Sandbox(e)
	return SandboxShown{InEffect: st.InEffect, Source: st.Source, CanBypass: st.CanBypass, Unknown: st.Unknown}
}

// SandboxLabel begins what SandboxLine says.
const SandboxLabel = "Sandbox: "

// SandboxLine says in words what the sandbox in effect is.
func SandboxLine(s SandboxShown) string {
	switch {
	case s.Unknown:
		return SandboxLabel + "unknown (managed settings cannot be read)."
	case s.InEffect:
		return SandboxLabel + "on, from " + s.Source + "."
	case s.CanBypass:
		return SandboxLabel + "off, and no rule denies the command tool: commands can edit nestbox's files."
	}
	return SandboxLabel + "off; a rule denies the command tool."
}

func levelState(s ccsettings.LevelState) string {
	switch s {
	case ccsettings.LevelAbsent:
		return "absent"
	case ccsettings.LevelRead:
		return "read"
	case ccsettings.LevelUnparsable:
		return "not valid JSON, left out"
	}
	return "unknown"
}

// Show answers the settings query, read from the files at the request.
func (rd *Reader) Show(call *core.Call) {
	var a ShowArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	short := a.Folder
	host := short == "" && !a.Effective
	if short == "" {
		short = core.EntryFolder
	}
	reply := func(out Shown, err error) {
		if err != nil {
			call.FailErr(err)
			return
		}
		out.Verbose = a.Verbose
		call.Reply(out)
	}
	if !host {
		reply(rd.shown(short, a))
		return
	}
	call.Later()
	core.WithBoot(rd.c, func(starts string) { reply(rd.overview(starts)) })
}

// KeyAutostart is the row of the start at boot, which is no setting: the system service
// manager has it, and the command changes it.
const (
	KeyAutostart     = "autostart"
	commandAutostart = "nestbox autostart"
)

// overview is the settings query with no folder named: the host's
// nestbox settings, those it always shows first, and a row of values in effect per
// folder. starts says whether nestbox starts with the host.
func (rd *Reader) overview(starts string) (Shown, error) {
	out := Shown{Scope: "host", Folder: core.EntryFolder}
	set := rd.c.Settings()
	for _, d := range rd.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Reserved() != "" || k.Scope() != decl.Host {
				continue
			}
			v := rd.nestboxValue(k, set, "")
			v.Note = rd.noteOf(k.Name())
			out.Nestbox = append(out.Nestbox, v)
		}
	}
	out.Nestbox = append(out.Nestbox, NestboxValue{Key: KeyAutostart, Value: settings.Quoted(starts), Set: true, Command: commandAutostart})
	always := append(slices.Clone(hostKeys), KeyAutostart)
	place := func(v NestboxValue) int {
		if i := slices.Index(always, v.Key); i >= 0 {
			return i
		}
		return len(always)
	}
	slices.SortFunc(out.Nestbox, func(x, y NestboxValue) int {
		return cmp.Or(place(x)-place(y), strings.Compare(x.Key, y.Key))
	})
	rows, files, err := rd.folderRows()
	if err != nil {
		return out, err
	}
	out.Folders = rows
	if _, err := ccsettings.ReadHandPlugin(rd.c.Layout().UserSettings()); err != nil {
		out.Warnings = append(out.Warnings, values.Home(rd.c.Layout().UserSettings())+" cannot be read, so whether "+values.KeyByHand+" is on is not known")
	}
	out.Warnings = append(out.Warnings, rd.rulesWithoutTool(files)...)
	return out, nil
}

// nestboxValue is a key's value, for a folder key that of the folder short.
func (rd *Reader) nestboxValue(k decl.Key, set *settings.Set, short string) NestboxValue {
	v := NestboxValue{Key: k.Name(), Value: values.Text(k, set, short), Scope: k.Scope().String(), Default: k.Default()}
	if k.Name() == values.KeyByHand { // its value is Claude Code's
		switch h, err := ccsettings.ReadHandPlugin(rd.c.Layout().UserSettings()); {
		case err != nil:
			v.Value, v.Set, v.Level = settings.Quoted(unknownWord), true, ccsettings.User.String()
		case h.Plugin.Present:
			v.Value, v.Set, v.Level = settings.Quoted(values.ByHand(h)), true, ccsettings.User.String()
		}
		return v
	}
	if at := writtenAt(k, set, short); at != nil {
		v.Set, v.Level = true, at[0]
	}
	return v
}

// noteOf says why a host key's value does not take effect, from the status
// the owning module gives: nestbox's own update mode on a build without a
// release key, which does not check for updates.
func (rd *Reader) noteOf(key string) string {
	if key != "update.nestbox" {
		return ""
	}
	v, ok := rd.c.Status().Host["nestbox_update"].Value.(map[string]any)
	if ok && v["last_outcome"] == "no_key" {
		return "not in effect: this build has no release key"
	}
	return ""
}

func (rd *Reader) shown(short string, a ShowArgs) (Shown, error) {
	path, ok := values.FolderPath(rd.c, short)
	if !ok {
		return Shown{}, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("There is no listed folder %s.", short)}
	}
	set := rd.c.Settings()
	out := Shown{Folder: short, ClaudeVersion: rd.c.Facts().ClaudeVersion(ipc.Folder(short))}
	for _, d := range rd.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Reserved() != "" {
				continue
			}
			in := ""
			switch {
			case k.Scope() == decl.Folder && short != core.EntryFolder:
				in = short
			case k.Scope() == decl.Entry && short == core.EntryFolder, k.Scope() == decl.Host:
			default:
				continue
			}
			out.Nestbox = append(out.Nestbox, rd.nestboxValue(k, set, in))
		}
	}
	slices.SortFunc(out.Nestbox, func(x, y NestboxValue) int { return strings.Compare(x.Key, y.Key) })
	out.Running = rd.running(short)
	files, err := rd.loc.Files(path)
	if err != nil {
		return out, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: rd.c.Layout().ServiceSettings(ipc.Folder(short).Parts())}
	startMode := values.StartMode(rd.c, set, short)
	contents := ccsettings.ReadAll(files)
	for _, c := range contents {
		eff := ccsettings.Combine([]ccsettings.Content{c}, nil, "")
		fs := FileSettings{Path: c.File.Path, Level: c.File.Scope.String(), State: levelState(eff.Levels[0].State)}
		fs.Settings = shownOf(eff, false)
		out.Files = append(out.Files, fs)
	}
	eff := ccsettings.ReadEffective(files, startMode)
	if a.Effective {
		out.Effective = effectiveOf(eff)
	}
	out.Notes = append(out.Notes, rd.notes(short, eff)...)
	view, read, err := rd.claudeView(short, path)
	if err != nil {
		return out, err
	}
	k := keysFor(short)
	out.Path = path
	rows, others := claudeRows(view, k)
	out.Rows, out.OtherKeys = append(rows, rd.nestboxRows(short, k, a.Verbose)...), others
	for i := range out.Rows {
		if out.Rows[i].Levels == nil {
			out.Rows[i].Levels = []string{} // JSON: no level, not null
		}
	}
	out.Warnings = append(screenWarnings(short, view, out.Running), rd.rulesWithoutTool(read)...)
	out.DeniedTools = deniedTools(view.Rules.Deny)
	return out, nil
}

func shownOf(e ccsettings.Effective, withFile bool) []ShownSetting {
	var out []ShownSetting
	file := func(f ccsettings.File) string {
		if withFile {
			return f.Path
		}
		return ""
	}
	for _, s := range e.Settings {
		out = append(out, ShownSetting{Heading: HeadingOf(s.Path), Path: s.Path, Value: s.Value, File: file(s.File)})
	}
	for _, l := range e.Lists {
		for _, it := range l.Items {
			out = append(out, ShownSetting{Heading: HeadingOf(l.Path), Path: l.Path, Value: it.Value, File: file(it.File)})
		}
	}
	for _, g := range []struct {
		name  string
		rules []ccsettings.Rule
	}{{"permissions.deny", e.Rules.Deny}, {"permissions.ask", e.Rules.Ask}, {"permissions.allow", e.Rules.Allow}} {
		for _, r := range g.rules {
			v, _ := json.Marshal(r.Text)
			out = append(out, ShownSetting{Heading: headingRules, Path: g.name, Value: v, File: file(r.File)})
		}
	}
	slices.SortStableFunc(out, func(a, b ShownSetting) int {
		return slices.Index(headingOrder, a.Heading) - slices.Index(headingOrder, b.Heading)
	})
	return out
}

func effectiveOf(e ccsettings.Effective) *Effective {
	out := &Effective{Mode: e.Mode.Value, ModeSource: e.Mode.Source, ManagedLevel: "read", TemporaryNote: noTemporaryMode,
		Sandbox: SandboxOf(e), ModeUnread: modeRow(e, folderKeys{}).NotRead, CheckedWith: ccsettings.CheckedWith}
	if e.Mode.Source == ccsettings.ModeFromSettings {
		out.ModeFile = e.Mode.File.Path
	}
	if e.Mode.Ignored != nil {
		out.IgnoredMode = fmt.Sprintf("%s in %s has no effect there", e.Mode.Ignored.Value, e.Mode.Ignored.File.Path)
	}
	if e.ManagedUnknown() {
		out.ManagedLevel = "unknown"
	}
	for _, f := range e.LeftOut() {
		out.UnreadFiles = append(out.UnreadFiles, f.Path)
	}
	all := shownOf(ccsettings.Effective{Settings: e.Settings, Lists: e.Lists}, true)
	out.Settings = all
	rule := func(rs []ccsettings.Rule) []ShownSetting {
		res := []ShownSetting{}
		for _, r := range rs {
			v, _ := json.Marshal(r.Text)
			res = append(res, ShownSetting{Heading: headingRules, Value: v, File: r.File.Path})
		}
		return res
	}
	out.Deny, out.Ask, out.Allow = rule(e.Rules.Deny), rule(e.Rules.Ask), rule(e.Rules.Allow)
	if out.Settings == nil {
		out.Settings = []ShownSetting{}
	}
	return out
}

// notes are the query's remarks: the nestbox tools a deny rule turns off,
// the entry in dontAsk, an unreadable managed level.
func (rd *Reader) notes(short string, e ccsettings.Effective) []string {
	var out []string
	var off []string
	for _, r := range e.Rules.Deny {
		if r.Text == toolPrefix || r.Text == toolPrefix+"__*" {
			off = append(off, "every nestbox tool")
		} else if t, ok := strings.CutPrefix(r.Text, toolPrefix+"__"); ok {
			off = append(off, t)
		}
	}
	if len(off) > 0 {
		out = append(out, "A deny rule turns off these nestbox tools here: "+strings.Join(off, ", ")+".")
	}
	if short == core.EntryFolder && e.Mode.Value == "dontAsk" {
		out = append(out, "The entry starts in dontAsk mode: changes_confirm is denied, and changes are confirmed only "+
			"at a terminal (nestbox changes confirm <id>).")
	}
	if e.ManagedUnknown() {
		out = append(out, "Managed settings cannot be read: any value shown may be overridden.")
	}
	return out
}

// timeLayout is how the query writes a time: local, to the minute, with the offset.
const timeLayout = "2006-01-02 15:04"

// Render prints the answer of the settings query as text.
func Render(reply json.RawMessage, out decl.Out) error {
	var s Shown
	if err := json.Unmarshal(reply, &s); err != nil {
		return err
	}
	if s.Effective != nil {
		return renderEffective(&s, out)
	}
	if s.Scope == "host" {
		renderOverview(&s, out)
		return nil
	}
	renderFolder(&s, out)
	return nil
}

// renderEffective prints only the settings in effect, grouped by the file each
// comes from so that a path is written once, then the mode, the sandbox and
// the managed level.
func renderEffective(s *Shown, out decl.Out) error {
	e := s.Effective
	from := map[string]string{ccsettings.ModeFromStart: "the folder's start mode",
		ccsettings.ModeFromSettings: "settings", ccsettings.ModeFromClaudeCode: "Claude Code's default"}[e.ModeSource]
	if from == "" {
		from = e.ModeSource
	}
	mode := fmt.Sprintf("new sessions start in %s mode (%s", e.Mode, from)
	if e.ModeFile != "" {
		mode += ", " + values.Home(e.ModeFile)
	}
	out.Heading("Settings in effect for " + s.Folder + "; " + mode + ").")
	var order []string
	byFile := map[string][]string{}
	own := map[string]int{}
	add := func(file, line string) {
		if _, ok := byFile[file]; !ok {
			order = append(order, file)
		}
		byFile[file] = append(byFile[file], line)
	}
	for _, x := range e.Settings {
		add(x.File, fmt.Sprintf("%s = %s", x.Path, x.Value))
	}
	for _, g := range []struct {
		name  string
		rules []ShownSetting
	}{{"deny", e.Deny}, {"ask", e.Ask}, {"allow", e.Allow}} {
		for _, r := range g.rules {
			if g.name == "allow" && isOwnAllow(r) {
				own[r.File]++
				if _, ok := byFile[r.File]; !ok {
					order = append(order, r.File)
					byFile[r.File] = nil
				}
				continue
			}
			add(r.File, fmt.Sprintf("%s %s", g.name, r.Value))
		}
	}
	for _, file := range order {
		if len(byFile[file]) == 0 {
			continue
		}
		out.Blank()
		out.Line(0, 2, "From "+values.Home(file)+":")
		for _, l := range byFile[file] {
			out.Line(2, 6, l)
		}
	}
	out.Blank()
	if e.IgnoredMode != "" {
		out.Line(0, 2, e.IgnoredMode)
	}
	out.Line(0, 2, SandboxLine(e.Sandbox))
	if l := managedLine(s); l != "" {
		out.Line(0, 2, l)
	}
	for _, f := range e.UnreadFiles {
		out.Line(0, 2, "Left out, since it cannot be read: "+values.Home(f))
	}
	if e.CheckedWith != "" {
		line := "Combined by the rules of Claude Code " + e.CheckedWith
		if s.ClaudeVersion != "" && releases.Compare(s.ClaudeVersion, e.CheckedWith) > 0 {
			line += "; the service runs " + s.ClaudeVersion + ", which may have others"
		}
		out.Line(0, 2, line+".")
	}
	for _, n := range s.Notes {
		out.Line(0, 2, n)
	}
	// nestbox's allow rules for its own tools are in effect too: counted,
	// listed by --json.
	n := 0
	for _, c := range own {
		n += c
	}
	if n > 0 {
		cmd := "nestbox settings --effective --json"
		if s.Folder != core.EntryFolder {
			cmd = "nestbox settings --folder " + s.Folder + " --effective --json"
		}
		out.Hint(fmt.Sprintf("%d allow %s nestbox wrote for its own tools; run '%s' to list %s.",
			n, values.Plural(n, "rule", "rules"), cmd, values.Plural(n, "it", "them")))
	}
	return nil
}

// managedLine says what the managed settings, the level above every other,
// add: none, their values among those listed, or nothing known when they
// cannot be read (a note of its own says so).
func managedLine(s *Shown) string {
	if s.Effective.ManagedLevel != "read" {
		return ""
	}
	for _, f := range s.Files {
		if f.Level == ccsettings.Managed.String() && f.State != "absent" {
			return "Managed settings: read; what they set is listed above."
		}
	}
	return "Managed settings: none."
}
