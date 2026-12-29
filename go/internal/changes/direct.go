package changes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"nestbox/internal/api"
	"nestbox/internal/changes/confirmed"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/settings"
)

// compares looks for direct edits: each settings file beside its confirmed
// copy.
type compares struct {
	m *Module
	// told is what each config_invalid says, by its key, "" for nothing; one
	// not looked at yet is missing, as an event of an earlier run may be open.
	told map[string]string
	// refused is the hash of an edit refused for its content, per file, so
	// the same edit is not refused again every compare.
	refused map[settings.File]string
}

func newCompares(m *Module) *compares {
	return &compares{m: m, told: map[string]string{}, refused: map[settings.File]string{}}
}

// arm sets the next compare.
func (c *compares) arm() {
	c.m.c.At(c.m.c.Now().Add(settingsCompareInterval), core.Observe, "changes_compare", c.compare)
}

// compare looks at each file beside its confirmed copy.
func (c *compares) compare() {
	defer c.arm()
	pending, applying := c.m.waitingEdits()
	for _, f := range confirmed.Files {
		if applying[f] {
			continue // the edit was taken up and waits for its turn to be written
		}
		c.compareFile(f, pending[f])
	}
}

// directContent is the content of a direct edit change: the file and its
// whole new content, and for a revert the content to put back.
type directContent struct {
	File    string `json:"file" set:"nestbox"`
	Content string `json:"content" set:"nestbox"`
	Hash    string `json:"hash" set:"nestbox"`
	// Revert is set for the revert of a direct edit: the keys to put back
	// and the folders to remove or add again. It undoes only what the edit
	// changed; the rest of the file stays as it is.
	Revert *revertContent `json:"revert,omitempty" set:"nestbox"`
}

// revertContent is what the revert of a direct edit puts back: each key the
// edit changed with its value before (Old) and the value the edit set (New),
// and the inverse of the edit's folder list changes.
type revertContent struct {
	Keys []keyChange `json:"keys"`
	List listChanges `json:"list"`
}

// keyChange is one key a direct edit changed, as TOML text.
type keyChange struct {
	Folder string `json:"folder,omitempty"`
	Path   string `json:"path"`
	Name   string `json:"name,omitempty"` // the declared key's name; "" for a key this version does not know
	Old    string `json:"old"`
	New    string `json:"new"`
}

func keysOf(d []settings.Change) []keyChange {
	out := []keyChange{}
	for _, c := range d {
		k := keyChange{Folder: c.Folder, Path: c.Path, Old: c.Old, New: c.New}
		if c.Key != nil {
			k.Name = c.Key.Name()
		}
		out = append(out, k)
	}
	return out
}

func hashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:8])
}

func (c *compares) compareFile(f settings.File, pending *confirm.Record) {
	disk, ok, err := fsx.ReadIfExists(settingsfile.Path(c.m.c.Layout(), f))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	defer c.tellCopy(f) // once an edit applied at once is in the copy
	conf, has := c.m.copies.Confirmed(f)
	if !ok {
		disk = nil
	}
	if !has && !ok || has && bytes.Equal(disk, conf) {
		c.tell(f, "", "", nil)
		if pending != nil {
			c.m.c.Changes().Withdraw(pending.ID, "the file was put back as it was confirmed")
			c.m.c.Resolve(events.CodeUnconfirmedChangeDetected, "", "direct_edit:"+f.Name())
		}
		return
	}
	if !ok && has {
		// A removed file reads as empty, its keys as their defaults.
		disk = settings.NewFile(f)
		if bytes.Equal(disk, conf) {
			c.tell(f, "", "", nil)
			return
		}
	}
	raw := c.m.copies.With(f, disk)
	set, rep := c.m.copies.Read(raw)
	if set == nil {
		c.tell(f, "", "", rep.Problems)
		return
	}
	c.tell(f, "", "", nil)
	h := hashOf(disk)
	if pending != nil {
		var dc directContent
		_ = json.Unmarshal([]byte(pending.Content), &dc)
		if dc.Hash == h || c.m.sameEdit(f, disk, pending) {
			// The same edit: a module's write since changed the file and
			// the copy alike, so the pending change keeps its id.
			return
		}
	}
	if c.refused[f] == h {
		return
	}
	content, _ := json.Marshal(directContent{File: f.Name(), Content: string(disk), Hash: h})
	p, err := c.m.c.Changes().Propose(change.Proposal{Kind: KindDirectEdit, Content: content})
	var ae *api.Error
	if errors.As(err, &ae) && ae.Exit == api.ExitError {
		c.refused[f] = h // refused for its content; recorded once
		return
	}
	if err != nil {
		c.m.c.Log().Warn("changes", "direct_edit_failed", "a direct edit could not be taken up", "file", f.Name(), "err", err)
		return
	}
	if p.NeedsConfirm {
		c.m.c.Emit(events.CodeUnconfirmedChangeDetected, events.Occurrence{Key: "direct_edit:" + f.Name(),
			Fields: map[string]string{"file": f.Name(), "change": p.ID}})
	}
}

