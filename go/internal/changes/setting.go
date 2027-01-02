package changes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nestbox/internal/api"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/wording"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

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
func (m *Module) resolve(sc stored.Setting) (target, error) {
	name := sc.Key
	if sc.Folder == core.EntryFolder && strings.HasPrefix(name, "folder.") {
		name = "entry." + strings.TrimPrefix(name, "folder.")
	}
	k, ok := values.KeyNamed(m.c, name)
	if now, renamed := settings.NameNow(name); !ok && renamed {
		return target{}, stored.Usage(fmt.Sprintf("%s is no longer a setting; its name is %s now.", name, now))
	}
	if why := settings.GoneNow(name); !ok && why != "" {
		return target{}, stored.Usage(fmt.Sprintf("%s is no longer a setting: %s.", name, why))
	}
	if !ok {
		return target{}, stored.Usage(fmt.Sprintf("nestbox has no setting %s; run 'nestbox settings keys' to list settings.", sc.Key))
	}
	if k.Reserved() != "" {
		return target{}, stored.Usage(name + " " + settings.ReservedReason + ".")
	}
	t := target{key: k, file: fileOfScope(k.Scope()), path: name}
	switch k.Scope() {
	case decl.Folder:
		if sc.Folder == "" {
			return target{}, stored.Usage(fmt.Sprintf("%s is a folder's setting; name the folder with --folder.", name))
		}
		if !m.c.Settings().HasFolder(sc.Folder) {
			return target{}, stored.Usage(fmt.Sprintf("There is no listed folder %s.", sc.Folder))
		}
		t.folder, t.service, t.path = sc.Folder, sc.Folder, strings.TrimPrefix(name, "folder.")
		if name == "folder.short" || name == "folder.path" {
			return target{}, change.Refuse("not_allowed", fmt.Sprintf("A folder's %s cannot be changed; remove and add "+
				"the folder instead.", t.path))
		}
	case decl.Entry:
		t.service = core.EntryFolder
	case decl.Rules:
		if t.path = strings.TrimPrefix(name, "rules."); t.path == "schema" {
			return target{}, change.Refuse("not_allowed", name+" is the form of the file, which nestbox writes; it is no setting.")
		}
	default:
		if sc.Folder != "" && sc.Folder != core.EntryFolder {
			return target{}, stored.Usage(fmt.Sprintf("%s is a host setting; leave --folder out.", name))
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
	var sc stored.Setting
	if err := json.Unmarshal(r.Content, &sc); err != nil {
		return change.Plan{}, stored.Usage("The content of a setting change does not read: " + err.Error())
	}
	t, err := m.resolve(sc)
	if err != nil {
		return change.Plan{}, err
	}
	terminal := r.Caller.Class == decl.Terminal
	if err := sc.Check(terminal); err != nil {
		return change.Plan{}, err
	}
	if t.key.Name() == values.KeyByHand {
		return m.planByHand(r, sc)
	}
	cur := m.c.Settings()
	text, done, err := sc.TextOf(t.key, values.Text(t.key, cur, t.folder))
	if errors.Is(err, settings.ErrNoItem) && r.RevertOf != "" {
		return change.Plan{}, stored.Usage(fmt.Sprintf("What %s changed in %s is as it was before already; there is nothing to undo.", r.RevertOf, t.key.Name()))
	}
	if err != nil {
		return change.Plan{}, sc.Refused(err, terminal)
	}
	if err := core.SettingRefused(m.c, t.key.Name(), t.of(), values.Text(t.key, cur, t.folder), text); err != nil && r.RevertOf == "" {
		return change.Plan{}, stored.Usage(t.key.Name() + ": " + err.Error() + ".")
	}
	raw := m.copies.With(t.file, nil)
	base, ok := m.copies.Confirmed(t.file)
	if !ok {
		base = settings.NewFile(t.file)
	}
	out, err := t.edit(text)(base)
	if err != nil {
		return change.Plan{}, stored.Usage(err.Error())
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
	if r.RevertOf != "" && !sc.ByItems() && sc.Undoes == nil {
		if err := m.editWaits(t, text); err != nil {
			return change.Plan{}, err
		}
	}
	old := values.Text(t.key, cur, t.folder)
	now := values.Text(t.key, next, t.folder)
	own := old // what is taken out can count for the same as what is there then
	byPlace := r.RevertOf != "" || sc.Remove
	if placed, ok := t.key.(settings.Placed); ok && byPlace {
		own = placed.Own(cur, t.folder)
	}
	if old == now && (!byPlace || own == text) && !m.leftOut(t) {
		if r.RevertOf != "" {
			return change.Plan{}, stored.Usage(fmt.Sprintf("%s is %s already, as before %s; there is nothing to undo.", t.key.Name(), values.Plain(values.Person(old)), r.RevertOf))
		}
		if sc.Remove {
			return change.Plan{}, stored.Usage(fmt.Sprintf("%s has no value of its own to take out; it is %s.", t.key.Name(), values.Plain(values.Person(old))))
		}
		return change.Plan{}, stored.Usage(fmt.Sprintf("%s is %s already.", t.key.Name(), orDefault(old)))
	}
	targetText := "the host"
	switch {
	case t.folder != "":
		targetText = "folder " + t.folder
	case t.service == core.EntryFolder:
		targetText = "the entry"
	}
	timing := m.reach(cur, next).timing(t.key.Effect(), sc.Now)
	notes, err := core.SettingsNext(m.c, next, t.key.Name())
	if err != nil && r.RevertOf == "" {
		return change.Plan{}, stored.Usage(sentence(err))
	}
	notes = append(append(modeNotes(t, now), startNotes(t, old, now)...), notes...)
	since := m.setSince(r.RevertOf, t, old)
	sentence, lines := m.settingText(t, old, now, timing, since, notes)
	if sc.Remove && r.RevertOf == "" {
		// What the place held goes, and what counts then comes from elsewhere.
		sentence = strings.Replace(sentence, "Set "+t.key.Name()+" to ", "Take out "+t.key.Name()+", so that it is ", 1)
	}
	targets := []confirm.Target{t.written()}
	if sc.ByItems() {
		if parent := follows(t, cur); parent != "" {
			notes = append(notes, m.leavesText(t, parent))
		}
		sentence, lines = m.itemsText(t, len(sc.Add) > 0, done, timing, notes)
		sc, targets = sc.Only(done.Items), t.writtenItems(done.Items)
	}
	details := found(t, cur, sc, done.Left)
	details.List = m.listChange(t, next)
	plan := change.Plan{Target: targetText, What: t.key.Name() + ": " + values.Change(old, now),
		Sentence: sentence, Lines: lines, NeedsConfirm: t.key.Confirm() == decl.Confirmed,
		Targets: targets, Folder: t.of(), Content: sc, Old: old, New: now, Details: details}
	if details.List != nil && inSession(r.Caller) {
		ofSession(plan.Targets, []confirm.Target{t.written()}, r.Caller)
		if asked := core.ListsOf(m.c).Asked([]change.ListChange{*details.List}); len(asked) > 0 {
			plan.What, plan.Sentence, plan.Lines, plan.Short = asked[0], asked[0], asked[1:], true
			if len(done.Left) > 0 {
				plan.Lines = append(plan.Lines, wording.LeftOut(len(sc.Add) > 0, done.Left))
			}
		}
	}
	return plan, nil
}

// found is what a change of the target finds in the settings; left are the items it
// leaves out.
func found(t target, set *settings.Set, sc stored.Setting, left []string) stored.SettingDetails {
	d := stored.SettingDetails{Own: values.Text(t.key, set, t.folder), Left: left}
	if placed, ok := t.key.(settings.Placed); ok {
		d.Own = placed.Own(set, t.folder)
	}
	if sc.ByItems() {
		d.Leaves = follows(t, set)
	}
	return d
}

// follows is the host's key whose list counts for the target's folder, or for the entry,
// which has none of its own; "" for any other target.
func follows(t target, set *settings.Set) string {
	if placed, ok := t.key.(settings.Placed); ok && placed.Own(set, t.folder) == "" {
		return placed.Parent()
	}
	return ""
}

// leavesText says that a folder goes its own way with a list from here on.
func (m *Module) leavesText(t target, parent string) string {
	who := t.of()
	if who == core.EntryFolder {
		who = "the entry"
	}
	return fmt.Sprintf("From here on: %s has a list of its own and no longer follows %s", who, parent)
}

// setSince says of a revert that somebody changed the value after the change it undoes,
// and what that one had set; "" where the value is still that one's, and for no revert.
func (m *Module) setSince(undoes string, t target, now string) string {
	if undoes == "" {
		return ""
	}
	recs, _ := m.c.Changes().Records()
	i := slices.IndexFunc(recs, func(r confirm.Record) bool { return r.ID == undoes })
	if i < 0 {
		return ""
	}
	var did stored.Setting
	_ = json.Unmarshal([]byte(recs[i].Content), &did)
	if placed, ok := t.key.(settings.Placed); ok && did.Remove { // what counts for it may have changed, it is out still
		if placed.Own(m.c.Settings(), t.folder) == "" {
			return ""
		}
		return undoes + " took it out"
	}
	if recs[i].New == now {
		return ""
	}
	return undoes + " set it to " + values.Plain(values.Person(recs[i].New))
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
		out[i].Item = settings.ItemText(t.key, *stored.TextIn(it))
	}
	return out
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
// else a summary with rows, notes among them. since, when it is not "", says that a
// revert undoes what is no longer there.
func (m *Module) settingText(t target, old, now, timing, since string, notes []string) (sentence string, lines []string) {
	where, reach := m.reaches(t)
	was, is := values.Plain(values.Person(old)), values.Plain(values.Person(now))
	value, short := values.Short(is)
	_, shortBefore := values.Short(was)
	one := fmt.Sprintf("Set %s to %s%s now%s (currently %s)?", t.key.Name(), is, where, reach, was)
	if short && shortBefore && timing == "now" && since == "" && len(notes) == 0 && wording.Fits(one) {
		return one, nil
	}
	if !short {
		lines = append(lines, "New value: "+is)
	}
	lines = append(lines, "Value now: "+was)
	sentence = fmt.Sprintf("Set %s to %s%s", t.key.Name(), value, where+reach)
	if since != "" {
		sentence += ", though it was changed since"
		lines = append(lines, "Changed since: "+since)
	}
	return sentence + ".", append(append(lines, notes...), "Applies "+timing+".")
}

// reaches says whose setting a target is: a folder's, or one that counts for every
// folder without its own; both "" where the key's name says it.
func (m *Module) reaches(t target) (folder, every string) {
	switch {
	case t.folder != "":
		return " for " + t.folder, ""
	case t.file == settings.HostFile && t.service == "" && m.inherited(t.key):
		return "", " for every folder without its own value"
	}
	return "", ""
}

// itemsText is settingText of items that are added to a list or taken out of it. It
// names them and not the list as it is then: another change of the list may be
// applied before this one.
func (m *Module) itemsText(t target, add bool, done stored.Done, timing string, notes []string) (sentence string, lines []string) {
	where, reach := m.reaches(t)
	verb, to := "Drop", "from"
	if add {
		verb, to = "Add", "to"
	}
	did, key := done.Did, t.key.Name()
	if one := fmt.Sprintf("%s %s %s %s%s now%s?", verb, strings.Join(did, ", "), to, key, where, reach); timing == "now" && len(notes)+len(done.Left) == 0 && wording.Fits(one) {
		return one, nil
	}
	lines = append(lines, wording.ItemRows(add, key, did, done.Left)...)
	return fmt.Sprintf("%s %s %s %s%s%s: %s.", verb, values.Counted(len(did), [2]string{"item", "items"}), to, key, where, reach, values.Names(did)),
		append(append(lines, notes...), "Applies "+timing+".")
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
// "backup.destination is ~/backups.", "folder.capacity is 8 for
// docs.", and what the modules say of it.
func (m *Module) settingOutcome(r confirm.Record) string {
	var sc stored.Setting
	if json.Unmarshal([]byte(r.Content), &sc) != nil || sc.Key == "" {
		return ""
	}
	of := ""
	if short, ok := strings.CutPrefix(r.Target, "folder "); ok {
		of = " for " + short
	}
	var d stored.SettingDetails
	_ = json.Unmarshal([]byte(r.Details), &d)
	if d.Answer != "" {
		return d.Answer
	}
	out := fmt.Sprintf("%s is %s%s.", sc.Key, values.Person(r.New), of)
	if s := m.followsAgain(sc, values.Person(r.New)); s != "" {
		out = s
	}
	if len(d.Left) > 0 && !r.NeedsConfirm { // else the text that was asked about says it
		out += " " + wording.LeftOut(len(sc.Add) > 0, d.Left) + "."
	}
	if t, err := m.resolve(sc); err == nil { // the entry's key, where it was named as a folder
		if d.Leaves != "" {
			out += " " + m.leavesText(t, d.Leaves) + "."
		}
		if s := m.c.SettingSays(t.key.Name(), t.folder); s != "" {
			out += " " + s
		}
	}
	return m.withUnshown(out, r)
}

// followsAgain says of a list that was taken out that the host's counts again, which is now;
// "" for any other change.
func (m *Module) followsAgain(sc stored.Setting, now string) string {
	t, err := m.resolve(sc)
	if err != nil {
		return ""
	}
	parent := follows(t, m.c.Settings())
	if parent == "" { // the value is the place's own
		return ""
	}
	return fmt.Sprintf("%s follows %s again, which is %s.", capitalEntry(t.of()), parent, now)
}

// capitalEntry is a folder at the beginning of a sentence.
func capitalEntry(folder string) string {
	if folder == core.EntryFolder {
		return "The entry"
	}
	return folder
}

func orDefault(s string) string {
	if s == "" {
		return "(default)"
	}
	return s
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
		f, _ := records.Capability(m.c, version, name)
		return f
	})
}

// modes are the permission modes of the Claude Code version in use, none while
// they are not known.
func (m *Module) modes() []string {
	f, _ := records.Capability(m.c, m.c.Facts().ClaudeInUse(), "permission_mode")
	return f.Detail
}

// applySetting writes the setting through the core's one settings write and
// arranges what its effect needs.
func (m *Module) applySetting(a *change.Applying) {
	var sc stored.Setting
	_ = json.Unmarshal([]byte(a.Change.Content), &sc)
	t, err := m.resolve(sc)
	if err != nil {
		a.Refuse(err)
		return
	}
	if t.key.Name() == values.KeyByHand {
		m.applyByHand(a, sc)
		return
	}
	before := m.c.Settings()
	text := ""
	switch {
	case sc.ByItems() && byItem(a.Change):
		// The items go into the list as it is now, or out of it: what somebody else did
		// to the list since stays.
		now := values.Text(t.key, before, t.folder)
		text, _, err = sc.TextOf(t.key, now)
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
		var was stored.SettingDetails
		_ = json.Unmarshal([]byte(a.Change.Details), &was)
		counts := text
		if text == "" { // the key goes out
			counts = *sc.Unset
		}
		details := found(t, before, sc, was.Left) // another change may have made the list since
		if core.ListsOf(m.c).Owns(t.key.Name()) {
			details.List = &change.ListChange{Key: t.key.Name(), Folder: t.of(), Was: now, Now: counts, Leaves: details.Leaves != "" && text != ""}
		}
		a.Wrote(now, counts, details)
	case sc.ByItems():
		// The list that was shown is written, and only over the one it was made from.
		text = a.Change.New
		if now := values.Text(t.key, before, t.folder); now != a.Change.Old && now != text {
			a.Refuse(meanwhile(t.key.Name(), t.folder, values.Listed(now)))
			return
		}
	default:
		if text, _, err = sc.TextOf(t.key, ""); err != nil {
			a.Refuse(err)
			return
		}
		// The question named the value there was: another one since is not written over.
		// One that is the new one already is an earlier try of this change. A change that
		// asked nothing named none, and the last of several counts.
		if now := values.Text(t.key, before, t.folder); a.Change.NeedsConfirm && now != a.Change.Old && now != a.Change.New {
			a.Refuse(meanwhile(t.key.Name(), t.folder, values.Listed(now)))
			return
		}
		if a.Change.RevertOf != "" && sc.Undoes == nil {
			if err := m.editWaits(t, text); err != nil {
				a.Refuse(err)
				return
			}
		}
	}
	m.copies.ChangeID = a.Change.ID
	keep := m.keepUnshown(a)
	write := t.edit(text)
	if sc.ByItems() && byItem(a.Change) {
		write = m.itemsEdit(sc, t, text)
	} else if sc.Undoes != nil {
		write = m.undoEdit(sc, t, text)
	}
	_, err = m.c.SettingsFiles().Edit(t.file, write)
	m.copies.ChangeID = ""
	if err != nil {
		a.Fail(err)
		return
	}
	m.effects(before, true, a.Change.ID, sc.Now)
	keep()
	m.answerLists(a)
	a.Done()
}

// itemsEdit puts the items into the list that each text has: the file can hold another
// one than the confirmed copy, by a hand edit that nestbox has not taken up yet, and
// that stays. text is the list for a file that does not read.
func (m *Module) itemsEdit(sc stored.Setting, t target, text string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		set, _ := m.copies.Read(m.copies.With(t.file, src))
		if set == nil || t.folder != "" && !set.HasFolder(t.folder) {
			return t.edit(text)(src)
		}
		own, _, err := sc.TextOf(t.key, values.Text(t.key, set, t.folder))
		if errors.Is(err, settings.ErrNoItem) {
			return src, nil
		}
		if err != nil {
			return nil, err
		}
		return t.edit(own)(src)
	}
}

// editWaits refuses an undoing that would write text over an edit by hand of the same
// setting that is not taken up yet, and names that; nil where there is none, or where it
// says the same.
func (m *Module) editWaits(t target, text string) error {
	by, waits := m.editByHand(t)
	if !waits || by == text {
		return nil
	}
	which := "nestbox changes lists it once it is taken up"
	if edits, _ := m.waitingEdits(); edits[t.file] != nil {
		which = "it waits as " + edits[t.file].ID + ", which nestbox changes shows"
	}
	return change.Refuse("changed_since", fmt.Sprintf("%s was edited by hand in %s, and that is not confirmed yet; %s. Nothing was changed.",
		stored.SettingOf(t.key.Name(), t.folder), t.file.Name(), which))
}

// editByHand is what an edit by hand that is not taken up or not confirmed yet makes of the
// setting in its own place; false without one.
func (m *Module) editByHand(t target) (value string, waits bool) {
	disk, there, err := fsx.ReadIfExists(settingsfile.Path(m.c.Layout(), t.file))
	conf, has := m.copies.Confirmed(t.file)
	if err != nil || !has || there && bytes.Equal(disk, conf) {
		return "", false // what cannot be read cannot be written either, and that says so
	}
	if !there {
		disk = settings.NewFile(t.file)
	}
	own := func(b []byte) (string, bool) {
		set, _ := m.copies.Read(m.copies.With(t.file, b))
		if set == nil || t.folder != "" && !set.HasFolder(t.folder) {
			return "", false
		}
		if placed, ok := t.key.(settings.Placed); ok {
			return placed.Own(set, t.folder), true
		}
		return values.Text(t.key, set, t.folder), true
	}
	by, reads := own(disk)
	was, readsToo := own(conf)
	if set, _ := m.copies.Read(m.copies.With(t.file, disk)); set == nil { // a value in it cannot be used, perhaps this one
		by, reads = asWritten(disk, t)
		was, readsToo = asWritten(conf, t)
	}
	return by, reads && readsToo && by != was
}

// asWritten is the setting as the text of its file has it, whether it can be used or not,
// "" where it is not there; false for a text that is no TOML.
func asWritten(text []byte, t target) (string, bool) {
	var doc map[string]any
	if _, err := toml.Decode(string(text), &doc); err != nil {
		return "", false
	}
	var at any = doc
	if t.folder != "" {
		folders, _ := doc["folder"].([]map[string]any)
		i := slices.IndexFunc(folders, func(f map[string]any) bool { return f["short"] == t.folder })
		if i < 0 {
			return "", false
		}
		at = folders[i]
	}
	for _, part := range strings.Split(t.path, ".") {
		group, _ := at.(map[string]any)
		if at = group[part]; at == nil {
			return "", true
		}
	}
	return stored.AsJSON(at), true
}

// undoEdit puts text back where the list that a text has is as the change undone left it,
// and takes its items alone back in any other.
func (m *Module) undoEdit(sc stored.Setting, t target, text string) func([]byte) ([]byte, error) {
	did, items := sc.AsItems()
	return func(src []byte) ([]byte, error) {
		set, _ := m.copies.Read(m.copies.With(t.file, src))
		if !items || set == nil || t.folder != "" && !set.HasFolder(t.folder) || values.Text(t.key, set, t.folder) == sc.Undoes.Left {
			return t.edit(text)(src)
		}
		return m.itemsEdit(did, t, text)(src)
	}
}

// revertSetting is the change that puts back the value before. Of items it takes back
// these alone, since the list can have others since; dropped ones come back to their
// places.
func (m *Module) revertSetting(r confirm.Record) (json.RawMessage, error) {
	var sc stored.Setting
	if err := json.Unmarshal([]byte(r.Content), &sc); err != nil {
		return nil, err
	}
	own := r.Old // of a change that an earlier build recorded, what counted
	var d stored.SettingDetails
	known := r.Details != "" && strings.Contains(r.Details, `"own"`) && json.Unmarshal([]byte(r.Details), &d) == nil
	if known {
		own = d.Own
	}
	if d.Hand != nil {
		return json.Marshal(revertByHand(*d.Hand))
	}
	if did, items := sc.AsItems(); items && (byItem(r) || sc.Undoes != nil) {
		sc = did
		if r.Old == r.New {
			return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: fmt.Sprintf("Change %s changed nothing, so there is nothing to undo.", r.ID)}
		}
		now := r.New
		t, err := m.resolve(sc)
		if err == nil {
			now = values.Text(t.key, m.c.Settings(), t.folder)
		}
		back, ok := undone(t.key, sc, r.Old, r.New)
		var whole stored.Setting
		switch {
		case d.Leaves != "" && now == r.New: // the list was made by it, and goes with it
			whole = stored.PutBack(sc.Key, sc.Folder, "")
		case ok && (len(sc.Add) > 0 || now != r.New):
			if known && own == "" && len(sc.Add) > 0 {
				back.Unset = &r.Old
			}
			return json.Marshal(back)
		default:
			whole = stored.PutBack(sc.Key, sc.Folder, own)
		}
		if ok {
			whole.Undoes = &stored.Undoes{Left: r.New, Add: back.Add, Drop: back.Drop, Stood: back.Stood}
		}
		return json.Marshal(whole)
	}
	return json.Marshal(stored.PutBack(sc.Key, sc.Folder, own))
}

