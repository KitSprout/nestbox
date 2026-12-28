package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/confirmed"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// SaveArgs are several settings changed as one change: nestbox's own and
// Claude Code's of the entry and of folders.
type SaveArgs struct {
	Keys   []KeyEdit    `json:"keys,omitempty"`
	Claude []ClaudeEdit `json:"claude,omitempty"`
}

// KeyEdit is one nestbox setting among them.
type KeyEdit struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	Value  string `json:"value,omitempty"` // as SetArgs.Value; "" takes the key out of the file
	// Old, when given, is what the key's own place held when the user looked,
	// as TOML text, "" for nothing; the change is refused when it holds
	// something else.
	Old *string `json:"old,omitempty"`
	// Set is what the change undone set, for a revert.
	Set *string `json:"set,omitempty" set:"nestbox"`
}

// ClaudeEdit is one Claude Code setting among them, written where nestbox
// writes the folder's settings; Value and Old are JSON, absent for no value.
type ClaudeEdit struct {
	Folder string          `json:"folder"` // entry or a listed folder
	Path   string          `json:"key_path"`
	Value  json.RawMessage `json:"value,omitempty"`
	Old    json.RawMessage `json:"old,omitempty"`
	// Any takes the value whatever the file holds now; Set, for a revert, is
	// what the change undone set.
	Any bool            `json:"any,omitempty" set:"nestbox"`
	Set json.RawMessage `json:"set,omitempty" set:"nestbox"`
}

// SaveReply is the change proposed, with what it does as a table's rows.
type SaveReply struct {
	change.Proposed
	Rows  []SaveRow `json:"rows" doc:"the settings it changes"`
	Notes []string  `json:"notes,omitempty" doc:"what else there is to know"`
}

// SaveRow is one setting a change of several settings changes: its value in
// effect before and after (Claude Code's: the one of the file it writes), and
// when that counts.
type SaveRow struct {
	Folder string `json:"folder,omitempty" doc:"the folder it is for; absent for the host"`
	Key    string `json:"key" doc:"the key"`
	Old    string `json:"old" doc:"the value before"`
	New    string `json:"new" doc:"the value after"`
	When   string `json:"when" doc:"when it takes effect"`
}

func (r SaveRow) String() string {
	of := ""
	if r.Folder != "" {
		of = r.Folder + ": "
	}
	return fmt.Sprintf("%s%s: %s -> %s, %s", of, r.Key, r.Old, r.New, r.When)
}

// manyDetails is recorded with a change of several settings.
type manyDetails struct {
	Keys     []keyChange   `json:"keys"`
	Claude   []claudeWrite `json:"claude,omitempty"`
	Rows     []SaveRow     `json:"rows"`
	Restarts []string      `json:"restarts,omitempty"` // the services that restart for it
}

// claudeWrite is the record of one Claude Code setting written for a folder.
type claudeWrite struct {
	Folder string            `json:"folder"`
	Record ccsettings.Record `json:"record"`
}

// many is what a change of several settings does.
type many struct {
	manyDetails
	files  []settings.File // nestbox's files it edits
	edits  map[settings.File][]func([]byte) ([]byte, error)
	writes []ccsettings.Write
	notes  []string
}

func (p *many) edit(f settings.File) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		for _, e := range p.edits[f] {
			var err error
			if src, err = e(src); err != nil {
				return nil, err
			}
		}
		return src, nil
	}
}

func (p *many) note(s string) {
	if s != "" && !slices.Contains(p.notes, s) {
		p.notes = append(p.notes, s)
	}
}