// tellCopy says what cannot be used of the confirmed copy of f, beside what is
// said of the file itself.
func (c *compares) tellCopy(f settings.File) {
	if unfit := c.m.copies.Unfit(); len(unfit) > 0 {
		c.tell(f, "copy", formCopyUnfit, unfit)
		return
	}
	c.tell(f, "copy", formLeftOut, c.m.copies.Left())
}

// tell opens config_invalid for the problems of f among ps, or closes it when
// there is none. about sets apart what is said of the file and of its copy, so
// that one acknowledged does not hide the other.
func (c *compares) tell(f settings.File, about, form string, ps []settings.Problem) {
	key := f.Name()
	if about != "" {
		key += ":" + about
	}
	text := problemsText(slices.DeleteFunc(slices.Clone(ps), func(p settings.Problem) bool { return p.File != f }))
	now := form + text
	if text == "" {
		now = ""
	}
	if was, known := c.told[key]; known && was == now {
		return
	}
	c.told[key] = now
	if text == "" {
		c.m.c.Resolve(codeConfigInvalid, "", key)
		return
	}
	c.m.c.Emit(codeConfigInvalid, events.Occurrence{Form: form, Key: key,
		Fields: map[string]string{"file": f.Name(), "problems": text, "path": settingsfile.Path(c.m.c.Layout(), f)}})
}

func problemsText(ps []settings.Problem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return strings.Join(out, "; ")
}

// waitingEdits reads the direct edits that wait for their yes from the recorded
// changes, so a warden restart finds them again, and which files have one that is
// decided and not applied yet.
func (m *Module) waitingEdits() (map[settings.File]*confirm.Record, map[settings.File]bool) {
	out, applying := map[settings.File]*confirm.Record{}, map[settings.File]bool{}
	recs, err := m.c.Changes().Records()
	if err != nil {
		return out, applying
	}
	for i := range recs {
		r := recs[i]
		if r.Kind != KindDirectEdit || r.State.Ended() || r.RevertOf != "" {
			continue
		}
		var dc directContent
		if json.Unmarshal([]byte(r.Content), &dc) != nil {
			continue
		}
		if f, ok := confirmed.FileNamed(dc.File); ok {
			if r.State == confirm.Applying {
				applying[f] = true
			} else if cur := out[f]; cur == nil || r.Created.After(cur.Created) {
				out[f] = &r
			}
		}
	}
	return out, applying
}

