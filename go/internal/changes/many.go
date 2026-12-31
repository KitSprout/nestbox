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
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/wording"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// SaveReply is the change proposed, with what it does as a table's rows.
type SaveReply struct {
	change.Proposed
	Rows  []stored.Row `json:"rows" doc:"the settings it changes"`
	Notes []string     `json:"notes,omitempty" doc:"what else there is to know"`
}

// LookReply is what a change of several settings would do.
type LookReply struct {
	Rows  []stored.Row `json:"rows" doc:"the settings it changes"`
	Notes []string     `json:"notes,omitempty" doc:"what else there is to know"`
	Asks  bool         `json:"asks" doc:"it needs the user's yes"`
}

// look serves what a change of several settings would do.
func (m *Module) look(call *core.Call) {
	var a stored.Many
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	p, err := m.many(a)
	if err != nil {
		call.FailErr(err)
		return
	}
	call.Reply(LookReply{Rows: p.Rows, Notes: p.notes, Asks: p.needsYes()})
}

// needsYes says whether one of the settings asks for the user's yes; every write of
// Claude Code's does.
func (p *many) needsYes() bool { return p.asks || len(p.writes) > 0 }

// many is what a change of several settings does.
type many struct {
	stored.ManyDetails
	files  []settings.File // nestbox's files it edits
	edits  map[settings.File][]func([]byte) ([]byte, error)
	writes []ccsettings.Write
	notes  []string
	asks   bool     // one of nestbox's own needs the user's yes, as every write of Claude Code's does
	also   []string // the folders that read a file it writes without being named, or every folder
	// targets are what it writes, and content the change with every list as it is
	// to be, so that what is applied later is what was shown.
	targets []confirm.Target
	content stored.Many
	hand    *handWork        // of plugin.by_hand; nil for none
	ordered []confirm.Target // the lists among them in which the order counts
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

// leftOut notes the items of a setting that are there already, or are not there.
func (p *many) leftOut(setting, items string) {
	p.note(leftOutText + items + " in " + setting)
}

// many works out a change of several settings from the files as they are now:
// each value checked against its key, and the files, the blacklist and the
// start options as they are once every setting is changed.
func (m *Module) many(a stored.Many) (*many, error) {
	p := &many{edits: map[settings.File][]func([]byte) ([]byte, error){}, content: stored.Many{Changes: slices.Clone(a.Changes)}}
	cur := m.c.Settings()
	seen := map[string]bool{}
	once := func(key, folder string) error {
		id := folder + "\x00" + key
		if seen[id] {
			return stored.Usage(fmt.Sprintf("%s is given twice.", stored.SettingOf(key, folder)))
		}
		seen[id] = true
		return nil
	}
	var targets []target
	since := map[int]string{} // what a revert finds changed since, by target
	items := map[int]string{} // what is added or dropped, by target
	var left [][2]string      // the items that a list has already, or has not
	var none []int            // the parts that change nothing, which are not done later either
	var options []string      // the services whose start options may change; "" for every one
	for i, e := range a.Changes {
		if err := e.Check(); err != nil {
			return nil, err
		}
		if e.Key == "" {
			continue
		}
		sc := e.Setting()
		t, err := m.resolve(sc)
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
		if t.key.Name() == values.KeyByHand {
			does, err := m.byHandPart(p, &p.content.Changes[i], sc)
			if err != nil {
				return nil, err
			}
			if !does {
				none = append(none, i)
			}
			continue
		}
		placed, ok := t.key.(settings.Placed)
		if !ok {
			return nil, stored.Usage(t.key.Name() + " cannot be changed with others; set it by itself.")
		}
		old := placed.Own(cur, t.folder)
		var text string
		var done stored.Done
		if e.Place != nil {
			if e.Place.IfOwn && old == "" {
				continue // it counts once the folder has a list of its own
			}
			text, err = m.placed(t, *e.Place, cur)
			if err == nil && text == values.Text(t.key, cur, t.folder) {
				if !e.Place.IfOwn {
					none = append(none, i)
					p.note(leftOutText + stored.SettingOf(t.key.Name(), t.of()))
				}
				continue
			}
		} else {
			text, done, err = sc.TextOf(t.key, values.Text(t.key, cur, t.folder))
		}
		if err != nil && e.Place != nil {
			return nil, err
		}
		if err != nil && !errors.Is(err, settings.ErrNoItem) {
			return nil, sc.Refused(err, false)
		}
		c := &p.content.Changes[i]
		if sc.Remove {
			c.Value, c.Remove = nil, true
		}
		if len(done.Left) > 0 {
			left = append(left, [2]string{stored.SettingOf(t.key.Name(), t.of()), strings.Join(done.Left, ", ")})
		}
		if err != nil { // the list has every item already, or none
			none = append(none, i)
			continue
		}
		wrote := []confirm.Target{t.written()}
		if sc.ByItems() { // what is left out now is not done later either
			only := sc.Only(done.Items)
			c.Add, c.Drop = only.Add, only.Drop
			wrote = t.writtenItems(done.Items)
		}
		if text == old && !m.leftOut(t) && e.Place == nil { // also a value an earlier try wrote
			none = append(none, i)
			p.note(leftOutText + stored.SettingOf(t.key.Name(), t.of()))
			continue
		}
		if was := stored.TextIn(e.Old); was != nil && *was != old {
			return nil, meanwhile(t.key.Name(), t.folder, values.Listed(values.Text(t.key, cur, t.folder)))
		}
		if !sc.ByItems() && e.Place == nil { // items go into the list as it is then
			c.Old = stored.InJSON(old)
		}
		if e.Set == nil && (e.Place == nil || !e.Place.Undo) { // no revert, which writes back what stood there
			if err := core.SettingRefused(m.c, t.key.Name(), t.of(), values.Text(t.key, cur, t.folder), text); err != nil {
				return nil, stored.Usage(t.key.Name() + ": " + err.Error() + ".")
			}
		}
		if e.Set != nil && !sc.ByItems() && sc.Undoes == nil {
			if err := m.editWaits(t, text); err != nil {
				return nil, err
			}
		}
		if len(p.edits[t.file]) == 0 {
			p.files = append(p.files, t.file)
		}
		edit := t.edit(text)
		if sc.ByItems() {
			edit = m.itemsEdit(sc, t, text)
		} else if sc.Undoes != nil {
			edit = m.undoEdit(sc, t, text)
		}
		if e.Place != nil {
			edit = m.placeEdit(*e.Place, t, text)
		}
		p.edits[t.file] = append(p.edits[t.file], edit)
		p.Keys = append(p.Keys, stored.KeyChange{Folder: t.folder, Path: t.path, Name: t.key.Name(), Old: old, New: text})
		targets, p.targets = append(targets, t), append(p.targets, wrote...)
		if sc.ByItems() {
			items[len(targets)-1] = wording.Items(len(sc.Add) > 0, done.Did)
			if parent := follows(t, cur); parent != "" {
				p.note(m.leavesText(t, parent))
			}
		}
		if set := stored.TextIn(e.Set); set != nil && *set != old {
			since[len(targets)-1] = changedSince(values.Listed(*set))
		}
		p.asks = p.asks || t.key.Confirm() == decl.Confirmed
		if t.key.Effect() == decl.AtRestart || strings.HasPrefix(t.key.Name(), "blacklist.") {
			options = append(options, t.service)
		}
	}
	next, err := m.after(p)
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(p.Keys))
	for i, k := range p.Keys {
		keys[i] = k.Name
	}
	notes, err := core.SettingsNext(m.c, next, keys...)
	if err != nil {
		return nil, stored.Usage(sentence(err))
	}
	for _, n := range notes {
		p.note(n)
	}
	if slices.Contains(options, "") {
		options = []string{""}
	}
	slices.Sort(options)
	for _, s := range slices.Compact(options) {
		if problems := m.startOptionProblems(next, s); len(problems) > 0 {
			return nil, change.Refuse("blacklisted", strings.Join(problems, " "))
		}
	}
	reached := m.reach(cur, next)
	p.Restarts = reached.restarts()
	if names, why := reached.unsure(); len(names) > 0 {
		p.note("It cannot be told now whether " + list(names) + " " + values.Plural(len(names), "restarts", "restart") + ": " + why)
	}
	for i, t := range targets {
		row := stored.Row{Folder: t.of(), Key: t.key.Name(), When: reached.of(t.file, t.folder, t.path).when(t.key.Effect()),
			Items: items[i], Old: values.Listed(values.Text(t.key, cur, t.folder)), New: values.Listed(values.Text(t.key, next, t.folder))}
		if row.Old == row.New { // the value is only written, or only taken out
			if p.Keys[i].Old == "" {
				row.Old += " (default)"
			} else {
				row.New += " (default)"
			}
		}
		row.Old += since[i]
		row.Since = since[i] != ""
		if _, every := m.reaches(t); every != "" {
			row.Says = t.key.Name() + every
			if row.Items == "" {
				row.Says = t.key.Name() + " to " + values.Plain(strings.TrimSuffix(row.New, " (default)")) + every
			}
		}
		if l := m.listChange(t, next); l != nil {
			p.Lists, p.ordered = append(p.Lists, *l), append(p.ordered, t.written())
		}
		p.Rows = append(p.Rows, row)
		for _, n := range append(modeNotes(t, p.Keys[i].New), startNotes(t, p.Keys[i].Old, p.Keys[i].New)...) {
			p.note(n)
		}
	}
	for i, e := range a.Changes {
		if e.Path == "" {
			continue
		}
		cc := e.Claude()
		p.content.Changes[i].Target, p.content.Changes[i].Folder = cc.Target, cc.Folder
		if err := once(e.Path, cc.Target+" "+cc.Of()); err != nil {
			return nil, err
		}
		does, err := m.claudeEdit(p, &p.content.Changes[i], cc, next)
		if err != nil {
			return nil, err
		}
		if !does {
			none = append(none, i)
		}
	}
	for _, i := range slices.Backward(slices.Sorted(slices.Values(none))) {
		p.content.Changes = slices.Delete(p.content.Changes, i, i+1)
	}
	for _, l := range left {
		p.leftOut(l[0], l[1])
	}
	order := append([]string{"", core.EntryFolder}, cur.Folders()...)
	slices.SortStableFunc(p.Rows, func(x, y stored.Row) int { return slices.Index(order, x.Folder) - slices.Index(order, y.Folder) })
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
			return nil, stored.Usage(err.Error())
		}
		raw[f] = out
	}
	next, rep := m.copies.Read(raw)
	if next == nil {
		return nil, change.Refuse("change_invalid", "The change is refused: "+problemsText(rep.Problems))
	}
	return next, nil
}