// many works out a change of several settings from the files as they are now:
// each value checked against its key, and the files, the blacklist and the
// start options as they are once every setting is changed.
func (m *Module) many(a SaveArgs) (*many, error) {
	p := &many{edits: map[settings.File][]func([]byte) ([]byte, error){}}
	cur := m.c.Settings()
	seen := map[string]bool{}
	once := func(key, folder string) error {
		id := folder + "\x00" + key
		if seen[id] {
			return usage(fmt.Sprintf("%s is given twice.", settingOf(key, folder)))
		}
		seen[id] = true
		return nil
	}
	var targets []target
	since := map[int]string{} // what a revert finds changed since, by target
	var reached []string      // the services whose start options may change; "" for every one
	for _, e := range a.Keys {
		t, err := m.resolve(settingContent{Key: e.Key, Folder: e.Folder})
		if err != nil {
			return nil, err
		}
		folder := t.folder
		if t.service == core.EntryFolder {
			folder = core.EntryFolder
		}
		if err := once(t.key.Name(), folder); err != nil {
			return nil, err
		}
		placed, ok := t.key.(settings.Placed)
		if !ok {
			return nil, usage(t.key.Name() + " cannot be changed with others; set it by itself.")
		}
		old, text := placed.Own(cur, t.folder), ""
		if e.Value != "" {
			if text, err = settings.ParseText(t.key, e.Value); err != nil {
				return nil, usage(err.Error())
			}
		}
		if text == old && !m.leftOut(t) { // also a value an earlier try wrote
			continue
		}
		if e.Old != nil && *e.Old != old {
			return nil, meanwhile(t.key.Name(), t.folder, values.Listed(values.Text(t.key, cur, t.folder)))
		}
		if len(p.edits[t.file]) == 0 {
			p.files = append(p.files, t.file)
		}
		p.edits[t.file] = append(p.edits[t.file], t.edit(text))
		p.Keys = append(p.Keys, keyChange{Folder: t.folder, Path: t.path, Name: t.key.Name(), Old: old, New: text})
		targets = append(targets, t)
		if e.Set != nil && *e.Set != old {
			since[len(targets)-1] = changedSince(values.Listed(*e.Set))
		}
		if t.key.Effect() == decl.AtRestart || strings.HasPrefix(t.key.Name(), "blacklist.") {
			reached = append(reached, t.service)
		}
	}
	next, err := m.after(p)
	if err != nil {
		return nil, err
	}
	if slices.Contains(reached, "") {
		reached = []string{""}
	}
	slices.Sort(reached)
	for _, s := range slices.Compact(reached) {
		if problems := m.startOptionProblems(next, s); len(problems) > 0 {
			return nil, change.Refuse("blacklisted", strings.Join(problems, " "))
		}
	}
	for i, t := range targets {
		row := SaveRow{Folder: t.folder, Key: t.key.Name(), When: m.whenOf(t, p, cur, next),
			Old: values.Listed(values.Text(t.key, cur, t.folder)), New: values.Listed(values.Text(t.key, next, t.folder))}
		if t.service == core.EntryFolder {
			row.Folder = core.EntryFolder
		}
		if row.Old == row.New { // the value is only written, or only taken out
			if p.Keys[i].Old == "" {
				row.Old += " (default)"
			} else {
				row.New += " (default)"
			}
		}
		row.Old += since[i]
		p.Rows = append(p.Rows, row)
		for _, n := range append(modeNotes(t, p.Keys[i].New), startNotes(t, p.Keys[i].Old, p.Keys[i].New)...) {
			p.note(n)
		}
	}
	for _, e := range a.Claude {
		if err := once(e.Path, e.Folder); err != nil {
			return nil, err
		}
		if err := m.claudeEdit(p, e, next); err != nil {
			return nil, err
		}
	}
	order := append([]string{"", core.EntryFolder}, cur.Folders()...)
	slices.SortStableFunc(p.Rows, func(x, y SaveRow) int { return slices.Index(order, x.Folder) - slices.Index(order, y.Folder) })
	return p, nil
}

// after are the settings as they are once p is applied.
func (m *Module) after(p *many) (*settings.Set, error) {
	raw := map[settings.File][]byte{}
	for _, f := range confirmed.Files {
		src, ok := m.copies.Confirmed(f)
		if !ok {
			src = settings.NewFile(f)
		}
		out, err := p.edit(f)(src)
		if err != nil {
			return nil, usage(err.Error())
		}
		raw[f] = out
	}
	next, rep := m.copies.Read(raw)
	if next == nil {
		return nil, change.Refuse("change_invalid", "The change is refused: "+problemsText(rep.Problems))
	}
	return next, nil
}

