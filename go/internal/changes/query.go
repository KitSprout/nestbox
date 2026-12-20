package changes

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// Display headings of the Claude Code settings. Nothing depends on a heading;
// a key nestbox does not know is under "other".
const (
	headingMode     = "mode"
	headingSandbox  = "sandbox"
	headingRules    = "permission rules"
	headingCross    = "cross-session"
	headingModels   = "models"
	headingPlugins  = "plugins, MCP and hooks"
	headingConnect  = "connectors"
	headingEnv      = "environment"
	headingOther    = "other"
	toolPrefix      = "mcp__plugin_nestbox_nestbox"
	noTemporaryMode = "A mode a running session was switched to is not shown; this is the mode a new session starts in."
)

var headingOrder = []string{headingMode, headingSandbox, headingRules, headingCross, headingModels, headingPlugins,
	headingConnect, headingEnv, headingOther}

// headingOf is the display heading of a Claude Code key path.
func headingOf(path string) string {
	first, _, _ := strings.Cut(path, ".")
	switch {
	case path == "permissions.defaultMode" || path == "permissions.disableBypassPermissionsMode":
		return headingMode
	case first == "sandbox":
		return headingSandbox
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
	return headingOther
}

// Shown is the answer of the settings query.
type Shown struct {
	// Scope is "host" for the settings query with no folder named: the
	// host's nestbox settings alone.
	Scope         string         `json:"scope,omitempty" doc:"host for the answer about the whole host; absent in the one about one folder: that of --folder, of the session that asks, or the entry with --effective alone"`
	Folder        string         `json:"folder" doc:"the folder it is about; entry in the answer about the host"`
	Nestbox       []NestboxValue `json:"nestbox" doc:"nestbox's own settings that apply there"`
	ClaudeVersion string         `json:"claude_version,omitempty" doc:"the Claude Code version the folder's service runs"`
	Running       *Running       `json:"running,omitempty" doc:"what the folder's running service uses"`
	Files         []FileSettings `json:"files,omitempty" doc:"for one folder, the Claude Code settings files and what each sets"`
	Effective     *Effective     `json:"effective,omitempty" doc:"with --effective, the Claude Code settings in effect"`
	Notes         []string       `json:"notes,omitempty" doc:"remarks for a person"`
	// Folders are the overview's rows, with no folder named.
	Folders []FolderRow `json:"folders,omitempty" doc:"for the host, the main values in effect in the entry and each folder"`
	// Path is the folder's path, for the first line of its screen.
	Path string `json:"path,omitempty" doc:"the folder's path"`
	// Rows are a folder's keys as its screen shows them; Warnings the
	// conditions it states first; DeniedTools the nestbox tools a deny
	// rule turns off there.
	Rows []KeyRow `json:"rows,omitempty" doc:"for one folder, its main keys with the levels each value comes from"`
	// OtherKeys counts the keys set at some level that the screen does not
	// show, being of no kind it is for.
	OtherKeys   int      `json:"other_keys,omitempty" doc:"how many further keys some level sets"`
	Warnings    []string `json:"warnings,omitempty" doc:"conditions to look at first, for a person"`
	DeniedTools []string `json:"denied_tools,omitempty" doc:"the nestbox tools a deny rule turns off there"`
}

// NestboxValue is one of nestbox's settings as it applies to the folder.
type NestboxValue struct {
	Key   string `json:"key" doc:"the key"`
	Value string `json:"value" doc:"its value in effect as a settings file writes it, the default when no file sets it; empty when it has none"`
	Set   bool   `json:"set" doc:"whether a settings file of nestbox sets it, the defaults of the folders included"` // written in a file, not the default
	// Scope is the key's scope: host, folder, entry or rules.
	Scope string `json:"scope,omitempty" doc:"whose setting it is: host, folder, entry or rules"`
	// Note says why the value does not take effect; "" when it does.
	Note string `json:"note,omitempty" doc:"why the value does not take effect"`
}

// Running is what the running service uses beside what the list says.
type Running struct {
	Args           []string `json:"args,omitempty" doc:"the arguments nestbox starts it with; while new_start_options is true and until_restart is absent, those of the next start"`
	PendingRestart bool     `json:"pending_restart" doc:"whether a change waits for its restart"`
	Waiting        []string `json:"waiting,omitempty" doc:"what the restart waits for"`
	// NewOptions: the restart that waits takes new start options.
	NewOptions bool `json:"new_start_options,omitempty" doc:"whether that restart takes new start options"`
	// UntilRestart are the start options the service runs with until the
	// restart (beyond those nestbox always gives), when they are known.
	UntilRestart *[]string `json:"until_restart,omitempty" doc:"the start options in use until then"`
}

// FileSettings is one Claude Code settings file and what it sets.
type FileSettings struct {
	Path     string         `json:"path" doc:"the file"`
	Level    string         `json:"level" doc:"its level, such as user, shared, local, service or managed"`
	State    string         `json:"state" doc:"read, absent, unknown when it could not be read, or why it was left out"`
	Settings []ShownSetting `json:"settings,omitempty" doc:"what it sets"`
}

// ShownSetting is one key or rule of a file, with its display heading.
type ShownSetting struct {
	Heading string          `json:"heading" doc:"the group it is shown under"`
	Path    string          `json:"key" doc:"the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value"`
	Value   json.RawMessage `json:"value" doc:"its value, as Claude Code's file has it"`
	File    string          `json:"file,omitempty" doc:"the file it comes from"`
}

// Effective is the settings in effect for the folder.
type Effective struct {
	Settings      []ShownSetting `json:"settings" doc:"the keys"`
	Deny          []ShownSetting `json:"deny" doc:"the deny rules"`
	Ask           []ShownSetting `json:"ask" doc:"the ask rules"`
	Allow         []ShownSetting `json:"allow" doc:"the allow rules"`
	Mode          string         `json:"mode" doc:"the permission mode a new session starts in"`
	ModeSource    string         `json:"mode_source" doc:"start_mode (nestbox's setting), settings (a Claude Code settings file) or claude_default"`
	ModeFile      string         `json:"mode_file,omitempty" doc:"the file it comes from"`
	IgnoredMode   string         `json:"ignored_mode,omitempty" doc:"a mode that is set and has no effect, in words"`
	ManagedLevel  string         `json:"managed_level" doc:"read, or unknown when the managed settings could not be read"`
	UnreadFiles   []string       `json:"unread_files,omitempty" doc:"files left out, not being valid JSON"`
	TemporaryNote string         `json:"temporary_mode_note" doc:"a remark on the mode, for a person"`
	Sandbox       SandboxShown   `json:"sandbox" doc:"the sandbox in effect"`
}

// SandboxShown is the sandbox in effect and the bypass mark.
type SandboxShown struct {
	InEffect  bool   `json:"in_effect" doc:"whether it is on"`
	Source    string `json:"source,omitempty" doc:"the file it comes from"`
	CanBypass bool   `json:"can_bypass_confirmation" doc:"whether commands can edit nestbox's files"`
	Unknown   bool   `json:"unknown,omitempty" doc:"whether managed settings could not be read"`
}

func sandboxOf(e ccsettings.Effective) SandboxShown {
	st := ccsettings.Sandbox(e)
	return SandboxShown{InEffect: st.InEffect, Source: st.Source, CanBypass: st.CanBypass, Unknown: st.Unknown}
}

// sandboxLine says in words what the sandbox in effect is.
func sandboxLine(s SandboxShown) string {
	switch {
	case s.Unknown:
		return "Sandbox: unknown (managed settings cannot be read)."
	case s.InEffect:
		return "Sandbox: on, from " + s.Source + "."
	case s.CanBypass:
		return "Sandbox: off, and no rule denies the command tool: commands can edit nestbox's files."
	}
	return "Sandbox: off; a rule denies the command tool."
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

// show answers the settings query, read from the files at the request.
func (m *Module) show(call *core.Call) {
	var a ShowArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	short := a.Folder
	if short == "" && call.Caller.Folder != "" {
		short = call.Caller.Folder
	}
	host := short == "" && !a.Effective
	if short == "" {
		short = core.EntryFolder
	}
	var out Shown
	var err error
	if host {
		out, err = m.overview()
	} else {
		out, err = m.shown(short, a.Effective)
	}
	if err != nil {
		call.FailErr(err)
		return
	}
	if call.Tool != "" && !a.JSON {
		var b strings.Builder
		if err := renderShown(mustJSON(out), textfmt.New(&b, textfmt.Plain, 0)); err != nil {
			call.FailErr(err)
			return
		}
		call.Reply(b.String())
		return
	}
	call.Reply(out)
}

// overview is the settings query with no folder named: the host's
// nestbox settings and a row of values in effect per folder.
func (m *Module) overview() (Shown, error) {
	out := Shown{Scope: "host", Folder: core.EntryFolder}
	set := m.c.Settings()
	for _, d := range m.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Reserved() != "" || k.Scope() != decl.Host {
				continue
			}
			v := valueText(k, set, "")
			out.Nestbox = append(out.Nestbox, NestboxValue{Key: k.Name(), Value: v,
				Set: writtenAt(k, set, "") != nil, Scope: k.Scope().String(), Note: m.noteOf(k.Name())})
		}
	}
	slices.SortFunc(out.Nestbox, func(x, y NestboxValue) int { return strings.Compare(x.Key, y.Key) })
	rows, err := m.folderRows()
	if err != nil {
		return out, err
	}
	out.Folders = rows
	return out, nil
}