// planDirect plans a direct edit. Only the module itself proposes one (the
// caller is the warden's own), or a revert of an applied one.
func (m *Module) planDirect(r change.PlanRequest) (change.Plan, error) {
	if r.Caller.Class != 0 && r.RevertOf == "" {
		return change.Plan{}, change.Refuse("not_allowed",
			"A direct edit is an edit of the file itself; propose the setting with the setting kind instead.")
	}
	var dc directContent
	if err := json.Unmarshal(r.Content, &dc); err != nil {
		return change.Plan{}, usage("The content of a direct edit does not read: " + err.Error())
	}
	f, ok := confirmed.FileNamed(dc.File)
	if !ok {
		return change.Plan{}, usage("nestbox has no settings file " + dc.File + ".")
	}
	if r.RevertOf != "" {
		return m.planRevertDirect(r.RevertOf, f, dc)
	}
	raw := m.copies.With(f, []byte(dc.Content))
	reg := m.c.SettingsFiles().Registry()
	set, rep := m.copies.Read(raw)
	if set == nil {
		return change.Plan{}, change.Refuse("config_invalid", fmt.Sprintf("%s would not read: %s", f.Name(),
			problemsText(rep.Problems)))
	}
	diff := reg.Diff(m.c.Settings(), set)
	var lines, rows []string
	list, refusal := m.listChanges(f, m.c.Settings(), set)
	if refusal != "" {
		// A short name or path of a listed folder cannot change; nothing
		// else of the edit is taken up while it does.
		return change.Plan{}, change.Refuse("not_allowed", refusal+" Put it back, or use nestbox remove and nestbox add.")
	}
	for _, ch := range diff {
		if ch.Folder != "" && (ch.Path == "short" || ch.Path == "path") {
			continue
		}
		lines = append(lines, ch.String())
		rows = append(rows, editRow(ch.Folder, ch.Path, ch.Old, ch.New))
	}
	settingRows := len(rows)
	for _, a := range list.Adds {
		lines = append(lines, fmt.Sprintf("add folder %s at %s (by nestbox's add: path checks, trust, start)", a.Short, a.Path))
	}
	rows = append(rows, listRows(list)...)
	var affected []string
	for _, rm := range list.Removes {
		lines = append(lines, fmt.Sprintf("remove folder %s (by nestbox's removal: service stopped, trust taken back where nestbox wrote it)", rm.Short))
		affected = append(affected, m.c.Impact(rm.Short, core.ImpactRemove)...)
	}
	summary := strings.Join(lines, "; ")
	if summary == "" {
		summary = "no setting changes (comments or layout only)"
	}
	needs := settings.NeedsConfirmation(diff)
	p := change.Plan{Target: "nestbox's " + f.Name(), What: summary, Targets: []confirm.Target{{File: f.Name()}}, // the whole file: another edit of it alone is about the same

		NeedsConfirm: needs, NoExpiry: true, Source: "a direct edit",
		Sentence: "Keep your edit of nestbox's " + f.Name() + ", which " + editText(settingRows, list) + ".",
		Lines:    append(append(rows, alsoLines(affected)...), "Applies "+timingOf(diff)+"."), Old: firstOld(diff), New: firstNew(diff),
		Details: directDetails{Changes: diffDetails(diff), Keys: keysOf(diff), List: list}}
	if needs {
		p.Lines = append(p.Lines, "Rejecting it: restores the file; the edit is saved in "+values.Home(m.c.Layout().Rejected()))
	}
	return p, nil
}

// editText says in a sentence what an edit does, or its undoing: n settings, and
// the folders that come onto the list, which nestbox then trusts, and leave it.
func editText(n int, list listChanges) string {
	names := func(refs []folderRef) string {
		out := make([]string, len(refs))
		for i, r := range refs {
			out[i] = r.Short
		}
		return values.Plural(len(refs), "folder ", "folders ") + values.Names(out)
	}
	var parts []string
	if n > 0 {
		parts = append(parts, "changes "+counts(n))
	}
	if len(list.Adds) > 0 {
		parts = append(parts, "adds and trusts the "+names(list.Adds))
	}
	if len(list.Removes) > 0 {
		parts = append(parts, "removes the "+names(list.Removes))
	}
	if len(parts) == 0 {
		return "changes no setting, only comments or layout"
	}
	return strings.Join(parts, ", ")
}

// editRow is one setting of an edit: its values as the file writes them.
func editRow(folder, path, old, now string) string {
	value := func(text string) string {
		if text == "" {
			return "not set"
		}
		return values.Plain(values.Person(text))
	}
	return settingOf(path, folder) + ": from " + value(old) + " to " + value(now)
}