// claudeEdit adds one Claude Code setting to p; next are nestbox's settings
// once p is applied.
func (m *Module) claudeEdit(p *many, e ClaudeEdit, next *settings.Set) error {
	cc := claudeContent{Target: "local", Folder: e.Folder, Path: e.Path, Op: "remove"}
	if e.Folder == core.EntryFolder {
		cc.Target, cc.Folder = "entry", ""
	}
	if len(e.Value) > 0 {
		cc.Op, cc.Value = "set", e.Value
	}
	now, err := m.claudeOwn(cc)
	since := ""
	switch {
	case err != nil:
		return err
	case !e.Any:
		is := func(raw json.RawMessage) bool { return now.Equal(ccsettings.Value{Present: len(raw) > 0, Raw: raw}) }
		if !is(e.Old) && !is(e.Value) { // the new value is one an earlier try wrote
			return meanwhile(e.Path, e.Folder, claudeCell(now))
		}
	case !now.Equal(ccsettings.Value{Present: len(e.Set) > 0, Raw: e.Set}):
		since = changedSince(claudeCell(ccsettings.Value{Present: len(e.Set) > 0, Raw: e.Set}))
	}
	w, others, err := m.planWrite(cc, next)
	if errors.Is(err, ccsettings.ErrNoChange) {
		return nil
	}
	if err != nil {
		return err
	}
	when := "now"
	if claudeTiming(w.Path, w.Op) == "to new sessions" {
		when = "in new sessions"
	}
	same := slices.IndexFunc(p.writes, func(x ccsettings.Write) bool {
		return x.File.Path == w.File.Path && x.Path.String() == w.Path.String()
	})
	if same < 0 {
		p.writes = append(p.writes, w)
		p.Claude = append(p.Claude, claudeWrite{Folder: e.Folder, Record: w.Record()})
	} else if !p.writes[same].After.Equal(w.After) {
		return usage(fmt.Sprintf("%s and %s share %s, which holds one %s for both; give them the same value.",
			p.Claude[same].Folder, e.Folder, values.Home(w.File.Path), e.Path))
	}
	p.Rows = append(p.Rows, SaveRow{Folder: e.Folder, Key: e.Path, Old: claudeCell(w.Before) + since, New: claudeCell(w.After), When: when})
	if same >= 0 {
		return nil // its file is named already
	}
	note := "Writes " + values.Home(w.File.Path) + ", which sessions you start by hand read too"
	for i, o := range others {
		if i == 0 {
			note += "; it is also the file of "
		} else {
			note += ", "
		}
		note += values.Home(o)
	}
	p.note(note + ".")
	return nil
}

// claudeOwnOf is the file a Claude Code setting of a folder is written into,
// its local file or the entry's own, and what it holds at the key.
func (m *Module) claudeOwnOf(short, key string) (string, ccsettings.Value, error) {
	cc := claudeContent{Target: "local", Folder: short, Path: key}
	if short == core.EntryFolder {
		cc.Target, cc.Folder = "entry", ""
	}
	f, _, err := m.file(cc)
	if err != nil {
		return "", ccsettings.Value{}, err
	}
	own, err := m.claudeOwn(cc)
	return f.Path, own, err
}

// claudeOwn is what the file a write targets holds now at its key.
func (m *Module) claudeOwn(cc claudeContent) (ccsettings.Value, error) {
	f, _, err := m.file(cc)
	if err != nil {
		return ccsettings.Value{}, err
	}
	path, err := ccsettings.ParsePath(cc.Path)
	if err != nil {
		return ccsettings.Value{}, usage(err.Error())
	}
	content, err := ccsettings.Read(f)
	if err != nil {
		return ccsettings.Value{}, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", f.Path, err))
	}
	v, err := content.Get(content.Find(path))
	if err != nil {
		return ccsettings.Value{}, change.Refuse("settings_file_invalid", fmt.Sprintf("%s is not valid JSON or not an object; "+
			"nothing was changed: %v", f.Path, err))
	}
	return v, nil
}

func claudeCell(v ccsettings.Value) string {
	if !v.Present {
		return "-"
	}
	return values.Cell(v.Raw)
}

func changedSince(set string) string { return " (changed since; it was set to " + set + ")" }

func settingOf(key, folder string) string {
	if folder == "" {
		return key
	}
	return key + " of " + folder
}

// meanwhile refuses a change made from a value that is no longer there.
func meanwhile(key, folder, now string) error {
	return change.Refuse("changed_since", fmt.Sprintf("%s was changed meanwhile and is %s now; nothing was changed.", settingOf(key, folder), now))
}

// whenOf says when a setting of p takes effect, the settings going from cur to
// next, and notes the services that restart for it.
func (m *Module) whenOf(t target, p *many, cur, next *settings.Set) string {
	switch t.key.Effect() {
	case decl.AtNextStart:
		return "when a service next starts"
	case decl.WhenIdle:
		return "when idle"
	case decl.AtRestart:
	default:
		return "now"
	}
	reached, all := []string{t.service}, false
	if t.service == "" {
		reached, all = m.reachedBy(t.key, cur, next)
	}
	for _, f := range reached {
		if _, runs := m.c.Facts().Spec(ipc.Folder(f)); runs && !slices.Contains(p.Restarts, f) {
			p.Restarts = append(p.Restarts, f)
		}
	}
	switch {
	case all:
		return "restarts every service when idle"
	case len(reached) == 0:
		return "now"
	}
	return "restarts " + strings.Join(reached, ", ") + " when idle"
}

