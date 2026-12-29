package changes

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes/values"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// callbackApplied is the waiting action of a start-option change: it runs
// when the folder is idle, just before the folder's new spec is sent.
const callbackApplied = "applied"

// SettingContent is the content of a change of one nestbox setting. A value is as
// typed: TOML text, or plain text as a string.
type SettingContent struct {
	Key    string     `json:"key" doc:"the setting, as nestbox settings keys lists it"`
	Folder string     `json:"folder,omitempty" doc:"the folder whose setting it is, by its short name" is:"for a folder's setting; entry for the entry"`
	Value  *string    `json:"value,omitempty" doc:"the new value, as the settings file writes it; text needs no quotes"`
	Remove bool       `json:"remove,omitempty" doc:"take the value out, so that the default counts"`
	Add    decl.Items `json:"add,omitempty" doc:"what to add to a list" is:"an item, or a list of several"`
	Drop   decl.Items `json:"drop,omitempty" doc:"what to take out of a list" is:"an item, or a list of several"`
	Now    bool       `json:"now,omitempty" doc:"restart the service at once for a start option, not when it is idle"`
}

// normal is the content in its one form: an empty value takes the key out.
func (sc SettingContent) normal() SettingContent {
	if sc.Value != nil && *sc.Value == "" {
		sc.Value, sc.Remove = nil, true
	}
	return sc
}

// check refuses a content without its one operation.
func (sc SettingContent) check() error {
	n := 0
	for _, given := range []bool{sc.Value != nil, sc.Remove, len(sc.Add) > 0, len(sc.Drop) > 0} {
		if given {
			n++
		}
	}
	if n != 1 {
		return usage("Give one of value, remove, add and drop for " + sc.Key + ".")
	}
	return noListItem(sc.Key, append(slices.Clip(sc.Add), sc.Drop...))
}

// noListItem refuses an item that is a list itself: several items were meant, or a
// list that no setting of a list takes.
func noListItem(key string, items decl.Items) error {
	l := items.List()
	if l == nil {
		return nil
	}
	return usage(fmt.Sprintf("%s takes items, and %s is a list itself; give its items one beside the other: as one list in add or drop, or each with an --add or --drop of its own.",
		key, values.Shown(l)))
}

// typed are items as a person types them.
func typed(items decl.Items) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = *textIn(it)
	}
	return out
}

// items says that it adds or drops items of a list.
func (sc SettingContent) items() bool { return len(sc.Add)+len(sc.Drop) > 0 }

// itemsDone are the items that a change adds to a list or takes out of it, and those
// that it leaves out, since they are there already or are not there, as a text names
// them.
type itemsDone struct {
	did, left []string
	items     decl.Items // those of did, as they were given
}

// textOf is what the key's place is to hold, as TOML text, "" for nothing; now is
// the value in effect, which a list is changed from.
func (sc SettingContent) textOf(k decl.Key, now string) (text string, done itemsDone, err error) {
	switch {
	case sc.Remove:
		return "", done, nil
	case sc.items():
		text, done.did, done.left, err = settings.WithItems(k, now, typed(append(slices.Clip(sc.Add), sc.Drop...)), len(sc.Add) > 0)
		for _, it := range done.did {
			done.items = append(done.items, inJSON(it))
		}
		for _, names := range [][]string{done.did, done.left} {
			for i, it := range names {
				names[i] = values.ShownText(it)
			}
		}
	default:
		text, err = settings.ParseText(k, *sc.Value)
	}
	return text, done, err
}

// target is where a setting is written: its file, the folder's entry and its
// path there.
type target struct {
	key     decl.Key
	file    settings.File
	folder  string // short name in folders.toml; "" for host.toml and rules.toml
	path    string
	service string // the folder whose service it applies to: a short name, the entry, or "" for every folder
}

func fileOfScope(s decl.Scope) settings.File {
	switch s {
	case decl.Folder:
		return settings.FoldersFile
	case decl.Rules:
		return settings.RulesFile
	}
	return settings.HostFile
}