// claudeEdit adds one Claude Code setting to p, the part e as cc; next are
// nestbox's settings once p is applied. It says whether the setting changes, and
// leaves of its items those that do something.
func (m *Module) claudeEdit(p *many, e *stored.Part, cc stored.Claude, next *settings.Set) (does bool, err error) {
	folder := cc.Of()
	now, err := m.claudeOwn(cc)
	valueOf := func(raw json.RawMessage) ccsettings.Value { return ccsettings.Value{Present: len(raw) > 0, Raw: raw} }
	since := ""
	if err != nil {
		return false, err
	}
	if len(e.Old) > 0 {
		was := now.Equal(valueOf(e.Old)) || string(e.Old) == "null" && !now.Present
		wanted := (len(e.Value) > 0 || e.Remove) && now.Equal(valueOf(e.Value)) // one that an earlier try wrote
		if !was && !wanted {
			return false, meanwhile(e.Path, folder, wording.CellNow(now))
		}
	}
	if len(cc.Add)+len(cc.Drop) == 0 { // items go into the list as it is then
		if e.Old = now.Raw; !now.Present {
			e.Old = json.RawMessage("null")
		}
	}
	if e.Any && !now.Equal(valueOf(e.Set)) {
		since = changedSince(wording.Cell(valueOf(e.Set)))
	}
	w, others, err := m.planWrite(cc, next, e.Any)
	if errors.Is(err, ccsettings.ErrNoChange) {
		if all := append(slices.Clip(cc.Add), cc.Drop...); len(all) > 0 {
			p.leftOut(stored.SettingOf(e.Path, folder), wording.ItemsText(all))
		} else {
			p.note(leftOutText + stored.SettingOf(e.Path, folder))
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch w.Op {
	case ccsettings.OpAddItem:
		e.Add = w.Items
	case ccsettings.OpRemoveItem:
		e.Drop = w.Items
	}
	when := "now"
	if wording.Timing(w.Path, w.Op) == "to new sessions" {
		when = "in new sessions"
	}
	same := slices.IndexFunc(p.writes, func(x ccsettings.Write) bool {
		return x.File.Path == w.File.Path && x.Path.String() == w.Path.String()
	})
	if same < 0 {
		p.writes = append(p.writes, w)
		p.targets = append(p.targets, claudeTargets(w)...)
		written := stored.ClaudeWrite{Folder: folder, Record: w.Record()}
		if cc.Target != "entry" && (cc.Target != "local" || cc.Folder == core.EntryFolder) {
			written.Target = cc.Target
		}
		p.Claude = append(p.Claude, written)
	} else if !p.writes[same].After.Equal(w.After) {
		return false, stored.Usage(fmt.Sprintf("%s and %s share %s, which holds one %s for both; give them the same value.",
			p.Claude[same].Folder, folder, values.Home(w.File.Path), e.Path))
	}
	row := stored.Row{Folder: folder, Key: e.Path, Old: wording.Cell(w.Before) + since, New: wording.Cell(w.After), When: when}
	if w.Op == ccsettings.OpAddItem || w.Op == ccsettings.OpRemoveItem {
		row.Items = wording.Items(w.Op == ccsettings.OpAddItem, wording.Shown(w.Items))
		if len(w.Left) > 0 {
			p.leftOut(stored.SettingOf(e.Path, folder), wording.ItemsText(w.Left))
		}
	}
	row.Since = since != ""
	if key := w.Path.String(); strings.HasPrefix(key+".", "permissions.") {
		row.Says = stored.SettingOf(key, folder) + " " + wording.Permission(w)
	}
	p.Rows = append(p.Rows, row)
	if same >= 0 {
		return true, nil // its file is named already
	}
	note := wording.FileRow(w, cc.Target == "shared") + ", which sessions you start by hand read too"
	if len(others) > 0 {
		note += "; it is also the file of " + strings.Join(others, ", ")
	}
	if cc.Target == "user" {
		others = []string{"every folder"}
	}
	for _, o := range others {
		if !slices.Contains(p.also, o) {
			p.also = append(p.also, o)
		}
	}
	p.note(note)
	if w.NoEffect != "" {
		p.note("No effect: " + w.NoEffect)
	}
	return true, nil
}

// claudeOwnOf is the file a Claude Code setting of a folder is written into,
// its local file or the entry's own, and what it holds at the key.
func (m *Module) claudeOwnOf(short, key string) (string, ccsettings.Value, error) {
	cc := stored.Part{Folder: short, Path: key}.Claude()
	f, _, err := m.file(cc)
	if err != nil {
		return "", ccsettings.Value{}, err
	}
	own, err := m.claudeOwn(cc)
	return f.Path, own, err
}

// claudeOwn is what the file a write targets holds now at its key.
func (m *Module) claudeOwn(cc stored.Claude) (ccsettings.Value, error) {
	f, _, err := m.file(cc)
	if err != nil {
		return ccsettings.Value{}, err
	}
	path, err := ccsettings.ParsePath(cc.Path)
	if err != nil {
		return ccsettings.Value{}, stored.Usage(err.Error())
	}
	content, err := ccsettings.Read(f)
	if err != nil {
		return ccsettings.Value{}, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", values.Home(f.Path), err))
	}
	v, err := content.Get(content.Find(path))
	if err != nil {
		return ccsettings.Value{}, change.Refuse("settings_file_invalid", fmt.Sprintf("%s is not valid JSON or not an object; "+
			"nothing was changed: %v", values.Home(f.Path), err))
	}
	return v, nil
}

func changedSince(set string) string { return " (changed since; it was set to " + set + ")" }

// meanwhile refuses a change made from a value that is no longer there.
// now is "" where what is there is not to be told.
func meanwhile(key, folder, now string) error {
	if now == "" {
		return change.Refuse("changed_since", stored.SettingOf(key, folder)+" was changed meanwhile; nothing was changed.")
	}
	return change.Refuse("changed_since", fmt.Sprintf("%s was changed meanwhile and is %s now; nothing was changed.", stored.SettingOf(key, folder), now))
}

// counts is "1 setting", "3 settings".
func counts(n int) string { return values.Counted(n, [2]string{"setting", "settings"}) }

// summary says in one sentence which settings change, with their values where those
// fit, and whom else they reach.
func (p *many) summary() string {
	begins := "Change " + counts(len(p.Rows))
	if len(p.also) > 0 {
		begins += ", also for " + values.Names(p.also)
	}
	short, names := []string{}, []string{}
	since := 0
	var must []string
	for _, r := range p.Rows {
		name := stored.SettingOf(r.Key, r.Folder)
		if r.Since {
			since++
		}
		if r.Says != "" {
			short, must = append(short, r.Says), append(must, r.Says)
			continue
		}
		names = append(names, name)
		if r.Items != "" {
			short = append(short, name+" "+r.Items)
		} else if to := strings.TrimSuffix(r.New, " (default)"); to == "-" {
			short = append(short, name+" to unset")
		} else {
			short = append(short, name+" to "+values.Plain(to))
		}
	}
	ends := "."
	if since > 0 {
		ends = "; " + values.Counted(since, [2]string{"setting was", "settings were"}) + " changed since."
	}
	if whole := begins + ": " + strings.Join(short, ", ") + ends; wording.Fits(whole) {
		return whole
	}
	return begins + ": " + values.NamesOf(must, names) + ends
}

// planMany plans a change of several settings. It asks once for all of them, where one
// of them needs the yes.
func (m *Module) planMany(r change.PlanRequest) (change.Plan, error) {
	var a stored.Many
	if err := json.Unmarshal(r.Content, &a); err != nil {
		return change.Plan{}, stored.Usage("The content of a change of several settings does not read: " + err.Error())
	}
	if len(a.Changes) == 0 {
		return change.Plan{}, stored.Usage("A change of several settings needs them in changes.")
	}
	p, err := m.many(a)
	if err != nil {
		return change.Plan{}, err
	}
	if len(p.Rows) == 0 && r.RevertOf != "" {
		return change.Plan{}, stored.Usage("Everything that " + r.RevertOf + " changed is as it was before already; there is nothing to undo.")
	}
	if len(p.Rows) == 0 {
		return change.Plan{}, stored.Usage("Nothing would change; every setting has the value given already.")
	}
	what, lines := make([]string, len(p.Rows)), make([]string, len(p.Rows))
	folders := []string{}
	for i, row := range p.Rows {
		what[i], lines[i] = row.String(), row.Text()
		if !slices.Contains(folders, row.Folder) {
			folders = append(folders, row.Folder)
		}
	}
	n := counts(len(lines))
	var diffs []string
	for _, w := range p.writes {
		diffs = append(diffs, values.Home(w.File.Path)+":\n"+w.Diff)
	}
	out := change.Plan{Target: n, What: n + ": " + strings.Join(what, "; "), Diff: strings.Join(diffs, ""),
		Sentence: p.summary(), Lines: append(lines, p.notes...), Targets: p.targets, Content: p.content, NeedsConfirm: p.needsYes(), Details: p.ManyDetails}
	if inSession(r.Caller) && len(p.Lists) > 0 {
		ofSession(out.Targets, p.ordered, r.Caller)
		if sentence, lines, short, ok := m.listsText(p); ok {
			out.Sentence, out.Lines, out.Short = sentence, lines, short
			if short {
				out.What = sentence
			}
		}
	}
	if len(folders) == 1 {
		out.Folder = folders[0]
		out.Target = map[string]string{"": "the host", core.EntryFolder: "the entry"}[folders[0]]
		if out.Target == "" {
			out.Target = "folder " + folders[0]
		}
	}
	if len(p.Rows) == 1 && len(p.Keys) == 1 {
		out.Old, out.New = p.Keys[0].Old, p.Keys[0].New
	}
	if len(p.Rows) == 1 && p.Hand != nil {
		out.Old, out.New = p.Hand.Old, p.Hand.New
	}
	return out, nil
}

// save serves the change of several settings: the change proposed, and what
// it does row by row.
func (m *Module) save(call *core.Call) {
	var a stored.Many
	var given json.RawMessage
	if err := errors.Join(call.Args(&given), call.Args(&a)); err != nil {
		call.FailErr(err)
		return
	}
	does, unfit := m.many(a) // before it is proposed, which can apply it
	p, err := m.c.Changes().Propose(change.Proposal{Kind: KindMany, Content: given, Caller: call.Caller, TTY: call.TTY})
	if err != nil {
		call.FailErr(err)
		return
	}
	out := SaveReply{Proposed: p}
	if unfit == nil {
		out.Rows, out.Notes = does.Rows, does.notes
		// Below the settings the menu says all that the change's text says, such as
		// which change it replaces.
		if _, rows := confirm.Split(p.Statement); len(rows) > len(does.Rows) {
			out.Notes = rows[len(does.Rows):]
		}
	}
	call.Reply(out)
}

// applyMany writes Claude Code's files first, in a worker by the shared-file
// rule, then has Claude Code's commands write what is theirs, then writes nestbox's
// own, which hardly fail; a try after some were written goes on with the rest.
func (m *Module) applyMany(a *change.Applying) {
	var args stored.Many
	_ = json.Unmarshal([]byte(a.Change.Content), &args)
	var was stored.ManyDetails
	_ = json.Unmarshal([]byte(a.Change.Details), &was)
	again := a.Progress() != "" || was.Hand != nil && was.Hand.Begun
	if again { // the values shown were there when it began
		for i, c := range args.Changes {
			args.Changes[i].Old, args.Changes[i].Any = nil, c.Path != "" || c.Key == values.KeyByHand && was.Hand != nil && was.Hand.Begun
		}
	}
	m.placedAlready(&args, was, again)
	p, err := m.many(args)
	if err != nil {
		if again {
			a.Fail(err)
			return
		}
		a.Refuse(err)
		return
	}
	d := m.found(a.Change, p.ManyDetails, again)
	old, now := "", ""
	if len(d.Rows) == 1 && len(d.Keys) == 1 {
		old, now = d.Keys[0].Old, d.Keys[0].New
	}
	if len(d.Rows) == 1 && d.Hand != nil {
		old, now = d.Hand.Old, d.Hand.New
	}
	// What was there before the commands is recorded with what they may have done.
	begun := func() {
		if p.hand != nil && !d.Hand.Begun {
			hand := *d.Hand
			hand.Begun, d.Hand = true, &hand
			a.Wrote(old, now, d)
		}
	}
	rest := func() {
		if p.hand == nil {
			m.applyKeys(a, p)
			return
		}
		begun()
		m.runByHand(a, *p.hand, func() { m.applyKeys(a, p) })
	}
	a.Wrote(old, now, d)
	if len(p.writes) == 0 {
		rest()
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
		did(a, "wrote", written)
		if err != nil {
			a.Fail(err)
			return
		}
		rest()
	})
}

// found is what a change of several settings does, with each value before as this try
// finds it. What it finds done already keeps what was recorded of it where an earlier
// try did it: one that wrote something, or whose end could not be recorded, so that
// the value is the recorded one.
func (m *Module) found(r confirm.Record, d stored.ManyDetails, again bool) stored.ManyDetails {
	var was stored.ManyDetails
	if json.Unmarshal([]byte(r.Details), &was) != nil {
		return d
	}
	keep := func(folder, key string) {
		for _, row := range was.Rows {
			if row.Folder == folder && row.Key == key {
				d.Rows = append(d.Rows, row)
			}
		}
	}
	for _, k := range was.Keys {
		if slices.ContainsFunc(d.Keys, func(o stored.KeyChange) bool { return o.Folder == k.Folder && o.Name == k.Name }) {
			continue
		}
		declared, ok := values.KeyNamed(m.c, k.Name)
		placed, is := declared.(settings.Placed)
		if again || ok && is && placed.Own(m.c.Settings(), k.Folder) == k.New {
			d.Keys = append(d.Keys, k)
			for _, l := range was.Lists {
				if l.Key == k.Name && (l.Folder == k.Folder || l.Folder == core.EntryFolder) {
					d.Lists = append(d.Lists, l)
				}
			}
			folder := k.Folder
			if ok && declared.Scope() == decl.Entry {
				folder = core.EntryFolder
			}
			keep(folder, k.Name)
		}
	}
	for _, c := range was.Claude {
		if slices.ContainsFunc(d.Claude, func(o stored.ClaudeWrite) bool {
			return o.Record.File == c.Record.File && o.Record.Path.String() == c.Record.Path.String()
		}) {
			continue
		}
		content, err := ccsettings.Read(ccsettings.File{Path: c.Record.File})
		if err != nil {
			continue
		}
		if v, err := content.Get(c.Record.Path); again || err == nil && v.Equal(c.Record.Written) {
			d.Claude = append(d.Claude, c)
			keep(c.Folder, c.Record.Path.String())
		}
	}
	if h := was.Hand; h != nil && h.Begun {
		// Its row is that of the first try, which found what was there.
		d.Rows = slices.DeleteFunc(d.Rows, func(r stored.Row) bool { return r.Folder == "" && r.Key == values.KeyByHand })
		keep("", values.KeyByHand)
		d.Hand = h
	}
	for _, s := range was.Restarts {
		if again && !slices.Contains(d.Restarts, s) {
			d.Restarts = append(d.Restarts, s)
		}
	}
	return d
}

// storedMany takes up a change of several settings that an earlier build stored:
// what it added to a list of Claude Code's, or took out, was one item, a list too.
func storedMany(r *confirm.Record) {
	var a stored.Many
	var was struct {
		Changes []struct{ Add, Drop json.RawMessage }
	}
	if byItem(*r) || json.Unmarshal([]byte(r.Content), &a) != nil || json.Unmarshal([]byte(r.Content), &was) != nil {
		return
	}
	nested := false
	for i, c := range was.Changes {
		if a.Changes[i].Path != "" && decl.IsList(c.Add) {
			a.Changes[i].Add, nested = decl.Items{c.Add}, true
		}
		if a.Changes[i].Path != "" && decl.IsList(c.Drop) {
			a.Changes[i].Drop, nested = decl.Items{c.Drop}, true
		}
	}
	if nested {
		r.Content = stored.AsJSON(a)
	}
}

// did records what a try has written or run, for the ones after it.
func did(a *change.Applying, verb string, what []string) {
	if len(what) == 0 {
		return
	}
	steps := verb + " " + strings.Join(what, ", ")
	if before := a.Progress(); before != "" {
		steps = before + "; " + steps
	}
	a.Step(steps)
}

// applyKeys writes nestbox's own settings of a change of several, a file at a
// time, and arranges what they need.
func (m *Module) applyKeys(a *change.Applying, p *many) {
	if err := m.listsHold(p); err != nil && a.Progress() == "" { // before anything is written
		a.Refuse(err)
		return
	}
	before, keep := m.c.Settings(), m.keepUnshown(a)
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
		did(a, "wrote", written)
	}
	m.effects(before, true, a.Change.ID, false)
	keep()
	if err != nil {
		a.Fail(err)
		return
	}
	m.answerLists(a)
	a.Done()
}