// reachedBy are the enabled folders, the entry among them, where the host's
// key k changes the value in effect from cur to next, and whether that is every
// one: one with a value of its own keeps it. A key that no folder's key stands
// over reaches every one.
func (m *Module) reachedBy(k decl.Key, cur, next *settings.Set) (out []string, all bool) {
	var over []decl.Key
	for _, d := range m.c.Declarations() {
		for _, x := range d.Keys() {
			if p, ok := x.(settings.Placed); ok && p.Parent() == k.Name() {
				over = append(over, x)
			}
		}
	}
	folders := slices.DeleteFunc(slices.Clone(m.c.Facts().Folders()), func(f string) bool {
		enabled, _ := m.c.Facts().Enabled(f)
		return !enabled
	})
	if len(over) == 0 {
		return folders, true
	}
	for _, f := range folders {
		scope := decl.Folder
		if f == core.EntryFolder {
			scope = decl.Entry
		}
		if slices.ContainsFunc(over, func(x decl.Key) bool {
			return x.Scope() == scope && values.Text(x, cur, f) != values.Text(x, next, f)
		}) {
			out = append(out, f)
		}
	}
	return out, len(out) == len(folders)
}

// counts is "1 setting", "3 settings".
func counts(n int) string { return values.Counted(n, [2]string{"setting", "settings"}) }

// planMany plans a change of several settings. It always asks: what it
// changes is shown once, for all of it.
func (m *Module) planMany(r change.PlanRequest) (change.Plan, error) {
	var a SaveArgs
	if err := json.Unmarshal(r.Content, &a); err != nil {
		return change.Plan{}, usage("The content of a change of several settings does not read: " + err.Error())
	}
	p, err := m.many(a)
	if err != nil {
		return change.Plan{}, err
	}
	if len(p.Rows) == 0 {
		return change.Plan{}, usage("Nothing would change; every setting has the value given already.")
	}
	lines := make([]string, len(p.Rows))
	folders := []string{}
	for i, row := range p.Rows {
		lines[i] = row.String()
		if !slices.Contains(folders, row.Folder) {
			folders = append(folders, row.Folder)
		}
	}
	n := counts(len(lines))
	out := change.Plan{Target: n, Change: n + ": " + strings.Join(lines, "; "), Timing: "as said for each", Notes: p.notes,
		Sentence: "Change " + n + ".", Lines: append(lines, p.notes...), Lock: "settings", NeedsConfirm: true, Details: p.manyDetails}
	if len(folders) == 1 {
		out.Target = map[string]string{"": "the host", core.EntryFolder: "the entry"}[folders[0]]
		if out.Target == "" {
			out.Target = "folder " + folders[0]
		}
	}
	if len(p.Rows) == 1 && len(p.Keys) == 1 {
		out.Old, out.New = p.Keys[0].Old, p.Keys[0].New
	}
	return out, nil
}

// save serves the change of several settings: the change proposed, and what
// it does row by row.
func (m *Module) save(call *core.Call) {
	var a SaveArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	b, _ := json.Marshal(a)
	p, err := m.c.Changes().Propose(change.Proposal{Kind: KindMany, Content: b, Caller: call.Caller, TTY: call.TTY})
	if err != nil {
		call.FailErr(err)
		return
	}
	out := SaveReply{Proposed: p}
	if does, err := m.many(a); err == nil {
		out.Rows, out.Notes = does.Rows, does.notes
	}
	call.Reply(out)
}

// applyMany writes Claude Code's files first, in a worker by the shared-file
// rule, then nestbox's own, which hardly fail; a try after some were written
// goes on with the rest.
func (m *Module) applyMany(a *change.Applying) {
	var args SaveArgs
	_ = json.Unmarshal([]byte(a.Change.Content), &args)
	if a.Progress() != "" { // the values shown were there when it began
		for i := range args.Keys {
			args.Keys[i].Old = nil
		}
		for i := range args.Claude {
			args.Claude[i].Any = true
		}
	}
	p, err := m.many(args)
	if err != nil {
		if a.Progress() != "" {
			a.Fail(err)
			return
		}
		a.Refuse(err)
		return
	}
	if len(p.writes) == 0 {
		m.applyKeys(a, p)
		return
	}
	clk, log := m.c.Clock(), m.c.Log()
	core.Go(m.c, "claude_settings_write", claudeWriteTimeout, p.writes, func(ctx context.Context, ws []ccsettings.Write) ([]string, error) {
		var written []string
		for _, w := range ws {
			if err := ccsettings.Apply(ctx, clk, log, w); err != nil {
				return written, err
			}
			written = append(written, w.Path.String()+" in "+values.Home(w.File.Path))
		}
		return written, nil
	}, func(written []string, err error) {
		wrote(a, written)
		if err != nil {
			a.Fail(err)
			return
		}
		m.applyKeys(a, p)
	})
}