// resolve finds the key and where it is written. A folder key with the
// entry as folder is the entry's key of the same name.
func (m *Module) resolve(sc SettingContent) (target, error) {
	name := sc.Key
	if sc.Folder == core.EntryFolder && strings.HasPrefix(name, "folder.") {
		name = "entry." + strings.TrimPrefix(name, "folder.")
	}
	k, ok := values.KeyNamed(m.c, name)
	if now, renamed := settings.NameNow(name); !ok && renamed {
		return target{}, usage(fmt.Sprintf("%s is no longer a setting; its name is %s now.", name, now))
	}
	if !ok {
		return target{}, usage(fmt.Sprintf("nestbox has no setting %s; run 'nestbox settings keys' to list settings.", sc.Key))
	}
	if k.Reserved() != "" {
		return target{}, usage(name + " " + settings.ReservedReason + ".")
	}
	t := target{key: k, file: fileOfScope(k.Scope()), path: name}
	switch k.Scope() {
	case decl.Folder:
		if sc.Folder == "" {
			return target{}, usage(fmt.Sprintf("%s is a folder's setting; name the folder with --folder.", name))
		}
		if !m.c.Settings().HasFolder(sc.Folder) {
			return target{}, usage(fmt.Sprintf("There is no listed folder %s.", sc.Folder))
		}
		t.folder, t.service, t.path = sc.Folder, sc.Folder, strings.TrimPrefix(name, "folder.")
		if name == "folder.short" || name == "folder.path" {
			return target{}, change.Refuse("not_allowed", fmt.Sprintf("A folder's %s cannot be changed; remove and add "+
				"the folder instead.", t.path))
		}
	case decl.Entry:
		t.service = core.EntryFolder
	case decl.Rules:
		t.path = strings.TrimPrefix(name, "rules.")
	default:
		if sc.Folder != "" && sc.Folder != core.EntryFolder {
			return target{}, usage(fmt.Sprintf("%s is a host setting; leave --folder out.", name))
		}
	}
	return t, nil
}

// edit is the change of the file's text.
func (t target) edit(text string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) { return settings.SetText(src, t.file, t.folder, t.path, text) }
}

// planSetting plans one nestbox setting or start option: the value is
// checked against its key and the whole files against every check, the
// blacklist of start options included.
func (m *Module) planSetting(r change.PlanRequest) (change.Plan, error) {
	var sc SettingContent
	if err := json.Unmarshal(r.Content, &sc); err != nil {
		return change.Plan{}, usage("The content of a setting change does not read: " + err.Error())
	}
	sc = sc.normal()
	t, err := m.resolve(sc)
	if err != nil {
		return change.Plan{}, err
	}
	if err := sc.check(); err != nil {
		return change.Plan{}, err
	}
	cur := m.c.Settings()
	text, done, err := sc.textOf(t.key, values.Text(t.key, cur, t.folder))
	if err != nil {
		return change.Plan{}, usage(err.Error())
	}
	raw := m.copies.With(t.file, nil)
	base, ok := m.copies.Confirmed(t.file)
	if !ok {
		base = settings.NewFile(t.file)
	}
	out, err := t.edit(text)(base)
	if err != nil {
		return change.Plan{}, usage(err.Error())
	}
	raw[t.file] = out
	next, rep := m.copies.Read(raw)
	if next == nil {
		return change.Plan{}, change.Refuse("change_invalid", "The change is refused: "+problemsText(rep.Problems))
	}
	if problems := m.startOptionProblems(next, t.service); len(problems) > 0 && t.key.Effect() == decl.AtRestart ||
		len(problems) > 0 && strings.HasPrefix(t.key.Name(), "blacklist.") {
		return change.Plan{}, change.Refuse("blacklisted", strings.Join(problems, " "))
	}
	old := values.Text(t.key, cur, t.folder)
	now := values.Text(t.key, next, t.folder)
	if old == now && r.RevertOf == "" && !m.leftOut(t) {
		return change.Plan{}, usage(fmt.Sprintf("%s is %s already.", t.key.Name(), orDefault(old)))
	}
	targetText := "the host"
	switch {
	case t.folder != "":
		targetText = "folder " + t.folder
	case t.service == core.EntryFolder:
		targetText = "the entry"
	}
	timing := effectText(t.key.Effect(), sc.Now)
	notes := append(modeNotes(t, now), startNotes(t, old, now)...)
	sentence, lines := m.settingText(t, old, now, timing, notes)
	targets := []confirm.Target{t.written()}
	if sc.items() {
		sentence, lines = m.itemsText(t, len(sc.Add) > 0, done, timing, notes)
		sc, targets = sc.only(done.items), t.writtenItems(done.items)
	}
	return change.Plan{Target: targetText, What: t.key.Name() + ": " + values.Change(old, now),
		Sentence: sentence, Lines: lines, NeedsConfirm: t.key.Confirm() == decl.Confirmed,
		Targets: targets, Folder: t.of(), Content: sc, Old: old, New: now}, nil
}

// written is the target as the record of a change has it.
func (t target) written() confirm.Target {
	return confirm.Target{File: t.file.Name(), Folder: t.folder, Key: t.path}
}

// writtenItems are the items of the target's list, a target each.
func (t target) writtenItems(items decl.Items) []confirm.Target {
	out := make([]confirm.Target, len(items))
	for i, it := range items {
		out[i] = t.written()
		out[i].Item = settings.ItemText(t.key, *textIn(it))
	}
	return out
}

// only is the content with these items alone: what it leaves out now is not added or
// dropped later either, since the text says that it is left out.
func (sc SettingContent) only(items decl.Items) SettingContent {
	if len(sc.Add) > 0 {
		sc.Add = items
	} else {
		sc.Drop = items
	}
	return sc
}