// listRows are the folders that come onto the list and leave it.
func listRows(list listChanges) []string {
	var out []string
	for _, a := range list.Adds {
		out = append(out, fmt.Sprintf("Add folder %s: at %s, by nestbox's add (path checks, trust, start)", a.Short, values.Home(a.Path)))
	}
	for _, r := range list.Removes {
		out = append(out, fmt.Sprintf("Remove folder %s: by nestbox's removal (service stopped, trust taken back where nestbox wrote it)", r.Short))
	}
	return out
}

// sameEdit reports whether disk differs from the confirmed copy of f by the
// same keys and folders the recorded direct edit r does.
func (m *Module) sameEdit(f settings.File, disk []byte, r *confirm.Record) bool {
	var d directDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Keys == nil {
		return false
	}
	raw := m.copies.With(f, disk)
	set, _ := m.copies.Read(raw)
	if set == nil {
		return false
	}
	diff := m.c.SettingsFiles().Registry().Diff(m.c.Settings(), set)
	list, refusal := m.listChanges(f, m.c.Settings(), set)
	if refusal != "" {
		return false
	}
	a, _ := json.Marshal(directDetails{Changes: diffDetails(diff), Keys: keysOf(diff), List: list})
	b, _ := json.Marshal(d)
	return bytes.Equal(a, b)
}

func firstOld(d []settings.Change) string {
	if len(d) == 1 {
		return d[0].Old
	}
	return ""
}

func firstNew(d []settings.Change) string {
	if len(d) == 1 {
		return d[0].New
	}
	return ""
}

func diffDetails(d []settings.Change) []string {
	out := []string{}
	for _, c := range d {
		out = append(out, c.String())
	}
	return out
}

// applyDirect makes the edited content the confirmed one, and for a revert
// writes it into the file as well.
func (m *Module) applyDirect(a *change.Applying) {
	var dc directContent
	_ = json.Unmarshal([]byte(a.Change.Content), &dc)
	f, _ := confirmed.FileNamed(dc.File)
	before := m.c.Settings()
	m.copies.ChangeID = a.Change.ID
	defer func() { m.copies.ChangeID = "" }()
	if dc.Revert != nil {
		// Each key is set back in the file as it is now, through the one
		// settings write, so a later change and a hand edit still waiting
		// for confirmation stay as they are.
		if _, err := m.c.SettingsFiles().Edit(f, putBack(f, dc.Revert.Keys)); err != nil {
			a.Refuse(err)
			return
		}
		if err := m.carryOutList(a.Change.ID, dc.Revert.List); err != nil {
			a.Refuse(err)
			return
		}
	} else {
		var d directDetails
		_ = json.Unmarshal([]byte(a.Change.Details), &d)
		// The file as it is now is confirmed when it holds the same edit (a
		// module's write since is in it); an edit changed again by hand is
		// proposed anew by the next compare.
		content := []byte(dc.Content)
		if disk, ok, _ := fsx.ReadIfExists(settingsfile.Path(m.c.Layout(), f)); ok && !bytes.Equal(disk, content) {
			if !m.sameEdit(f, disk, &a.Change) {
				a.Refuse(change.Refuse("changed_since", "nestbox's "+f.Name()+" was edited again since this change was "+
					"proposed; the edit as it is now is proposed instead."))
				return
			}
			content = disk
		}
		// A removal needs its folder still listed, so the list comes first;
		// but while a copy cannot be used no folder is listed and nothing can
		// be written, so then the copy that puts it right does.
		listFirst := len(m.copies.Unfit()) == 0
		if listFirst {
			if err := m.carryOutList(a.Change.ID, d.List); err != nil {
				a.Refuse(err)
				return
			}
		}
		m.copies.Written(f, content)
		if _, err := m.c.SettingsFiles().Reload(); err != nil {
			a.Refuse(err)
			return
		}
		if !listFirst {
			if err := m.carryOutList(a.Change.ID, d.List); err != nil {
				a.Refuse(err)
				return
			}
		}
	}
	m.c.Resolve(events.CodeUnconfirmedChangeDetected, "", "direct_edit:"+f.Name())
	m.effects(m.c.SettingsFiles().Registry().Diff(before, m.c.Settings()), a.Change.ID, false)
	a.Done()
}

