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
	"nestbox/internal/settings"
)

// ManyContent is the content of several settings changed as one change: nestbox's
// own and Claude Code's of the entry and of folders.
type ManyContent struct {
	Changes []Part `json:"changes" doc:"the settings: each with the fields of setting, or with those of claude_setting"`
}

// Part is one setting among them, with the fields of its kind: Key names one of
// nestbox's own, Path one of Claude Code's.
type Part struct {
	Key    string          `json:"key,omitempty" doc:"a nestbox setting"`
	Target string          `json:"target,omitempty" doc:"the file of a Claude Code setting" is:"user, entry, local or shared"`
	Folder string          `json:"folder,omitempty" doc:"the folder whose setting it is"`
	Path   string          `json:"key_path,omitempty" doc:"a Claude Code setting"`
	Value  json.RawMessage `json:"value,omitempty" doc:"the new value: of a nestbox setting a text, of Claude Code's JSON"`
	Remove bool            `json:"remove,omitempty" doc:"take the value out"`
	Add    decl.Items      `json:"add,omitempty" doc:"what to add to a list" is:"an item, or a list of several"`
	Drop   decl.Items      `json:"drop,omitempty" doc:"what to take out of a list" is:"an item, or a list of several"`
	// Old, when given, is what the setting's own place held when the user looked:
	// of nestbox's own a text as its file writes it, "" for nothing, of Claude
	// Code's the value, null for nothing. The change is refused when the place holds
	// something else.
	Old json.RawMessage `json:"old,omitempty" set:"command"`
	// Any takes the value of a Claude Code setting whatever the file holds now; Set,
	// for a revert, is what the change undone set.
	Any bool            `json:"any,omitempty" set:"nestbox"`
	Set json.RawMessage `json:"set,omitempty" set:"nestbox"`
}

// textIn is the text that a JSON value holds, or the value as it is written where
// it is no text; nil for none.
func textIn(raw json.RawMessage) *string {
	if len(raw) == 0 {
		return nil
	}
	s := string(raw)
	_ = json.Unmarshal(raw, &s)
	return &s
}

func inJSON(text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return b
}

// setting is the part as a change of one nestbox setting.
func (p Part) setting() SettingContent {
	return SettingContent{Key: p.Key, Folder: p.Folder, Value: textIn(p.Value), Remove: p.Remove, Add: p.Add, Drop: p.Drop}.normal()
}

// claude is the part as a change of one Claude Code setting. Among several the
// entry named as a folder means its own file, as in the menu.
func (p Part) claude() ClaudeContent {
	if p.Target == "" && p.Folder == core.EntryFolder {
		p.Target = "entry"
	}
	return ClaudeContent{Target: p.Target, Folder: p.Folder, Path: p.Path, Value: p.Value, Remove: p.Remove, Add: p.Add, Drop: p.Drop}.normal()
}

// check refuses a part that names no setting, or one of both sorts.
func (p Part) check() error {
	switch {
	case (p.Key == "") == (p.Path == ""):
		return usage("Each of the changes names one setting, by key or by key_path.")
	case p.Key != "" && p.Target != "":
		return usage(p.Key + " is a nestbox setting, which has no target.")
	case p.Key != "":
		return p.setting().check()
	}
	return p.claude().check(false)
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
	// Items says what a change of items does to the list.
	Items string `json:"items,omitempty" doc:"the items that it adds or takes out"`
	// says is the setting in the summary, where its name alone does not do: it is
	// never counted away there. since says that somebody changed it meanwhile.
	says  string
	since bool
}

// text is the row in the text that is asked about.
func (r SaveRow) text() string {
	word := func(v string) string {
		if v == "-" {
			return "unset"
		}
		return values.Plain(v)
	}
	if r.Items != "" {
		return fmt.Sprintf("%s: %s, %s", settingOf(r.Key, r.Folder), r.Items, r.When)
	}
	return fmt.Sprintf("%s: from %s to %s, %s", settingOf(r.Key, r.Folder), word(r.Old), word(r.New), r.When)
}