// byItem says whether a stored change is about items of a list. One of an earlier
// build that adds an item was shown with the whole list, and is about that.
func byItem(r confirm.Record) bool {
	return slices.ContainsFunc(r.Targets, func(t confirm.Target) bool { return t.Item != "" })
}

// of is the folder the setting is for: a short name, the entry, or "" for the host.
func (t target) of() string {
	if t.folder == "" && t.service == core.EntryFolder {
		return core.EntryFolder
	}
	return t.folder
}

// leftOut says the target holds a value this version cannot use, so writing
// what it counts as is a change too.
func (m *Module) leftOut(t target) bool {
	key := t.path
	if t.file == settings.FoldersFile {
		key = "folder." + t.folder + "." + t.path
	}
	return slices.ContainsFunc(m.copies.Left(), func(p settings.Problem) bool { return p.File == t.file && p.Key == key })
}

// modeNotes are what there is to know of a new start mode.
func modeNotes(t target, now string) []string {
	if !strings.HasSuffix(t.key.Name(), "permission_mode") {
		return nil
	}
	out := []string{"Reaches: sessions created afterwards; the app's own mode is not changed"}
	if now == `"dontAsk"` && t.service == core.EntryFolder {
		out = append(out, "Changes after it: confirmed only at a terminal, since the entry cannot use changes_confirm in dontAsk mode")
	}
	return out
}

// startNotes say what comes with a change of whether a service starts with a
// session, which the spawn mode session decides too.
func startNotes(t target, old, now string) []string {
	one := func(v string) bool { return v == `"session"` }
	name, unless := t.key.Name(), ""
	switch {
	case strings.HasSuffix(name, ".create_session"):
	case strings.HasSuffix(name, ".spawn") && one(old) != one(now):
		unless = ", unless its create_session is on"
	default:
		return nil
	}
	what := "each service it reaches"
	switch {
	case t.folder != "":
		what = t.folder
	case t.service == core.EntryFolder:
		what = "the entry"
	}
	return []string{fmt.Sprintf("Once applied: %s is offline for about five minutes and then another computer in the "+
		"Claude app, without the sessions it has now%s", what, unless)}
}

// settingText is what is asked about a setting: a question of one line where that
// says all of it ("Set backup.destination to ~/backups now (currently unset)?"),
// else a summary with rows, notes among them.
func (m *Module) settingText(t target, old, now, timing string, notes []string) (sentence string, lines []string) {
	where, reach := m.reaches(t)
	was, is := values.Plain(values.Person(old)), values.Plain(values.Person(now))
	value, short := values.Short(is)
	_, shortBefore := values.Short(was)
	one := fmt.Sprintf("Set %s to %s%s now%s (currently %s)?", t.key.Name(), is, where, reach, was)
	if short && shortBefore && timing == "now" && len(notes) == 0 && fits(one) {
		return one, nil
	}
	if !short {
		lines = append(lines, "New value: "+is)
	}
	lines = append(append(lines, "Value now: "+was), notes...)
	return fmt.Sprintf("Set %s to %s%s.", t.key.Name(), value, where+reach), append(lines, "Applies "+timing+".")
}

// reaches says whose setting a target is: a folder's, or one that counts for every
// folder without its own; both "" where the key's name says it.
func (m *Module) reaches(t target) (folder, every string) {
	switch {
	case t.folder != "":
		return " for " + t.folder, ""
	case t.file == settings.HostFile && t.service == "" && m.inherited(t.key):
		return "", " for every folder without its own"
	}
	return "", ""
}

// itemsText is settingText of items that are added to a list or taken out of it. It
// names them and not the list as it is then: another change of the list may be
// applied before this one.
func (m *Module) itemsText(t target, add bool, done itemsDone, timing string, notes []string) (sentence string, lines []string) {
	where, reach := m.reaches(t)
	verb, to := "Drop", "from"
	if add {
		verb, to = "Add", "to"
	}
	did, key := done.did, t.key.Name()
	if one := fmt.Sprintf("%s %s %s %s%s now%s?", verb, strings.Join(did, ", "), to, key, where, reach); timing == "now" && len(notes)+len(done.left) == 0 && fits(one) {
		return one, nil
	}
	lines = append(lines, itemRows(add, key, did, done.left)...)
	return fmt.Sprintf("%s %s %s %s%s%s: %s.", verb, values.Counted(len(did), [2]string{"item", "items"}), to, key, where, reach, values.Names(did)),
		append(append(lines, notes...), "Applies "+timing+".")
}