// revertDirect is the change that undoes a direct edit: each key it changed
// set back to its value before, and each folder it added or removed taken
// out or put back by the folders module. It is not the whole earlier file.
func (m *Module) revertDirect(r confirm.Record) (json.RawMessage, error) {
	var dc directContent
	if err := json.Unmarshal([]byte(r.Content), &dc); err != nil {
		return nil, err
	}
	var d directDetails
	_ = json.Unmarshal([]byte(r.Details), &d)
	if d.Keys == nil {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError,
			Message: fmt.Sprintf("Change %s was recorded without its keys and cannot be reverted; edit %s by hand.", r.ID, dc.File)}
	}
	rv := &revertContent{Keys: []keyChange{}, List: listChanges{Adds: d.List.Removes, Removes: d.List.Adds}}
	moved := map[string]bool{}
	for _, a := range append(append([]folderRef{}, d.List.Adds...), d.List.Removes...) {
		moved[a.Short] = true
	}
	if dc.Revert != nil {
		// The revert of a revert: the keys go the other way again.
		for _, k := range dc.Revert.Keys {
			k.Old, k.New = k.New, k.Old
			rv.Keys = append(rv.Keys, k)
		}
		rv.List = listChanges{Adds: dc.Revert.List.Removes, Removes: dc.Revert.List.Adds}
	} else {
		for _, k := range d.Keys {
			if k.Folder != "" && moved[k.Folder] {
				continue // the folders module's removal or add carries the whole entry
			}
			rv.Keys = append(rv.Keys, k)
		}
	}
	return json.Marshal(directContent{File: dc.File, Revert: rv})
}

// putBack is the edit that sets each key to its value before; a folder key
// of a folder no longer listed is left out.
func putBack(f settings.File, keys []keyChange) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		out := src
		for _, k := range keys {
			if k.Folder != "" && !hasFolderEntry(out, k.Folder) {
				continue
			}
			next, err := settings.SetText(out, f, k.Folder, k.Path, k.Old)
			if err != nil {
				return nil, err
			}
			out = next
		}
		return out, nil
	}
}

// hasFolderEntry reports whether folders.toml content lists short.
func hasFolderEntry(src []byte, short string) bool {
	var doc struct {
		Folder []struct {
			Short string `toml:"short"`
		} `toml:"folder"`
	}
	if _, err := toml.Decode(string(src), &doc); err != nil {
		return false
	}
	for _, e := range doc.Folder {
		if e.Short == short {
			return true
		}
	}
	return false
}