// wrote records what a try has written, for the ones after it.
func wrote(a *change.Applying, what []string) {
	if len(what) == 0 {
		return
	}
	steps := "wrote " + strings.Join(what, ", ")
	if before := a.Progress(); before != "" {
		steps = before + "; " + steps
	}
	a.Step(steps)
}

// applyKeys writes nestbox's own settings of a change of several, a file at a
// time, and arranges what they need.
func (m *Module) applyKeys(a *change.Applying, p *many) {
	before := m.c.Settings()
	m.copies.ChangeID = a.Change.ID
	var err error
	var written []string
	for _, f := range p.files {
		if _, err = m.c.SettingsFiles().Edit(f, p.edit(f)); err != nil {
			break
		}
		written = append(written, f.Name())
	}
	m.copies.ChangeID = ""
	if err != nil {
		wrote(a, written)
	}
	m.effects(m.c.SettingsFiles().Registry().Diff(before, m.c.Settings()), a.Change.ID, false)
	if err != nil {
		a.Fail(err)
		return
	}
	a.Done()
}

// revertMany is the change that puts back every value a change of several
// settings changed; a folder no longer listed is left out.
func (m *Module) revertMany(r confirm.Record) (json.RawMessage, error) {
	var d manyDetails
	if err := json.Unmarshal([]byte(r.Details), &d); err != nil {
		return nil, err
	}
	listed := func(folder string) bool {
		return folder == "" || folder == core.EntryFolder || m.c.Settings().HasFolder(folder)
	}
	var a SaveArgs
	for _, k := range d.Keys {
		if listed(k.Folder) {
			a.Keys = append(a.Keys, KeyEdit{Key: k.Name, Folder: k.Folder, Value: k.Old, Set: &k.New})
		}
	}
	for _, c := range d.Claude {
		if listed(c.Folder) {
			a.Claude = append(a.Claude, ClaudeEdit{Folder: c.Folder, Path: c.Record.Path.String(), Value: c.Record.Before.Raw,
				Any: true, Set: c.Record.Written.Raw})
		}
	}
	if len(a.Keys)+len(a.Claude) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError,
			Message: fmt.Sprintf("Change %s cannot be reverted; its folders are no longer listed.", r.ID)}
	}
	return json.Marshal(a)
}

// manyOutcome is what is true once several settings are changed, with the
// services that restart for them.
func (m *Module) manyOutcome(r confirm.Record) string {
	var d manyDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || len(d.Rows) == 0 {
		return ""
	}
	out := counts(len(d.Rows)) + " were changed."
	if len(d.Rows) == 1 {
		row := d.Rows[0]
		out = row.Key + " is " + strings.TrimSuffix(row.New, " (default)")
		if row.Folder != "" {
			out += " for " + row.Folder
		}
		out += "."
	}
	switch n := len(d.Restarts); n {
	case 0:
	case 1:
		out += " " + d.Restarts[0] + " restarts when it is idle."
	default:
		out += " " + strings.Join(d.Restarts[:n-1], ", ") + " and " + d.Restarts[n-1] + " restart when they are idle."
	}
	// What the modules say, once each, after the folders it is said of; a
	// setting of the host by its key.
	var says []string
	of := map[string][]string{}
	for _, row := range d.Rows {
		folder, name := row.Folder, row.Folder
		if folder == core.EntryFolder {
			folder = ""
		}
		if name == "" {
			name = row.Key
		}
		s := m.c.SettingSays(row.Key, folder)
		if s == "" {
			continue
		}
		if of[s] == nil {
			says = append(says, s)
		}
		if !slices.Contains(of[s], name) {
			of[s] = append(of[s], name)
		}
	}
	for _, s := range says {
		out += " "
		if len(d.Rows) > 1 {
			out += strings.Join(of[s], ", ") + ": "
		}
		out += s
	}
	return out
}

// manyWaiting says why a change of several settings is not applied yet, once
// a try failed.
func manyWaiting(r confirm.Record) string {
	if r.Failures == 0 {
		return ""
	}
	return fmt.Sprintf("Not every setting could be written; nestbox tries again. Run 'nestbox changes show %s' to follow it.", r.ID)
}