// itemRows name the items that a change adds or drops, and those it leaves out.
func itemRows(add bool, key string, did, left []string) []string {
	names := []string{"Drop from " + key + ": ", "Not there, left out: "}
	if add {
		names = []string{"Add to " + key + ": ", "There already, left out: "}
	}
	out := []string{names[0] + strings.Join(did, ", ")}
	if len(left) > 0 {
		out = append(out, names[1]+strings.Join(left, ", "))
	}
	return out
}

// inherited says whether folders or the entry have a key of their own that stands
// over the host's key k.
func (m *Module) inherited(k decl.Key) bool {
	for _, d := range m.c.Declarations() {
		for _, x := range d.Keys() {
			if p, ok := x.(settings.Placed); ok && p.Parent() == k.Name() {
				return true
			}
		}
	}
	return false
}

// settingOutcome is what is true of a setting once its change is applied:
// "backup.destination is ~/backups.", "folder.subscribe is [messages] for
// docs.", and what the modules say of it.
func (m *Module) settingOutcome(r confirm.Record) string {
	var sc SettingContent
	if json.Unmarshal([]byte(r.Content), &sc) != nil || sc.Key == "" {
		return ""
	}
	of := ""
	if short, ok := strings.CutPrefix(r.Target, "folder "); ok {
		of = " for " + short
	}
	out := fmt.Sprintf("%s is %s%s.", sc.Key, values.Person(r.New), of)
	if t, err := m.resolve(sc); err == nil { // the entry's key, where it was named as a folder
		if s := m.c.SettingSays(t.key.Name(), t.folder); s != "" {
			out += " " + s
		}
	}
	return out
}

func orDefault(s string) string {
	if s == "" {
		return "(default)"
	}
	return s
}

// effectText says when a key's change takes effect.
func effectText(e decl.Effect, now bool) string {
	switch e {
	case decl.AtRestart:
		if now {
			return "now: the service restarts at once"
		}
		return "at the service's next restart, which nestbox arranges when the folder is idle"
	case decl.AtNextStart:
		return "at each service's next start; no restart is arranged"
	case decl.WhenIdle:
		return "when the folder is idle"
	}
	return "now"
}

// timingOf says when a set of changes takes effect: the latest of them.
func timingOf(d []settings.Change) string {
	worst := decl.Now
	for _, c := range d {
		if c.Key == nil {
			return "after a restart, as it has start options this version does not recognise"
		}
		if c.Key.Effect() > worst {
			worst = c.Key.Effect()
		}
	}
	return effectText(worst, false)
}

// startOptionProblems are the checks of start options before a change is
// applied, for each service the new settings reach: an option nestbox sets
// itself, an option in blacklist.flags, and what the settings newly need and the
// Claude Code version in use surely lacks.
func (m *Module) startOptionProblems(set *settings.Set, service string) []string {
	black := m.stringsOf("blacklist.flags", set, "")
	var services []string
	switch service {
	case "":
		services = append(set.Folders(), core.EntryFolder)
	default:
		services = []string{service}
	}
	var out []string
	for _, s := range services {
		entry := s == core.EntryFolder
		flags := m.stringsOf("folder.service.extra_flags", set, s)
		if entry {
			flags = m.stringsOf("entry.service.extra_flags", set, "")
		}
		for _, p := range claudecli.CheckFlags(flags, entry, black) {
			out = append(out, fmt.Sprintf("%s: %s.", s, p))
		}
	}
	version := m.c.Facts().ClaudeInUse()
	before := m.lacking(m.c.Settings(), version)
	for _, n := range m.lacking(set, version) {
		if slices.Contains(before, n) {
			continue
		}
		p := fmt.Sprintf("%s needs %s, which Claude Code %s lacks", n.By(), n.What(), version)
		if modes := m.modes(); n.Capability == "permission_mode" && len(modes) > 0 {
			p += " (it has " + strings.Join(modes, ", ") + ")"
		}
		out = append(out, p+".")
	}
	return out
}

// lacking is what the settings need and the version surely lacks.
func (m *Module) lacking(set *settings.Set, version string) []claudecheck.Need {
	if version == "" {
		return nil
	}
	return claudecheck.Lacking(m.needs(set), func(name string) claudecheck.Finding {
		f, _ := core.Capability(m.c, version, name)
		return f
	})
}

// modes are the permission modes of the Claude Code version in use, none while
// they are not known.
func (m *Module) modes() []string {
	f, _ := core.Capability(m.c, m.c.Facts().ClaudeInUse(), "permission_mode")
	return f.Detail
}