// undone is the content that takes back what a change of items did to a list of k, which
// was old before it and now after it; false where the lists do not read.
func undone(k decl.Key, sc stored.Setting, old, now string) (stored.Setting, bool) {
	was, ok := values.Items(old)
	is, okNow := values.Items(now)
	if !ok || !okNow { // a list of tables, which is no JSON
		was, ok = settings.ItemTexts(k, old)
		is, okNow = settings.ItemTexts(k, now)
	}
	if !ok || !okNow {
		return stored.Setting{}, false
	}
	items := func(texts []string) (out decl.Items) {
		for _, x := range texts {
			out = append(out, stored.InJSON(x))
		}
		return out
	}
	back := stored.Setting{Key: sc.Key, Folder: sc.Folder, Add: items(values.Missing(was, is)), Drop: items(values.Missing(is, was))}
	if (len(back.Add) == 0) == (len(back.Drop) == 0) { // as where an item stands there twice
		back.Add, back.Drop = sc.Drop, sc.Add
	}
	if len(back.Add) > 0 {
		back.Stood = &old
	}
	return back, true
}

// apply is a start-option change whose service is watched after its restart.
type apply struct {
	Change   string
	Previous map[string]string
	// Restarted is when the service first started with the options, from which the wait
	// and the tries count; until it has (begun), when they were applied.
	Restarted time.Time
	Tries     int
	// begun: the service was started with the options, a start that the system refused
	// included. Nothing is judged before, as while it is held, disabled or waits for its
	// launch spec.
	begun bool
	// runs is set while such a run is under way: the end of the run the new options
	// replaced is not a failed try, and one failed run counts once (its exit, not the
	// backoff that follows).
	runs bool
	// left: an earlier warden left the watch, and this one has not heard of the service yet.
	left  bool
	timer *core.Timer
}