// itemsBack takes back the items that a change of several settings added to a list, or
// dropped from it, where the list has become another one since; else false, with what the
// value before is put back over, if the change was one of items.
func (m *Module) itemsBack(did stored.Many, k stored.KeyChange) (stored.Part, bool) {
	for _, p := range did.Changes {
		sc, items := p.Setting().AsItems()
		if p.Key == "" || !items {
			continue
		}
		t, err := m.resolve(sc)
		if err != nil || t.key.Name() != k.Name || t.folder != k.Folder {
			continue
		}
		placed, ok := t.key.(settings.Placed)
		if !ok {
			return stored.Part{}, false
		}
		back, ok := undone(t.key, sc, k.Old, k.New)
		if !ok { // the folder had no list of its own before
			back.Add, back.Drop = sc.Drop, sc.Add
		}
		if placed.Own(m.c.Settings(), t.folder) == k.New {
			return stored.Part{Undoes: &stored.Undoes{Left: k.New, Add: back.Add, Drop: back.Drop, Stood: back.Stood}}, false
		}
		return stored.Part{Key: p.Key, Folder: p.Folder, Add: back.Add, Drop: back.Drop, Stood: back.Stood}, true
	}
	return stored.Part{}, false
}

// claudeItemsBack is itemsBack for a list of Claude Code's.
func (m *Module) claudeItemsBack(did stored.Many, c stored.ClaudeWrite) (stored.Part, bool) {
	for _, p := range did.Changes {
		cc := p.Claude()
		if p.Path == "" || len(cc.Add)+len(cc.Drop) == 0 || cc.Of() != c.Folder {
			continue
		}
		f, _, err := m.file(cc)
		path, errPath := ccsettings.ParsePath(cc.Path)
		if err != nil || errPath != nil || f.Path != c.Record.File || path.String() != c.Record.Path.String() {
			continue
		}
		if now, err := m.claudeOwn(cc); err != nil || now.Equal(c.Record.Written) {
			return stored.Part{}, false
		}
		back := stored.Part{Target: cc.Target, Folder: cc.Folder, Path: cc.Path, Add: c.Record.Did(false, cc.Drop), Drop: c.Record.Did(true, cc.Add)}
		return back, len(back.Add)+len(back.Drop) > 0
	}
	return stored.Part{}, false
}