// applySetting writes the setting through the core's one settings write and
// arranges what its effect needs.
func (m *Module) applySetting(a *change.Applying) {
	var sc SettingContent
	_ = json.Unmarshal([]byte(a.Change.Content), &sc)
	t, err := m.resolve(sc)
	if err != nil {
		a.Refuse(err)
		return
	}
	before := m.c.Settings()
	text := ""
	switch {
	case sc.items() && byItem(a.Change):
		// The items go into the list as it is now, or out of it: what somebody else did
		// to the list since stays.
		now := values.Text(t.key, before, t.folder)
		text, _, err = sc.textOf(t.key, now)
		if errors.Is(err, settings.ErrNoItem) {
			// An earlier try of this change wrote it and could not record its end, or
			// somebody else did it.
			if a.Change.New != now {
				a.Wrote(now, now, nil)
			}
			a.Done()
			return
		}
		if err != nil {
			a.Refuse(err)
			return
		}
		a.Wrote(now, text, nil)
	case sc.items():
		// The list that was shown is written, and only over the one it was made from.
		text = a.Change.New
		if now := values.Text(t.key, before, t.folder); now != a.Change.Old && now != text {
			a.Refuse(meanwhile(t.key.Name(), t.folder, values.Listed(now)))
			return
		}
	default:
		if text, _, err = sc.normal().textOf(t.key, ""); err != nil {
			a.Refuse(err)
			return
		}
	}
	m.copies.ChangeID = a.Change.ID
	write := t.edit(text)
	if sc.items() && byItem(a.Change) {
		write = m.itemsEdit(sc, t, text)
	}
	_, err = m.c.SettingsFiles().Edit(t.file, write)
	m.copies.ChangeID = ""
	if err != nil {
		a.Fail(err)
		return
	}
	m.effects(m.c.SettingsFiles().Registry().Diff(before, m.c.Settings()), a.Change.ID, sc.Now)
	a.Done()
}

// itemsEdit puts the items into the list that each text has: the file can hold another
// one than the confirmed copy, by a hand edit that nestbox has not taken up yet, and
// that stays. text is the list for a file that does not read.
func (m *Module) itemsEdit(sc SettingContent, t target, text string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		set, _ := m.copies.Read(m.copies.With(t.file, src))
		if set == nil || t.folder != "" && !set.HasFolder(t.folder) {
			return t.edit(text)(src)
		}
		own, _, err := sc.textOf(t.key, values.Text(t.key, set, t.folder))
		if errors.Is(err, settings.ErrNoItem) {
			return src, nil
		}
		if err != nil {
			return nil, err
		}
		return t.edit(own)(src)
	}
}

// revertSetting is the change that puts back the value before. Of items it takes back
// these alone, since the list can have others since; dropped ones come back to their
// places where the list is as it was left.
func (m *Module) revertSetting(r confirm.Record) (json.RawMessage, error) {
	var sc SettingContent
	if err := json.Unmarshal([]byte(r.Content), &sc); err != nil {
		return nil, err
	}
	if sc.items() && byItem(r) {
		if r.Old == r.New {
			return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: fmt.Sprintf("Change %s changed nothing, so there is nothing to undo.", r.ID)}
		}
		now := r.New
		if t, err := m.resolve(sc); err == nil {
			now = values.Text(t.key, m.c.Settings(), t.folder)
		}
		if back, ok := undone(sc, r.Old, r.New); ok && (len(sc.Add) > 0 || now != r.New) {
			return json.Marshal(back)
		}
	}
	return json.Marshal(SettingContent{Key: sc.Key, Folder: sc.Folder, Value: &r.Old}.normal())
}

// undone is the content that takes back what a change of items did to a list, which
// was old before it and now after it; false where the lists do not read.
func undone(sc SettingContent, old, now string) (SettingContent, bool) {
	was, ok := values.Items(old)
	is, okNow := values.Items(now)
	if !ok || !okNow {
		return SettingContent{}, false
	}
	items := func(texts []string) (out decl.Items) {
		for _, x := range texts {
			out = append(out, inJSON(x))
		}
		return out
	}
	back := SettingContent{Key: sc.Key, Folder: sc.Folder, Add: items(values.Missing(was, is)), Drop: items(values.Missing(is, was))}
	return back, (len(back.Add) == 0) != (len(back.Drop) == 0)
}

// effects arranges what applied settings need: a start option restarts its
// service when the folder is idle (every service for a host default), with
// the fall-back watched; other keys apply as their modules read them.
func (m *Module) effects(d []settings.Change, changeID string, now bool) {
	services := map[string]bool{}
	for _, c := range d {
		if c.Key != nil && c.Key.Effect() != decl.AtRestart {
			continue
		}
		switch {
		case c.Folder != "":
			services[c.Folder] = true
		case c.Key != nil && c.Key.Scope() == decl.Entry:
			services[core.EntryFolder] = true
		case c.File == settings.HostFile:
			for _, f := range m.c.Facts().Folders() {
				services[f] = true
			}
		}
	}
	for f := range services {
		previous := m.previousOptions(changeID, f)
		for _, wt := range m.c.Services().Waits(ipc.Folder(f)) {
			// The action replaces one still waiting, whose options never ran:
			// the values before that one are the ones that worked.
			if wt.Kind == whenidle.Apply && wt.Module == Name && wt.Name == callbackApplied {
				var waiting appliedData
				_ = json.Unmarshal(wt.Data, &waiting)
				maps.Copy(previous, waiting.Previous)
			}
		}
		data, _ := json.Marshal(appliedData{Change: changeID, Previous: previous})
		m.c.Services().WhenIdle(ipc.Folder(f), whenidle.Action{Kind: whenidle.Apply, Name: callbackApplied, Reason: restartApply, Data: data, Now: now, OnPurpose: true})
	}
}