func (r SaveRow) String() string {
	of := ""
	if r.Folder != "" {
		of = r.Folder + ": "
	}
	if r.Items != "" {
		return fmt.Sprintf("%s%s: %s, %s", of, r.Key, r.Items, r.When)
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
	Target string            `json:"target,omitempty"` // "" for the entry's own file or a folder's local one
	Record ccsettings.Record `json:"record"`
}

// many is what a change of several settings does.
type many struct {
	manyDetails
	files  []settings.File // nestbox's files it edits
	edits  map[settings.File][]func([]byte) ([]byte, error)
	writes []ccsettings.Write
	notes  []string
	also   []string // the folders that read a file it writes without being named, or every folder
	// targets are what it writes, and content the change with every list as it is
	// to be, so that what is applied later is what was shown.
	targets []confirm.Target
	content ManyContent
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
	p.note("Left out, as nothing changes: " + items + " in " + setting)
}

// many works out a change of several settings from the files as they are now:
// each value checked against its key, and the files, the blacklist and the
// start options as they are once every setting is changed.
func (m *Module) many(a ManyContent) (*many, error) {
	p := &many{edits: map[settings.File][]func([]byte) ([]byte, error){}, content: ManyContent{Changes: slices.Clone(a.Changes)}}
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
	items := map[int]string{} // what is added or dropped, by target
	var left [][2]string      // the items that a list has already, or has not
	var none []int            // the parts that change nothing, which are not done later either
	var reached []string      // the services whose start options may change; "" for every one
	for i, e := range a.Changes {
		if err := e.check(); err != nil {
			return nil, err
		}
		if e.Key == "" {
			continue
		}
		sc := e.setting()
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
		placed, ok := t.key.(settings.Placed)
		if !ok {
			return nil, usage(t.key.Name() + " cannot be changed with others; set it by itself.")
		}
		old := placed.Own(cur, t.folder)
		text, done, err := sc.textOf(t.key, values.Text(t.key, cur, t.folder))
		if err != nil && !errors.Is(err, settings.ErrNoItem) {
			return nil, usage(err.Error())
		}
		c := &p.content.Changes[i]
		if sc.Remove {
			c.Value, c.Remove = nil, true
		}
		if len(done.left) > 0 {
			left = append(left, [2]string{settingOf(t.key.Name(), t.of()), strings.Join(done.left, ", ")})
		}
		if err != nil { // the list has every item already, or none
			none = append(none, i)
			continue
		}
		wrote := []confirm.Target{t.written()}
		if sc.items() { // what is left out now is not done later either
			only := sc.only(done.items)
			c.Add, c.Drop = only.Add, only.Drop
			wrote = t.writtenItems(done.items)
		}
		if text == old && !m.leftOut(t) { // also a value an earlier try wrote
			none = append(none, i)
			p.note("Left out, as nothing changes: " + settingOf(t.key.Name(), t.of()))
			continue
		}
		if was := textIn(e.Old); was != nil && *was != old {
			return nil, meanwhile(t.key.Name(), t.folder, values.Listed(values.Text(t.key, cur, t.folder)))
		}
		if len(p.edits[t.file]) == 0 {
			p.files = append(p.files, t.file)
		}
		edit := t.edit(text)
		if sc.items() {
			edit = m.itemsEdit(sc, t, text)
		}
		p.edits[t.file] = append(p.edits[t.file], edit)
		p.Keys = append(p.Keys, keyChange{Folder: t.folder, Path: t.path, Name: t.key.Name(), Old: old, New: text})
		targets, p.targets = append(targets, t), append(p.targets, wrote...)
		if sc.items() {
			items[len(targets)-1] = itemsDoneText(len(sc.Add) > 0, done.did)
		}
		if set := textIn(e.Set); set != nil && *set != old {
			since[len(targets)-1] = changedSince(values.Listed(*set))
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
		row := SaveRow{Folder: t.of(), Key: t.key.Name(), When: m.whenOf(t, p, cur, next),
			Items: items[i], Old: values.Listed(values.Text(t.key, cur, t.folder)), New: values.Listed(values.Text(t.key, next, t.folder))}
		if row.Old == row.New { // the value is only written, or only taken out
			if p.Keys[i].Old == "" {
				row.Old += " (default)"
			} else {
				row.New += " (default)"
			}
		}
		row.Old += since[i]
		row.since = since[i] != ""
		if _, every := m.reaches(t); every != "" {
			row.says = t.key.Name() + every
			if row.Items == "" {
				row.says = t.key.Name() + " to " + values.Plain(strings.TrimSuffix(row.New, " (default)")) + every
			}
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
		cc := e.claude()
		p.content.Changes[i].Target, p.content.Changes[i].Folder = cc.Target, cc.Folder
		if err := once(e.Path, cc.Target+" "+cc.of()); err != nil {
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
	slices.SortStableFunc(p.Rows, func(x, y SaveRow) int { return slices.Index(order, x.Folder) - slices.Index(order, y.Folder) })
	return p, nil
}

// permissionText says what a write does to a setting of the permissions, for a
// sentence.
func permissionText(w ccsettings.Write) string {
	key := w.Path.String()
	named := func(items []json.RawMessage) string {
		count, names := listNames(key, items)
		if names != "" {
			count += " (" + names + ")"
		}
		return count
	}
	switch w.Op {
	case ccsettings.OpAddItem:
		return "adds " + named(w.Items)
	case ccsettings.OpRemoveItem:
		return "drops " + named(w.Items)
	case ccsettings.OpRemove:
		if items, ok := itemsIn(w.Before); ok && len(items) > 0 {
			return "taken out with " + named(items)
		}
		return "taken out"
	}
	if group, ok := membersOf(w.After); ok && len(group) > 0 {
		return "to " + groupText(w.Path, w.Before, w.After)
	}
	if items, ok := itemsIn(w.After); ok {
		return "to " + named(items) + droppedText(key, w.Before, w.After)
	}
	value, _ := values.Short(values.Shown(w.Value))
	return "to " + value
}

// itemsDoneText says in a row which items a change adds or drops.
func itemsDoneText(add bool, did []string) string {
	if add {
		return "add " + strings.Join(did, ", ")
	}
	return "drop " + strings.Join(did, ", ")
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

// claudeEdit adds one Claude Code setting to p, the part e as cc; next are
// nestbox's settings once p is applied. It says whether the setting changes, and
// leaves of its items those that do something.
func (m *Module) claudeEdit(p *many, e *Part, cc ClaudeContent, next *settings.Set) (does bool, err error) {
	folder := cc.of()
	now, err := m.claudeOwn(cc)
	valueOf := func(raw json.RawMessage) ccsettings.Value { return ccsettings.Value{Present: len(raw) > 0, Raw: raw} }
	since := ""
	switch {
	case err != nil:
		return false, err
	case !e.Any && len(e.Old) > 0:
		was := now.Equal(valueOf(e.Old)) || string(e.Old) == "null" && !now.Present
		wanted := (len(e.Value) > 0 || e.Remove) && now.Equal(valueOf(e.Value)) // one that an earlier try wrote
		if !was && !wanted {
			return false, meanwhile(e.Path, folder, claudeCell(now))
		}
	case e.Any && !now.Equal(valueOf(e.Set)):
		since = changedSince(claudeCell(valueOf(e.Set)))
	}
	w, others, err := m.planWrite(cc, next)
	if errors.Is(err, ccsettings.ErrNoChange) {
		if all := append(slices.Clip(cc.Add), cc.Drop...); len(all) > 0 {
			p.leftOut(settingOf(e.Path, folder), itemsText(all))
		} else {
			p.note("Left out, as nothing changes: " + settingOf(e.Path, folder))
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
	if claudeTiming(w.Path, w.Op) == "to new sessions" {
		when = "in new sessions"
	}
	same := slices.IndexFunc(p.writes, func(x ccsettings.Write) bool {
		return x.File.Path == w.File.Path && x.Path.String() == w.Path.String()
	})
	if same < 0 {
		p.writes = append(p.writes, w)
		p.targets = append(p.targets, claudeTargets(w)...)
		written := claudeWrite{Folder: folder, Record: w.Record()}
		if cc.Target != "entry" && (cc.Target != "local" || cc.Folder == core.EntryFolder) {
			written.Target = cc.Target
		}
		p.Claude = append(p.Claude, written)
	} else if !p.writes[same].After.Equal(w.After) {
		return false, usage(fmt.Sprintf("%s and %s share %s, which holds one %s for both; give them the same value.",
			p.Claude[same].Folder, folder, values.Home(w.File.Path), e.Path))
	}
	row := SaveRow{Folder: folder, Key: e.Path, Old: claudeCell(w.Before) + since, New: claudeCell(w.After), When: when}
	if w.Op == ccsettings.OpAddItem || w.Op == ccsettings.OpRemoveItem {
		row.Items = itemsDoneText(w.Op == ccsettings.OpAddItem, shown(w.Items))
		if len(w.Left) > 0 {
			p.leftOut(settingOf(e.Path, folder), itemsText(w.Left))
		}
	}
	row.since = since != ""
	if key := w.Path.String(); strings.HasPrefix(key+".", "permissions.") {
		row.says = settingOf(key, folder) + " " + permissionText(w)
	}
	p.Rows = append(p.Rows, row)
	if same >= 0 {
		return true, nil // its file is named already
	}
	note := fileRow(w, cc.Target == "shared") + ", which sessions you start by hand read too"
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
	cc := Part{Folder: short, Path: key}.claude()
	f, _, err := m.file(cc)
	if err != nil {
		return "", ccsettings.Value{}, err
	}
	own, err := m.claudeOwn(cc)
	return f.Path, own, err
}

// claudeOwn is what the file a write targets holds now at its key.
func (m *Module) claudeOwn(cc ClaudeContent) (ccsettings.Value, error) {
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
		if _, runs := m.c.Servers().Spec(f); runs && !slices.Contains(p.Restarts, f) {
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
		name := settingOf(r.Key, r.Folder)
		if r.since {
			since++
		}
		if r.says != "" {
			short, must = append(short, r.says), append(must, r.says)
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
	if whole := begins + ": " + strings.Join(short, ", ") + ends; fits(whole) {
		return whole
	}
	return begins + ": " + values.NamesOf(must, names) + ends
}

// planMany plans a change of several settings. It always asks: what it
// changes is shown once, for all of it.
func (m *Module) planMany(r change.PlanRequest) (change.Plan, error) {
	var a ManyContent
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
	what, lines := make([]string, len(p.Rows)), make([]string, len(p.Rows))
	folders := []string{}
	for i, row := range p.Rows {
		what[i], lines[i] = row.String(), row.text()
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
		Sentence: p.summary(), Lines: append(lines, p.notes...), Targets: p.targets, Content: p.content, NeedsConfirm: true, Details: p.manyDetails}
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
	return out, nil
}

// save serves the change of several settings: the change proposed, and what
// it does row by row.
func (m *Module) save(call *core.Call) {
	var a ManyContent
	var given json.RawMessage
	if err := errors.Join(call.Args(&given), call.Args(&a)); err != nil {
		call.FailErr(err)
		return
	}
	p, err := m.c.Changes().Propose(change.Proposal{Kind: KindMany, Content: given, Caller: call.Caller, TTY: call.TTY})
	if err != nil {
		call.FailErr(err)
		return
	}
	out := SaveReply{Proposed: p}
	if does, err := m.many(a); err == nil {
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
// rule, then nestbox's own, which hardly fail; a try after some were written
// goes on with the rest.
func (m *Module) applyMany(a *change.Applying) {
	var args ManyContent
	_ = json.Unmarshal([]byte(a.Change.Content), &args)
	if a.Progress() != "" { // the values shown were there when it began
		for i, c := range args.Changes {
			args.Changes[i].Old, args.Changes[i].Any = nil, c.Path != ""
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
	d := m.found(a.Change, p.manyDetails, a.Progress() != "")
	old, now := "", ""
	if len(d.Rows) == 1 && len(d.Keys) == 1 {
		old, now = d.Keys[0].Old, d.Keys[0].New
	}
	a.Wrote(old, now, d)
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

// found is what a change of several settings does, with each value before as this try
// finds it. What it finds done already keeps what was recorded of it where an earlier
// try did it: one that wrote something, or whose end could not be recorded, so that
// the value is the recorded one.
func (m *Module) found(r confirm.Record, d manyDetails, again bool) manyDetails {
	var was manyDetails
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
		if slices.ContainsFunc(d.Keys, func(o keyChange) bool { return o.Folder == k.Folder && o.Name == k.Name }) {
			continue
		}
		declared, ok := values.KeyNamed(m.c, k.Name)
		placed, is := declared.(settings.Placed)
		if again || ok && is && placed.Own(m.c.Settings(), k.Folder) == k.New {
			d.Keys = append(d.Keys, k)
			folder := k.Folder
			if ok && declared.Scope() == decl.Entry {
				folder = core.EntryFolder
			}
			keep(folder, k.Name)
		}
	}
	for _, c := range was.Claude {
		if slices.ContainsFunc(d.Claude, func(o claudeWrite) bool {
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
	var a ManyContent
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
		r.Content = asJSON(a)
	}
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

// itemsBack takes back the items that a change of several settings added to a list, or
// dropped from it, where the list has become another one since; false where the value
// before can be put back as it was, or where the change set the whole of it.
func (m *Module) itemsBack(did ManyContent, k keyChange) (Part, bool) {
	for _, p := range did.Changes {
		sc := p.setting()
		if p.Key == "" || !sc.items() {
			continue
		}
		t, err := m.resolve(sc)
		if err != nil || t.key.Name() != k.Name || t.folder != k.Folder {
			continue
		}
		placed, ok := t.key.(settings.Placed)
		if !ok || placed.Own(m.c.Settings(), t.folder) == k.New {
			return Part{}, false
		}
		back, ok := undone(sc, k.Old, k.New)
		if !ok { // the folder had no list of its own before
			back.Add, back.Drop = sc.Drop, sc.Add
		}
		return Part{Key: p.Key, Folder: p.Folder, Add: back.Add, Drop: back.Drop}, true
	}
	return Part{}, false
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
	var a, did ManyContent
	_ = json.Unmarshal([]byte(r.Content), &did)
	for _, k := range d.Keys {
		if back, ok := m.itemsBack(did, k); ok && listed(k.Folder) {
			a.Changes = append(a.Changes, back)
		} else if listed(k.Folder) {
			a.Changes = append(a.Changes, Part{Key: k.Name, Folder: k.Folder, Value: inJSON(k.Old), Set: inJSON(k.New)})
		}
	}
	for _, c := range d.Claude {
		if listed(c.Folder) {
			a.Changes = append(a.Changes, Part{Target: c.Target, Folder: c.Folder, Path: c.Record.Path.String(), Value: c.Record.Before.Raw,
				Remove: !c.Record.Before.Present, Any: true, Set: c.Record.Written.Raw})
		}
	}
	if len(d.Rows) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: fmt.Sprintf("Change %s changed nothing, so there is nothing to undo.", r.ID)}
	}
	if len(a.Changes) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError,
			Message: fmt.Sprintf("Change %s cannot be reverted; its folders are no longer listed.", r.ID)}
	}
	return json.Marshal(a)
}

// manyOutcome is what is true once several settings are changed, with the
// services that restart for them.
func (m *Module) manyOutcome(r confirm.Record) string {
	var d manyDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil {
		return ""
	}
	if len(d.Rows) == 0 {
		return "Every setting was as asked for already."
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