// revertMany is the change that puts back every value a change of several
// settings changed; a folder no longer listed is left out.
func (m *Module) revertMany(r confirm.Record) (json.RawMessage, error) {
	var d stored.ManyDetails
	if err := json.Unmarshal([]byte(r.Details), &d); err != nil {
		return nil, err
	}
	listed := func(folder string) bool {
		return folder == "" || folder == core.EntryFolder || m.c.Settings().HasFolder(folder)
	}
	var a, did stored.Many
	_ = json.Unmarshal([]byte(r.Content), &did)
	for _, k := range d.Keys {
		if back, ok := m.placeBack(r, did, d, k); ok && listed(k.Folder) {
			a.Changes = append(a.Changes, back)
		} else if items, ok := m.itemsBack(did, k); ok && listed(k.Folder) {
			a.Changes = append(a.Changes, items)
		} else if listed(k.Folder) {
			back := stored.Part{Key: k.Name, Folder: k.Folder, Remove: k.Old == "", Set: stored.InJSON(k.New), Undoes: items.Undoes}
			if !back.Remove {
				back.Value = stored.InJSON(k.Old)
			}
			a.Changes = append(a.Changes, back)
		}
	}
	if d.Hand != nil {
		back := revertByHand(*d.Hand)
		a.Changes = append(a.Changes, stored.Part{Key: back.Key, Value: stored.InJSON(*back.Value), Back: back.Back, Set: stored.InJSON(d.Hand.New)})
	}
	for _, c := range d.Claude {
		if back, ok := m.claudeItemsBack(did, c); ok && listed(c.Folder) {
			a.Changes = append(a.Changes, back)
		} else if listed(c.Folder) {
			a.Changes = append(a.Changes, stored.Part{Target: c.Target, Folder: c.Folder, Path: c.Record.Path.String(), Value: c.Record.Before.Raw,
				Remove: !c.Record.Before.Present, Any: true, Set: c.Record.Written.Raw})
		}
	}
	if len(d.Rows) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: fmt.Sprintf("Change %s changed nothing, so there is nothing to undo.", r.ID)}
	}
	if len(a.Changes) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError,
			Message: fmt.Sprintf("Change %s cannot be undone, since its folders are no longer listed; there is nothing left to put back.", r.ID)}
	}
	return json.Marshal(a)
}

// manyOutcome is what is true once several settings are changed, with the
// services that restart for them.
func (m *Module) manyOutcome(r confirm.Record) string {
	var d stored.ManyDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil {
		return ""
	}
	if len(d.Rows) == 0 {
		return "Every setting was as asked for already."
	}
	if d.Answer != "" {
		return d.Answer
	}
	out := counts(len(d.Rows)) + " were changed."
	if len(d.Rows) == 1 {
		row := d.Rows[0]
		out = row.Key + " is " + strings.TrimSuffix(row.New, " (default)")
		if row.Folder != "" {
			out += " for " + row.Folder
		}
		out += "."
		if s := m.followsAgain(stored.Setting{Key: row.Key, Folder: row.Folder}, strings.TrimSuffix(row.New, " (default)")); s != "" {
			out = s
		}
	}
	if text := restartText(d.Restarts); text != "" {
		out += " " + text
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
	return m.withUnshown(out, r)
}

// manyWaiting says why a change of several settings is not applied yet, once
// a try failed.
func manyWaiting(r confirm.Record) string {
	if r.Failures == 0 {
		return ""
	}
	return fmt.Sprintf("Not every setting could be written; nestbox tries again. Run 'nestbox changes show %s' to follow it.", r.ID)
}