// noteOf says why a host key's value does not take effect, from the status
// the owning module gives: nestbox's own update mode on a build without a
// release key, which does not check for updates.
func (m *Module) noteOf(key string) string {
	if key != "update.nestbox" {
		return ""
	}
	v, ok := m.c.Status().Host["nestbox_update"].Value.(map[string]any)
	if ok && v["last_outcome"] == "no_key" {
		return "not in effect: this build has no release key"
	}
	return ""
}

// mustJSON is the JSON of a reply that is made of plain values.
func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (m *Module) shown(short string, effective bool) (Shown, error) {
	path, ok := m.folderPath(short)
	if !ok {
		return Shown{}, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("There is no listed folder %s.", short)}
	}
	set := m.c.Settings()
	out := Shown{Folder: short, ClaudeVersion: m.c.Facts().ClaudeVersion(short)}
	for _, d := range m.c.Declarations() {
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
			out.Nestbox = append(out.Nestbox, NestboxValue{Key: k.Name(), Value: valueText(k, set, in),
				Set: writtenAt(k, set, in) != nil, Scope: k.Scope().String()})
		}
	}
	slices.SortFunc(out.Nestbox, func(x, y NestboxValue) int { return strings.Compare(x.Key, y.Key) })
	out.Running = m.running(short)
	files, err := m.loc.Files(path)
	if err != nil {
		return out, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().NestSettings(short)}
	startMode := m.startMode(short)
	contents := ccsettings.ReadAll(files)
	for _, c := range contents {
		eff := ccsettings.Combine([]ccsettings.Content{c}, nil, "")
		fs := FileSettings{Path: c.File.Path, Level: c.File.Scope.String(), State: levelState(eff.Levels[0].State)}
		fs.Settings = shownOf(eff, false)
		out.Files = append(out.Files, fs)
	}
	eff := ccsettings.ReadEffective(files, startMode)
	if effective {
		out.Effective = effectiveOf(eff)
	}
	out.Notes = append(out.Notes, m.notes(short, eff)...)
	view, err := m.claudeView(short, path)
	if err != nil {
		return out, err
	}
	k := keysFor(short)
	out.Path = path
	rows, others := claudeRows(view, k)
	out.Rows, out.OtherKeys = append(rows, m.nestboxRows(short, k)...), others
	for i := range out.Rows {
		if out.Rows[i].Levels == nil {
			out.Rows[i].Levels = []string{} // JSON: no level, not null
		}
	}
	out.Warnings = screenWarnings(short, view, out.Running)
	out.DeniedTools = deniedTools(view.Rules.Deny)
	return out, nil
}