// startSlack is by how much the start of a run can seem to lie before the change that it
// follows: the system tells it by a coarser clock, and the warden hears of it later.
const startSlack = 5 * time.Second

// startedWith reports whether a start of the folder's service was one with the options of
// ap: any since they were applied, as long as its launch spec could be built. Of one that
// this warden did not see, its time at tells, zero where that is not known.
func (m *Module) startedWith(folder string, ap apply, at time.Time) bool {
	if ap.left {
		return at.IsZero() || !at.Before(ap.Restarted.Add(-startSlack))
	}
	return m.c.Services().SpecReady(ipc.Folder(folder))
}

// begin has the wait count from the first start with the options: from now, or from the time
// at of one that this warden did not see.
func (m *Module) begin(folder string, ap apply, at time.Time) apply {
	if now := m.c.Now(); !ap.left || at.After(now) {
		ap.Restarted = now
	} else if at.After(ap.Restarted) {
		ap.Restarted = at
	}
	ap.begun, ap.left = true, false
	m.saveApply(folder, ap)
	m.watch(folder, ap)
	return m.applies[folder]
}

// onApplied runs when the folder is idle and its new spec is about to go
// out: the fall-back watch starts. It counts from the start that follows, or from now
// where the service runs with that spec already.
func (m *Module) onApplied(of ipc.Service, data json.RawMessage) {
	folder := of.Name
	var d stored.Applied
	_ = json.Unmarshal(data, &d)
	if _, known := m.c.Facts().Enabled(folder); len(d.Previous) == 0 || !known {
		return
	}
	if watched, ok := m.applies[folder]; ok { // its options have not come online: put back with these
		maps.Copy(d.Previous, watched.Previous)
	}
	ap := apply{Change: d.Change, Previous: d.Previous, Restarted: m.c.Now()}
	p, _ := m.c.Servers().State(folder)
	if p.State == ipc.StateRunning && p.SpecID == m.c.Servers().SpecID(folder) && !m.c.Services().SpecWaits(of) && m.c.Services().SpecReady(of) {
		ap.runs = true
		m.begin(folder, ap, time.Time{})
		return
	}
	m.saveApply(folder, ap)
	m.watch(folder, ap)
}