// restartApply is the restart reason of start options, their fall-back
// included.
const restartApply = "apply"

// appliedData is handed to the waiting action of a start-option change.
type appliedData struct {
	Change   string            `json:"change"`
	Previous map[string]string `json:"previous"` // key -> TOML text that last worked ("" unset)
}

// previousOptions are the folder's start options before the change, as the
// change recorded them.
func (m *Module) previousOptions(changeID, folder string) map[string]string {
	out := map[string]string{}
	recs, _ := m.c.Changes().Records()
	for _, r := range recs {
		if r.ID != changeID {
			continue
		}
		switch r.Kind {
		case KindSetting:
			var sc SettingContent
			_ = json.Unmarshal([]byte(r.Content), &sc)
			if t, err := m.resolve(sc); err == nil && (t.service == folder || t.service == "") {
				out[t.key.Name()] = r.Old
			}
		case KindDirectEdit, KindMany:
			// These record each key they changed.
			var d directDetails
			_ = json.Unmarshal([]byte(r.Details), &d)
			for _, kc := range d.Keys {
				if m.optionOf(kc, folder) {
					out[kc.Name] = kc.Old
				}
			}
		}
	}
	return out
}

// optionOf reports whether a key a direct edit changed is a start option of
// folder's service.
func (m *Module) optionOf(kc keyChange, folder string) bool {
	k, ok := values.KeyNamed(m.c, kc.Name)
	if !ok || k.Effect() != decl.AtRestart {
		return false
	}
	switch k.Scope() {
	case decl.Folder:
		return kc.Folder == folder
	case decl.Entry:
		return folder == core.EntryFolder
	case decl.Host:
		return true
	}
	return false
}

// apply is a start-option change whose service is watched after its restart.
type apply struct {
	Change    string
	Previous  map[string]string
	Restarted time.Time
	Tries     int
	// started is set once a run of the service began after the watch did:
	// the end of the run the new options replaced is not a failed try, and
	// one failed run counts once (its exit, not the backoff that follows).
	started bool
	timer   *core.Timer
}

// onApplied runs when the folder is idle and its new spec is about to go
// out: the fall-back watch starts.
func (m *Module) onApplied(of ipc.Service, data json.RawMessage) {
	folder := of.Name
	var d appliedData
	_ = json.Unmarshal(data, &d)
	if len(d.Previous) == 0 {
		return
	}
	if watched, ok := m.applies[folder]; ok { // its options have not come online: put back with these
		maps.Copy(d.Previous, watched.Previous)
	}
	ap := apply{Change: d.Change, Previous: d.Previous, Restarted: m.c.Now()}
	m.saveApply(folder, ap)
	m.watch(folder, ap)
}

func (m *Module) watch(folder string, ap apply) {
	if old, ok := m.applies[folder]; ok && old.timer != nil {
		old.timer.Stop()
	}
	ap.timer = m.c.At(ap.Restarted.Add(api.OnlineWait), core.Judge, "changes_online_wait", func() {
		if cur, ok := m.applies[folder]; ok && cur.Change == ap.Change {
			if m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
				m.endWatch(folder, cur)
				return
			}
			if m.alreadyServed(folder) || cur.Change == "" && m.unreachable(folder) {
				cur.Restarted = m.c.Now() // the wait runs again in full once the folder is let go
				m.saveApply(folder, cur)
				m.watch(folder, cur)
				return
			}
			m.fallBack(folder, "the service did not come online within "+api.OnlineWait.String())
		}
	})
	m.applies[folder] = ap
}

// alreadyServed reports whether Claude Code refuses the folder's service for
// now, whatever its start options.
func (m *Module) alreadyServed(folder string) bool {
	return m.c.Facts().Online(ipc.Folder(folder)).Reason == facts.ReasonAlreadyServed
}

// unreachable reports whether nothing can be reached from the host.
func (m *Module) unreachable(folder string) bool {
	return m.c.Facts().Online(ipc.Folder(folder)).Reason == "unreachable"
}

// onOnline ends the watch when the service came online with its new options.
func (m *Module) onOnline(ch facts.Change) {
	v, ok := ch.New.(facts.Verdict)
	if !ok || v.State != "online" {
		return
	}
	m.ran[ch.Service.Name] = m.c.Facts().ClaudeVersion(ch.Service)
	if ap, ok := m.applies[ch.Service.Name]; ok {
		m.endWatch(ch.Service.Name, ap)
	}
}