// planRevertDirect plans the revert of a direct edit against the file as it
// is confirmed now. A key whose value changed since the edit shows both.
func (m *Module) planRevertDirect(of string, f settings.File, dc directContent) (change.Plan, error) {
	rv := dc.Revert
	if rv == nil {
		return change.Plan{}, usage("The revert of a direct edit carries no keys.")
	}
	base, ok := m.copies.Confirmed(f)
	if !ok {
		base = settings.NewFile(f)
	}
	out, err := putBack(f, rv.Keys)(base)
	if err != nil {
		return change.Plan{}, change.Refuse("change_invalid", "The revert cannot be written: "+err.Error())
	}
	raw := m.copies.With(f, out)
	reg := m.c.SettingsFiles().Registry()
	set, rep := m.copies.Read(raw)
	if set == nil {
		return change.Plan{}, change.Refuse("config_invalid", fmt.Sprintf("%s would not read: %s", f.Name(),
			problemsText(rep.Problems)))
	}
	cur := m.c.Settings()
	diff := reg.Diff(cur, set)
	var lines, rows []string
	changed := 0 // the settings that somebody has changed since
	for _, k := range rv.Keys {
		var now *settings.Change
		for i := range diff {
			if diff[i].Folder == k.Folder && diff[i].Path == k.Path {
				now = &diff[i]
			}
		}
		where := f.Name() + ": "
		if k.Folder != "" {
			where += "folder " + k.Folder + ": "
		}
		switch {
		case now == nil:
			lines = append(lines, fmt.Sprintf("%s%s is %s already", where, k.Path, absentText(k.Old)))
			rows = append(rows, settingOf(k.Path, k.Folder)+": as before already")
		case now.Old != k.New:
			lines = append(lines, fmt.Sprintf("%s%s: %s (changed since; the edit set %s) -> %s", where, k.Path,
				absentText(now.Old), absentText(k.New), absentText(k.Old)))
			changed++
			rows = append(rows, editRow(k.Folder, k.Path, now.Old, k.Old)+" (changed since; the edit set it to "+values.Plain(values.Person(k.New))+")")
		default:
			lines = append(lines, now.String())
			rows = append(rows, editRow(now.Folder, now.Path, now.Old, now.New))
		}
	}
	rows = append(rows, listRows(rv.List)...)
	var affected []string
	for _, a := range rv.List.Adds {
		lines = append(lines, fmt.Sprintf("add folder %s at %s again (by nestbox's add: path checks, trust, start)", a.Short, a.Path))
	}
	for _, r := range rv.List.Removes {
		lines = append(lines, fmt.Sprintf("remove folder %s (by nestbox's removal: service stopped, trust taken back where nestbox wrote it)", r.Short))
		affected = append(affected, m.c.Impact(r.Short, core.ImpactRemove)...)
	}
	summary := strings.Join(lines, "; ")
	if summary == "" {
		summary = "no setting changes"
	}
	sentence := "Take back the edit of nestbox's " + f.Name() + ", which " + editText(len(diff), rv.List)
	if changed > 0 {
		sentence += "; " + values.Counted(changed, [2]string{"setting was", "settings were"}) + " changed again since"
	}
	needs := settings.NeedsConfirmation(diff) || len(rv.List.Adds)+len(rv.List.Removes) > 0
	return change.Plan{Target: "nestbox's " + f.Name(), What: summary, Targets: revertTargets(of, f, rv),
		Sentence:     sentence + ".",
		Lines:        append(append(rows, alsoLines(affected)...), "Applies "+timingOf(diff)+"."),
		NeedsConfirm: needs, Old: firstOld(diff), New: firstNew(diff),
		Details: directDetails{Changes: diffDetails(diff), Keys: keysOf(diff), List: rv.List}}, nil
}

// revertTargets are what the revert of a direct edit of f writes: each key it puts
// back and each folder it takes out or adds again.
func revertTargets(of string, f settings.File, rv *revertContent) []confirm.Target {
	var out []confirm.Target
	for _, k := range rv.Keys {
		out = append(out, confirm.Target{File: f.Name(), Folder: k.Folder, Key: k.Path})
	}
	for _, r := range rv.List.Removes {
		out = append(out, confirm.Target{File: f.Name(), Folder: r.Short})
	}
	for _, a := range rv.List.Adds {
		out = append(out, confirm.Target{File: f.Name(), Key: a.Path})
	}
	if len(out) == 0 { // an edit of comments alone
		out = []confirm.Target{{File: f.Name(), Key: "edit " + of}}
	}
	return out
}

// alsoLines are what else a change affects, one line each, for a terminal.
func alsoLines(affected []string) []string {
	var out []string
	for _, a := range affected {
		out = append(out, "Also: "+strings.TrimSuffix(a, "."))
	}
	return out
}

func absentText(s string) string {
	if s == "" {
		return "(absent)"
	}
	return s
}