// watch keeps ap as what is watched of the folder, and judges it once its wait is over.
func (m *Module) watch(folder string, ap apply) {
	if old, ok := m.applies[folder]; ok && old.timer != nil {
		old.timer.Stop()
	}
	if ap.timer = nil; !ap.begun {
		m.applies[folder] = ap
		return
	}
	ap.timer = m.c.At(ap.Restarted.Add(api.OnlineWait), core.Judge, "changes_online_wait", func() {
		if cur, ok := m.applies[folder]; ok && cur.Change == ap.Change {
			if m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
				m.endWatch(folder, cur)
				return
			}
			enabled, _ := m.c.Facts().Enabled(folder)
			if !enabled {
				cur.begun, cur.Tries = false, 0 // the wait runs again in full from its next start
			}
			if !enabled || m.alreadyServed(folder) || cur.Change == "" && m.unreachable(folder) {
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

// onOnline ends the watch when the service came online with its new options; the one that
// they replace can still be found online before it has ended.
func (m *Module) onOnline(ch facts.Change) {
	v, ok := ch.New.(facts.Verdict)
	if !ok || v.State != "online" {
		return
	}
	if sp, _ := m.c.Servers().State(ch.Service.Name); v.Run.PID != 0 && v.Run.PID != sp.PID {
		return // on a run that is over
	}
	m.ran[ch.Service.Name] = m.c.Facts().ClaudeVersion(ch.Service)
	if ap, ok := m.applies[ch.Service.Name]; ok && ap.begun {
		m.endWatch(ch.Service.Name, ap)
	}
}

// onService notes the first start of a watched service and counts its failed ones.
func (m *Module) onService(ch facts.Change) {
	sp, ok := ch.New.(ipc.ServiceProc)
	if !ok {
		return
	}
	folder := ch.Service.Name
	if _, known := m.c.Facts().Enabled(folder); !known {
		return // the end of a removed folder's service
	}
	ap, ok := m.applies[folder]
	if !ok && sp.State == ipc.StateExited && failedRun(sp) {
		ap, ok = m.watchLacking(folder)
	}
	if !ok {
		return
	}
	refused := sp.State == ipc.StateExited && sp.EndReason() == ipc.ReasonStartRefused
	switch {
	case sp.State == ipc.StateRunning && !ap.begun && m.startedWith(folder, ap, sp.Start):
		ap.runs = true
		m.begin(folder, ap, sp.Start)
		return
	case sp.State == ipc.StateRunning:
		ap.runs = ap.begun
	case ap.left && !ap.begun && sp.State == ipc.StateBackoff && sp.Since.After(ap.Restarted):
		m.begin(folder, ap, sp.Since) // a run that no warden saw has ended by itself since
		return
	case refused && !ap.begun && m.startedWith(folder, ap, sp.Since):
		ap = m.begin(folder, ap, sp.Since)
	}
	ap.left = false
	m.applies[folder] = ap
	if sp.State != ipc.StateExited || !ap.begun || !ap.runs && !refused {
		return
	}
	ap.runs = false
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
	m.watch(folder, apply{Previous: previous, Restarted: m.c.Now(), begun: true, runs: true})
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

// forget drops what is kept of a folder that was removed.
func (m *Module) forget(folder string) {
	m.endWatch(folder, m.applies[folder])
	delete(m.ran, folder)
}

// forgetRemoved forgets, at a start, the folders removed before, of which an earlier version
// kept it. They are told by the record of the removal: a folder that is only missing in the
// list may not have been read yet.
func (m *Module) forgetRemoved() {
	if len(m.applies) == 0 && len(m.rolledBack) == 0 {
		return
	}
	var recs records.FolderRecords
	if err := m.c.Tx(func(tx *store.Tx) (err error) { recs, err = records.Folders(m.c, tx); return }); err != nil {
		if !errors.Is(err, records.ErrNoReader) {
			m.c.Log().WarnErr("changes.removed", logx.Code(err, "db_read"), "the removed folders could not be read")
		}
		return
	}
	for _, k := range recs.Known {
		_, watched := m.applies[k.Short]
		if _, fell := m.rolledBack[k.Short]; k.Retired && (watched || fell) {
			m.forget(k.Short)
		}
	}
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
	if ap.Change != "" {
		for _, id := range m.setBy(folder, ap.Previous) {
			m.c.Changes().FellBack(id)
		}
	}
	var put, edited []string // edited: the edits by hand that this writes over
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
		by, waits := m.editByHand(t)
		if _, err := m.c.SettingsFiles().Edit(t.file, t.edit(text)); err != nil {
			m.c.Log().Warn("changes", "fallback_failed", "start options could not fall back", "folder", folder, "key", name, "err", err)
			continue
		}
		put = append(put, fmt.Sprintf("%s = %s", name, orDefault(text)))
		if waits && by != text {
			edited = append(edited, fmt.Sprintf("%s = %s", name, orDefault(by)))
		}
	}
	slices.Sort(put)
	slices.Sort(edited)
	m.rolledBack[folder] = m.c.Now()
	_ = m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_fallen (folder, at) VALUES (?, ?)
			ON CONFLICT (folder) DO UPDATE SET at = excluded.at`, folder, m.c.Now().UTC().Format(time.RFC3339Nano))
		return err
	})
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Apply, Name: stored.CallbackApplied, Reason: restartApply, Now: true})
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
		if len(edited) > 0 {
			fields["edited"] = strings.Join(edited, ", ")
			if form = formEdited; ap.Change == "" {
				form = formLacksEdited
			}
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
			// Whether the service was started with the options its state tells, once
			// its holder gives that; a failed start says so already.
			ap := apply{Change: id, Tries: tries, begun: tries > 0, left: true}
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
	err := m.c.Tx(func(tx *store.Tx) error {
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
	if m.rolledBackUnread = err != nil; err != nil {
		m.c.Log().WarnErr("changes.fallen", logx.Code(err, "db_read"), "which folders' start options fell back could not be read")
	}
}

// status gives host.changes, and folder.settings_rolled_back for a folder whose start
// options fell back; that mark stays until new start options come online.
func (m *Module) status(b *statusdoc.Builder) {
	const pending, source = "changes.pending", "the changes"
	if n, err := m.waiting(); err != nil {
		m.c.Log().WarnErr("changes.status", logx.Code(err, "db_read"), "the pending changes could not be read for the status")
		b.UnreadHost(pending, source, b.Now())
	} else {
		b.Host(pending, n, source)
	}
	for _, f := range m.c.Facts().Folders() {
		if at, ok := m.rolledBack[f]; ok {
			b.FolderAt(f, "settings_rolled_back", true, "the start options' fall-back", at)
		} else if m.rolledBackUnread {
			b.UnreadFolder(f, "settings_rolled_back", "the start options' fall-back", b.Now())
		} else {
			b.Folder(f, "settings_rolled_back", false, "the start options' fall-back")
		}
	}
}

// waiting counts the changes that wait for the user's answer.
func (m *Module) waiting() (n int, err error) {
	var recs []confirm.Record
	if err = m.c.Tx(func(tx *store.Tx) (err error) { recs, err = confirm.Active(tx.Tx); return }); err != nil {
		return 0, err
	}
	for _, r := range recs {
		if r.State == confirm.Pending && r.NeedsConfirm {
			n++
		}
	}
	return n, nil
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

// sentence is an error of a module's as a sentence; one that begins with a setting's name
// keeps it as it is written.
func sentence(err error) string {
	t := err.Error()
	if first, _, _ := strings.Cut(t, " "); !strings.Contains(first, ".") {
		t = strings.ToUpper(t[:1]) + t[1:]
	}
	return t + "."
}