// onService counts failed starts of a watched service.
func (m *Module) onService(ch facts.Change) {
	sp, ok := ch.New.(ipc.ServiceProc)
	if !ok {
		return
	}
	folder := ch.Service.Name
	ap, ok := m.applies[folder]
	if !ok && sp.State == ipc.StateExited && failedRun(sp) {
		ap, ok = m.watchLacking(folder)
	}
	if !ok {
		return
	}
	switch {
	case sp.State == ipc.StateRunning:
		ap.started = true
		m.applies[folder] = ap
		return
	case sp.State != ipc.StateExited || !ap.started:
		return
	}
	ap.started = false
	m.applies[folder] = ap
	if !failedRun(sp) {
		return // a run the keeper was asked to end, for a restart another module asked for
	}
	if m.alreadyServed(folder) || ap.Change == "" && m.unreachable(folder) {
		return
	}
	ap.Tries++
	m.applies[folder] = ap
	m.saveApply(folder, ap)
	if ap.Tries >= fallbackTries {
		m.fallBack(folder, stoppedText(ap.Tries, sp))
	}
}

// stoppedText says that a service stopped tries times, and how the last time.
func stoppedText(tries int, last ipc.ServiceProc) string {
	why := fmt.Sprintf("the service stopped %d times", tries)
	switch {
	case last.EndReason() == ipc.ReasonStartRefused:
		return why + ", the last time its program could not be started"
	case last.ExitCode != nil:
		return why + fmt.Sprintf(", last exit status %d", *last.ExitCode)
	}
	return why
}

// watchLacking watches a service that failed to start as if its start options had
// just changed, where they need something that the Claude Code version in use
// lacks: the version can have come into use after them. They fall back to the
// options without that. A service that was online on the version starts with them,
// and a host without a network says nothing of them.
func (m *Module) watchLacking(folder string) (apply, bool) {
	set, version := m.c.Settings(), m.c.Facts().ClaudeVersion(ipc.Folder(folder))
	if version != m.c.Facts().ClaudeInUse() || m.ran[folder] == version || m.unreachable(folder) {
		return apply{}, false
	}
	previous := m.without(set, folder, m.lacking(set, version))
	if len(previous) == 0 {
		return apply{}, false
	}
	m.watch(folder, apply{Previous: previous, Restarted: m.c.Now(), started: true})
	return m.applies[folder], true
}

// failedRun reports whether an ended run failed, as Claude Code's exits are
// judged: a run the keeper was asked to end, or that the interrupt nestbox
// stops a service with ended (a keeper of an earlier build does not say it was
// asked), was interrupted; a run that a signal ended counts as a non-zero
// exit.
func failedRun(sp ipc.ServiceProc) bool {
	code := 0
	switch {
	case sp.ExitCode != nil:
		code = *sp.ExitCode
	case sp.Signal != "":
		code = -1
	}
	return claudecli.FailedExit(code, sp.Asked || sp.Signal == "interrupt")
}

func (m *Module) endWatch(folder string, ap apply) {
	if ap.timer != nil {
		ap.timer.Stop()
	}
	delete(m.applies, folder)
	delete(m.rolledBack, folder) // new start options ran; a fall-back puts its own mark after this
	_ = m.c.Tx(func(tx *store.Tx) error {
		if _, err := tx.Exec(`DELETE FROM changes_fallen WHERE folder = ?`, folder); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM changes_applies WHERE folder = ?`, folder)
		return err
	})
}

// fallBack puts back the start options that last worked, restarts the
// service with them and records settings_rolled_back.
func (m *Module) fallBack(folder, why string) {
	ap, ok := m.applies[folder]
	if !ok {
		return
	}
	m.endWatch(folder, ap)
	set := m.c.Settings()
	version := m.c.Facts().ClaudeVersion(ipc.Folder(folder))
	var lacks []string
	if ap.Change == "" {
		for _, n := range m.lacking(set, version) {
			if _, out := ap.Previous[n.Key]; out && (n.Folder == folder || n.Folder == "" && folder == core.EntryFolder) {
				lacks = append(lacks, n.What())
			}
		}
	}
	var put []string
	for name, text := range ap.Previous {
		k, ok := values.KeyNamed(m.c, name)
		if !ok {
			continue
		}
		t := target{key: k, file: fileOfScope(k.Scope()), path: name}
		if k.Scope() == decl.Folder {
			if !set.HasFolder(folder) {
				continue
			}
			t.folder, t.path = folder, strings.TrimPrefix(name, "folder.")
		}
		if _, err := m.c.SettingsFiles().Edit(t.file, t.edit(text)); err != nil {
			m.c.Log().Warn("changes", "fallback_failed", "start options could not fall back", "folder", folder, "key", name, "err", err)
			continue
		}
		put = append(put, fmt.Sprintf("%s = %s", name, orDefault(text)))
	}
	slices.Sort(put)
	m.rolledBack[folder] = m.c.Now()
	_ = m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_fallen (folder, at) VALUES (?, ?)
			ON CONFLICT (folder) DO UPDATE SET at = excluded.at`, folder, m.c.Now().UTC().Format(time.RFC3339Nano))
		return err
	})
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Apply, Name: callbackApplied, Reason: restartApply, Now: true})
	// The event carries the end of the service's last output, which the keeper
	// holds; it is recorded without it if the keeper does not answer in time.
	recorded := false
	record := func(tail string) {
		if recorded {
			return
		}
		recorded = true
		fields := map[string]string{"change": ap.Change, "reason": why, "restored": strings.Join(put, ", ")}
		form := ""
		if tail != "" {
			fields["output"] = tail
			if l := lastLine(tail); l != "" {
				form, fields["last_output"] = formOutput, l
			}
		}
		if ap.Change == "" {
			form, fields["version"], fields["what"] = formLacks, version, strings.Join(lacks, ", ")
		}
		m.c.Emit(codeRolledBack, events.Occurrence{Folder: folder, Key: ap.Change, Form: form, Fields: fields})
	}
	m.c.At(m.c.Now().Add(outputWait), core.Observe, "changes_rolled_back_event", func() { record("") })
	m.c.Servers().Output(folder, func(out serverholder.Output) { record(out.End()) })
}