// endedDirect learns that a pending direct edit ended unapplied. Rejected:
// the file is put back byte for byte from the confirmed copy and the edited
// content saved in config/rejected/. Superseded by a newer edit, or withdrawn
// because the file was put back by hand: nothing to do.
func (m *Module) endedDirect(r confirm.Record) {
	var dc directContent
	_ = json.Unmarshal([]byte(r.Content), &dc)
	f, ok := confirmed.FileNamed(dc.File)
	if !ok || dc.Revert != nil {
		return // a revert that ended unapplied changed nothing
	}
	if r.State == confirm.Rejected {
		// The file as it is now is kept: it holds the edit and anything
		// written by hand since.
		edited, ok, _ := fsx.ReadIfExists(settingsfile.Path(m.c.Layout(), f))
		if !ok {
			edited = []byte(dc.Content)
		}
		m.copies.Restore(f, edited, r.ID)
	}
	if r.State != confirm.Superseded || !strings.HasPrefix(r.Reason, "replaced by") {
		m.c.Resolve(events.CodeUnconfirmedChangeDetected, "", "direct_edit:"+f.Name())
	}
}

// directDetails is recorded with a direct edit: its differences in words and
// the folders it adds and removes.
type directDetails struct {
	Changes []string    `json:"changes"`
	Keys    []keyChange `json:"keys"`
	List    listChanges `json:"list"`
}

type folderRef struct {
	Short string `json:"short"`
	Path  string `json:"path"`
}

type listChanges struct {
	Adds    []folderRef `json:"adds,omitempty"`
	Removes []folderRef `json:"removes,omitempty"`
}

// The folders module's kinds that carry out an add and a removal.
const (
	kindFolderAdd    = "folder_add"
	kindFolderRemove = "folder_remove"
)

// listChanges finds the folders an edit adds and removes; a refusal when it
// changes the short name or the path of a listed folder (a rename reads as a
// removal and an add at the same path). Only folders.toml lists folders.
func (m *Module) listChanges(f settings.File, old, new *settings.Set) (listChanges, string) {
	var out listChanges
	if f != settings.FoldersFile {
		return out, "" // the folders of an edit that puts another file right are listed already
	}
	pathOf := func(set *settings.Set, short string) string {
		k, ok := values.KeyNamed(m.c, "folder.path")
		if !ok {
			return ""
		}
		return strings.Trim(values.Text(k, set, short), `"`)
	}
	for _, s := range old.Folders() {
		if !new.HasFolder(s) {
			out.Removes = append(out.Removes, folderRef{s, pathOf(old, s)})
		} else if a, b := pathOf(old, s), pathOf(new, s); a != b {
			return out, fmt.Sprintf("A direct edit cannot change the path of folder %s (%s to %s).", s, a, b)
		}
	}
	for _, s := range new.Folders() {
		if !old.HasFolder(s) {
			out.Adds = append(out.Adds, folderRef{s, pathOf(new, s)})
		}
	}
	for _, rm := range out.Removes {
		for _, ad := range out.Adds {
			if filepath.Clean(rm.Path) == filepath.Clean(ad.Path) {
				return out, fmt.Sprintf("A direct edit cannot change the short name of folder %s (to %s).", rm.Short, ad.Short)
			}
		}
	}
	return out, ""
}

// carryOutList proposes, as the warden's own changes naming the confirmed
// direct edit, the folders module's removal of each folder the edit took
// out and its add of each folder the edit put in; they need no second
// confirmation and run their own recorded steps.
func (m *Module) carryOutList(id string, l listChanges) error {
	source := "direct_edit:" + id
	for _, rm := range l.Removes {
		b, _ := json.Marshal(map[string]string{"folder": rm.Short, "source": source})
		if _, err := m.c.Changes().Propose(change.Proposal{Kind: kindFolderRemove, Content: b, PartOf: id}); err != nil {
			return fmt.Errorf("removing folder %s: %w", rm.Short, err)
		}
	}
	for _, ad := range l.Adds {
		b, _ := json.Marshal(map[string]string{"path": ad.Path, "folder": ad.Short, "source": source})
		if _, err := m.c.Changes().Propose(change.Proposal{Kind: kindFolderAdd, Content: b, PartOf: id}); err != nil {
			return fmt.Errorf("adding folder %s: %w", ad.Short, err)
		}
	}
	return nil
}