// startMode is the folder's start mode, or the entry's.
func (m *Module) startMode(short string) string {
	name := "folder.permission_mode"
	if short == core.EntryFolder {
		name = "entry.permission_mode"
	}
	k, ok := m.keyNamed(name)
	if !ok {
		return ""
	}
	return strings.Trim(valueText(k, m.c.Settings(), short), `"`)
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
		out = append(out, ShownSetting{Heading: headingOf(s.Path), Path: s.Path, Value: s.Value, File: file(s.File)})
	}
	for _, l := range e.Lists {
		for _, it := range l.Items {
			out = append(out, ShownSetting{Heading: headingOf(l.Path), Path: l.Path, Value: it.Value, File: file(it.File)})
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
		Sandbox: sandboxOf(e)}
	if e.Mode.Source == ccsettings.ModeFromSettings {
		out.ModeFile = e.Mode.File.Path
	}
	if e.Mode.Ignored != nil {
		out.IgnoredMode = fmt.Sprintf("%s in %s has no effect there", e.Mode.Ignored.Value, e.Mode.Ignored.File.Path)
	}
	if e.ManagedUnknown() {
		out.ManagedLevel = "unknown"
	}
	for _, l := range e.Levels {
		if l.State == ccsettings.LevelUnparsable {
			out.UnreadFiles = append(out.UnreadFiles, l.File.Path)
		}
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
func (m *Module) notes(short string, e ccsettings.Effective) []string {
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
		out = append(out, "The entry starts in dontAsk mode: confirm_change is denied, and changes are confirmed only "+
			"at a terminal (nestbox changes confirm <id>).")
	}
	if e.ManagedUnknown() {
		out = append(out, "Managed settings cannot be read: any value shown may be overridden.")
	}
	return out
}

// timeLayout is how the query writes a time: local, to the minute, with the offset.
const timeLayout = "2006-01-02 15:04"

// renderShown prints the answer of the settings query as text.
func renderShown(reply json.RawMessage, out decl.Out) error {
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
		mode += ", " + homeShort(e.ModeFile)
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
		out.Line(0, 2, "From "+homeShort(file)+":")
		for _, l := range byFile[file] {
			out.Line(2, 6, l)
		}
	}
	out.Blank()
	if e.IgnoredMode != "" {
		out.Line(0, 2, e.IgnoredMode)
	}
	out.Line(0, 2, sandboxLine(e.Sandbox))
	if l := managedLine(s); l != "" {
		out.Line(0, 2, l)
	}
	for _, f := range e.UnreadFiles {
		out.Line(0, 2, "Left out, not valid JSON: "+homeShort(f))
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
			n, plural(n, "rule", "rules"), cmd, plural(n, "it", "them")))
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

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