// outputWait is how long the fall-back event waits for the service's output
// before it is recorded without it.
const outputWait = 5 * time.Second

// loadApplies takes up the watches a previous warden left.
func (m *Module) loadApplies() error {
	var rows []struct {
		folder string
		ap     apply
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		q, err := tx.Query(`SELECT folder, change_id, previous, restarted_at, tries FROM changes_applies`)
		if err != nil {
			return err
		}
		defer q.Close()
		for q.Next() {
			var folder, id, prev, at string
			var tries int
			if err := q.Scan(&folder, &id, &prev, &at, &tries); err != nil {
				return err
			}
			// After a warden restart the replaced run ended long since; the
			// run going now is the new options'.
			ap := apply{Change: id, Tries: tries, started: true}
			_ = json.Unmarshal([]byte(prev), &ap.Previous)
			ap.Restarted, _ = time.Parse(time.RFC3339Nano, at)
			rows = append(rows, struct {
				folder string
				ap     apply
			}{folder, ap})
		}
		return q.Err()
	})
	for _, r := range rows {
		m.watch(r.folder, r.ap)
	}
	return err
}

func (m *Module) saveApply(folder string, ap apply) {
	prev, _ := json.Marshal(ap.Previous)
	_ = m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_applies (folder, change_id, previous, restarted_at, tries)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (folder) DO UPDATE SET change_id = excluded.change_id,
			previous = excluded.previous, restarted_at = excluded.restarted_at, tries = excluded.tries`,
			folder, ap.Change, string(prev), ap.Restarted.UTC().Format(time.RFC3339Nano), ap.Tries)
		return err
	})
}

// loadRolledBack reads the folders whose start options are fallen back, so a
// warden restart keeps the mark until new start options come online.
func (m *Module) loadRolledBack() {
	_ = m.c.Tx(func(tx *store.Tx) error {
		q, err := tx.Query(`SELECT folder, at FROM changes_fallen`)
		if err != nil {
			return err
		}
		defer q.Close()
		for q.Next() {
			var folder, at string
			if err := q.Scan(&folder, &at); err != nil {
				return err
			}
			t, _ := time.Parse(time.RFC3339Nano, at)
			m.rolledBack[folder] = t
		}
		return q.Err()
	})
}

// status gives folder.settings_rolled_back for a folder whose start options
// fell back; the mark stays until new start options come online.
func (m *Module) status(b *statusdoc.Builder) {
	for _, f := range m.c.Facts().Folders() {
		if _, ok := m.rolledBack[f]; !ok {
			b.Folder(f, "settings_rolled_back", false, "the start options' fall-back")
		}
	}
	for f, at := range m.rolledBack {
		b.FolderAt(f, "settings_rolled_back", true, "the start options' fall-back", at)
	}
}

// lastLineMax bounds the line of a service's output an event quotes.
const lastLineMax = 300

// lastLine is the last line of an output that holds text, as an event quotes
// it; "" when none.
func lastLine(output string) string {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.Join(strings.Fields(lines[i]), " "); l != "" {
			if r := []rune(l); len(r) > lastLineMax {
				l = string(r[:lastLineMax-1]) + "…"
			}
			return l
		}
	}
	return ""
}
