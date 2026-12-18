package changes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"nestbox/internal/api"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

var allFiles = []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile}

// copies keeps the last confirmed copy of each of nestbox's settings files in
// state/confirmed/, with a row in changes_snapshots for each confirmed
// version. It is the core's settings keeper: the settings in force are made
// from these copies.
type copies struct {
	m       *Module
	content map[settings.File][]byte
	invalid map[settings.File]bool
	// refused is the hash of an edit refused for its content, per file, so
	// the same edit is not refused again every compare.
	refused map[settings.File]string
	// lastID is the change whose apply wrote the copy next, for its
	// snapshot row.
	lastID string
}

func newCopies(m *Module) *copies {
	return &copies{m: m, content: map[settings.File][]byte{}, invalid: map[settings.File]bool{}, refused: map[settings.File]string{}}
}

func (c *copies) path(f settings.File) string {
	return filepath.Join(c.m.c.Layout().Confirmed(), f.Name())
}

func (c *copies) disk(f settings.File) string {
	l := c.m.c.Layout()
	switch f {
	case settings.FoldersFile:
		return l.FolderSettings()
	case settings.RulesFile:
		return l.RulesSettings()
	}
	return l.HostSettings()
}

// load reads the confirmed copies. A file with no copy yet (the first start)
// is confirmed as it is when it reads, or as an empty file when there is
// none; one that does not read gets no copy, and the compare reports it.
func (c *copies) load() error {
	raw := map[settings.File][]byte{}
	for _, f := range allFiles {
		b, ok, err := fsx.ReadIfExists(c.path(f))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if ok {
			c.content[f] = b
			raw[f] = b
		}
	}
	for _, f := range allFiles {
		if _, ok := c.content[f]; ok {
			continue
		}
		b, ok, err := fsx.ReadIfExists(c.disk(f))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if !ok {
			// No file yet: the confirmed state is an empty file, so a file
			// made by hand later is a direct edit like any other.
			c.Written(f, settings.NewFile(f))
			continue
		}
		trial := cloneRaw(raw)
		trial[f] = b
		if set, _ := c.m.c.SettingsFiles().Registry().Parse(trial); set != nil {
			raw[f] = b
			c.Written(f, b)
		}
	}
	c.publish()
	return nil
}

func cloneRaw(m map[settings.File][]byte) map[settings.File][]byte {
	out := map[settings.File][]byte{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Confirmed is the confirmed copy of a file.
func (c *copies) Confirmed(f settings.File) ([]byte, bool) {
	b, ok := c.content[f]
	return b, ok
}

// Written keeps new confirmed content: the copy in state/confirmed/ and a
// snapshot row. A copy that cannot be written stays in memory and is tried
// again at the next write; the file itself has the content already.
func (c *copies) Written(f settings.File, content []byte) {
	if old, ok := c.content[f]; ok && bytes.Equal(old, content) {
		return
	}
	c.content[f] = bytes.Clone(content)
	if err := fsx.EnsureDir(c.m.c.Layout().Confirmed()); err == nil {
		err = fsx.WriteFile(c.path(f), content, layout.FileMode)
		if err != nil {
			c.m.c.Log().Warn("changes", "copy_unwritable", "a confirmed copy could not be written", "file", f.Name(), "err", err)
		}
	}
	now := c.m.c.Now()
	id := c.lastID
	_ = c.m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO changes_snapshots (file, confirmed_at, change_id, content) VALUES (?, ?, ?, ?)`,
			f.Name(), now.UTC().Format(time.RFC3339Nano), id, string(content))
		return err
	})
	c.publish()
}

// publish writes the confirmed settings version fact: a digest of the three
// copies.
func (c *copies) publish() {
	h := sha256.New()
	for _, f := range allFiles {
		fmt.Fprintf(h, "%s\x00%d\x00", f.Name(), len(c.content[f]))
		h.Write(c.content[f])
	}
	c.m.c.Publish(facts.SetSettingsVersion(hex.EncodeToString(h.Sum(nil))[:12]))
}

// arm sets the next compare.
func (c *copies) arm() {
	c.m.c.At(c.m.c.Now().Add(settingsCompareInterval), core.Observe, "changes_compare", c.compare)
}

// compare looks at each file beside its confirmed copy.
func (c *copies) compare() {
	defer c.arm()
	pending := c.m.pendingEdits()
	for _, f := range allFiles {
		c.compareFile(f, pending[f])
	}
}

// directContent is the content of a direct edit change: the file and its
// whole new content, and for a revert the content to put back.
type directContent struct {
	File    string `json:"file"`
	Content string `json:"content"`
	Hash    string `json:"hash"`
	// Revert is set for the revert of a direct edit: the keys to put back
	// and the folders to remove or add again. It undoes only what the edit
	// changed; the rest of the file stays as it is.
	Revert *revertContent `json:"revert,omitempty"`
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

func fileNamed(name string) (settings.File, bool) {
	for _, f := range allFiles {
		if f.Name() == name {
			return f, true
		}
	}
	return 0, false
}

func (c *copies) compareFile(f settings.File, pending *confirm.Record) {
	disk, ok, err := fsx.ReadIfExists(c.disk(f))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	conf, has := c.content[f]
	if !ok {
		disk = nil
	}
	if !has && !ok || has && bytes.Equal(disk, conf) {
		if c.invalid[f] {
			c.invalid[f] = false
			c.m.c.Resolve(codeConfigInvalid, "", f.Name())
		}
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
			return
		}
	}
	raw, _ := c.rawWith(f, disk)
	set, rep := c.m.c.SettingsFiles().Registry().Parse(raw)
	if set == nil {
		if !c.invalid[f] {
			c.invalid[f] = true
			c.m.c.Emit(codeConfigInvalid, events.Occurrence{Key: f.Name(),
				Fields: map[string]string{"file": f.Name(), "problems": problemsText(rep.Problems), "path": c.disk(f)}})
		}
		return
	}
	if c.invalid[f] {
		c.invalid[f] = false
		c.m.c.Resolve(codeConfigInvalid, "", f.Name())
	}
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

// rawWith is the confirmed content of the three files with f replaced.
func (c *copies) rawWith(f settings.File, b []byte) (map[settings.File][]byte, error) {
	raw := map[settings.File][]byte{}
	for _, g := range allFiles {
		if v, ok := c.content[g]; ok {
			raw[g] = v
		}
	}
	raw[f] = b
	return raw, nil
}

func problemsText(ps []settings.Problem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return strings.Join(out, "; ")
}

// pendingEdits reads the pending direct edits from the recorded changes, so
// a warden restart finds them again.
func (m *Module) pendingEdits() map[settings.File]*confirm.Record {
	out := map[settings.File]*confirm.Record{}
	recs, err := m.c.Changes().Records()
	if err != nil {
		return out
	}
	for i := range recs {
		r := recs[i]
		if r.Kind != KindDirectEdit || r.State != confirm.Pending || r.RevertOf != "" {
			continue
		}
		var dc directContent
		if json.Unmarshal([]byte(r.Content), &dc) != nil {
			continue
		}
		if f, ok := fileNamed(dc.File); ok {
			if cur := out[f]; cur == nil || r.Created.After(cur.Created) {
				out[f] = &r
			}
		}
	}
	return out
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
	f, ok := fileNamed(dc.File)
	if !ok {
		return change.Plan{}, usage("nestbox has no settings file " + dc.File + ".")
	}
	if r.RevertOf != "" {
		return m.planRevertDirect(r.RevertOf, f, dc)
	}
	raw, _ := m.copies.rawWith(f, []byte(dc.Content))
	reg := m.c.SettingsFiles().Registry()
	set, rep := reg.Parse(raw)
	if set == nil {
		return change.Plan{}, change.Refuse("config_invalid", fmt.Sprintf("%s would not read: %s", f.Name(),
			problemsText(rep.Problems)))
	}
	diff := reg.Diff(m.c.Settings(), set)
	var lines []string
	list, refusal := m.listChanges(m.c.Settings(), set)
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
	}
	for _, a := range list.Adds {
		lines = append(lines, fmt.Sprintf("add folder %s at %s (by nestbox's add: path checks, trust, start)", a.Short, a.Path))
	}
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
	timing := timingOf(diff)
	p := change.Plan{Target: "nestbox's " + f.Name(), Change: summary, Lock: "direct_edit:" + f.Name(),
		NeedsConfirm: needs, NoExpiry: true, Source: "a direct edit",
		Sentence: "Keep your edit of nestbox's " + f.Name() + ": " + summary + change.When(timing) + ".",
		Lines:    alsoLines(affected),
		Timing:   timing, Old: firstOld(diff), New: firstNew(diff), Affected: affected,
		Details: directDetails{Changes: diffDetails(diff), Keys: keysOf(diff), List: list}}
	if needs {
		p.Notes = []string{"Rejecting restores the file; the edit is saved in " + m.c.Layout().Rejected() + "."}
		p.Lines = append(p.Lines, "Answering no restores the file; the edit is saved in "+m.c.Layout().Rejected()+".")
	}
	return p, nil
}

// sameEdit reports whether disk differs from the confirmed copy of f by the
// same keys and folders the recorded direct edit r does.
func (m *Module) sameEdit(f settings.File, disk []byte, r *confirm.Record) bool {
	var d directDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Keys == nil {
		return false
	}
	raw, _ := m.copies.rawWith(f, disk)
	set, _ := m.c.SettingsFiles().Registry().Parse(raw)
	if set == nil {
		return false
	}
	diff := m.c.SettingsFiles().Registry().Diff(m.c.Settings(), set)
	list, refusal := m.listChanges(m.c.Settings(), set)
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
	f, _ := fileNamed(dc.File)
	before := m.c.Settings()
	m.copies.lastID = a.Change.ID
	defer func() { m.copies.lastID = "" }()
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
		if disk, ok, _ := fsx.ReadIfExists(m.copies.disk(f)); ok && !bytes.Equal(disk, content) {
			if !m.sameEdit(f, disk, &a.Change) {
				a.Refuse(change.Refuse("changed_since", "nestbox's "+f.Name()+" was edited again since this change was "+
					"proposed; the edit as it is now is proposed instead."))
				return
			}
			content = disk
		}
		if err := m.carryOutList(a.Change.ID, d.List); err != nil {
			a.Refuse(err)
			return
		}
		m.copies.Written(f, content)
		if _, err := m.c.SettingsFiles().Reload(); err != nil {
			a.Refuse(err)
			return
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
	raw, _ := m.copies.rawWith(f, out)
	reg := m.c.SettingsFiles().Registry()
	set, rep := reg.Parse(raw)
	if set == nil {
		return change.Plan{}, change.Refuse("config_invalid", fmt.Sprintf("%s would not read: %s", f.Name(),
			problemsText(rep.Problems)))
	}
	cur := m.c.Settings()
	diff := reg.Diff(cur, set)
	var lines []string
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
		case now.Old != k.New:
			lines = append(lines, fmt.Sprintf("%s%s: %s (changed since; the edit set %s) -> %s", where, k.Path,
				absentText(now.Old), absentText(k.New), absentText(k.Old)))
		default:
			lines = append(lines, now.String())
		}
	}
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
	needs := settings.NeedsConfirmation(diff) || len(rv.List.Adds)+len(rv.List.Removes) > 0
	return change.Plan{Target: "nestbox's " + f.Name(), Change: summary, Lock: "direct_edit_revert:" + of,
		Sentence:     "Put back nestbox's " + f.Name() + ": " + summary + change.When(timingOf(diff)) + ".",
		Lines:        alsoLines(affected),
		NeedsConfirm: needs, Timing: timingOf(diff), Old: firstOld(diff), New: firstNew(diff), Affected: affected,
		Details: directDetails{Changes: diffDetails(diff), Keys: keysOf(diff), List: rv.List}}, nil
}

// alsoLines are what else a change affects, one line each, for a terminal.
func alsoLines(affected []string) []string {
	var out []string
	for _, a := range affected {
		out = append(out, "Also: "+strings.TrimSuffix(a, ".")+".")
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
	f, ok := fileNamed(dc.File)
	if !ok || dc.Revert != nil {
		return // a revert that ended unapplied changed nothing
	}
	if r.State == confirm.Rejected {
		// The file as it is now is kept: it holds the edit and anything
		// written by hand since.
		edited, ok, _ := fsx.ReadIfExists(m.copies.disk(f))
		if !ok {
			edited = []byte(dc.Content)
		}
		m.copies.restore(f, edited, r.ID)
	}
	if r.State != confirm.Superseded || !strings.HasPrefix(r.Reason, "replaced by") {
		m.c.Resolve(events.CodeUnconfirmedChangeDetected, "", "direct_edit:"+f.Name())
	}
}

// restore puts the confirmed copy back into the file, keeping the edited
// content in config/rejected/.
func (c *copies) restore(f settings.File, edited []byte, tag string) {
	l := c.m.c.Layout()
	if err := fsx.EnsureDir(l.Rejected()); err == nil {
		name := fmt.Sprintf("%s-%s-%s", c.m.c.Now().UTC().Format("20060102T150405Z"), tag, f.Name())
		_ = fsx.WriteFile(filepath.Join(l.Rejected(), name), edited, layout.FileMode)
	}
	conf, ok := c.content[f]
	if !ok {
		_ = os.Remove(c.disk(f))
		return
	}
	if err := fsx.WriteFile(c.disk(f), conf, layout.FileMode); err != nil {
		c.m.c.Log().Warn("changes", "restore_failed", "a rejected direct edit could not be put back", "file", f.Name(), "err", err)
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
// removal and an add at the same path).
func (m *Module) listChanges(old, new *settings.Set) (listChanges, string) {
	var out listChanges
	pathOf := func(set *settings.Set, short string) string {
		k, ok := m.keyNamed("folder.path")
		if !ok {
			return ""
		}
		return strings.Trim(valueText(k, set, short), `"`)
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
		b, _ := json.Marshal(map[string]string{"short": rm.Short, "source": source})
		if _, err := m.c.Changes().Propose(change.Proposal{Kind: kindFolderRemove, Content: b}); err != nil {
			return fmt.Errorf("removing folder %s: %w", rm.Short, err)
		}
	}
	for _, ad := range l.Adds {
		b, _ := json.Marshal(map[string]string{"path": ad.Path, "short": ad.Short, "source": source})
		if _, err := m.c.Changes().Propose(change.Proposal{Kind: kindFolderAdd, Content: b}); err != nil {
			return fmt.Errorf("adding folder %s: %w", ad.Short, err)
		}
	}
	return nil
}

// sweep deletes the snapshot rows of confirmed copies older than the log
// retention, in the pass of the sweep that sent the notification. The newest
// copy of each file is always kept, however old; nothing is deleted while the
// retention is off.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	if !ok || s.LogRetention <= 0 {
		return
	}
	cutoff := s.At.Add(-s.LogRetention)
	err := m.c.Tx(func(tx *store.Tx) error {
		type row struct {
			rowid int64
			file  string
			at    time.Time
		}
		rows, err := tx.Query(`SELECT rowid, file, confirmed_at FROM changes_snapshots`)
		if err != nil {
			return err
		}
		var all []row
		newest := map[string]time.Time{}
		for rows.Next() {
			var r row
			var at string
			if err := rows.Scan(&r.rowid, &r.file, &at); err != nil {
				rows.Close()
				return err
			}
			t, err := time.Parse(time.RFC3339Nano, at)
			if err != nil {
				continue
			}
			r.at = t
			all = append(all, r)
			if t.After(newest[r.file]) {
				newest[r.file] = t
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, r := range all {
			if r.at.Before(cutoff) && r.at.Before(newest[r.file]) {
				if _, err := tx.Exec(`DELETE FROM changes_snapshots WHERE rowid = ?`, r.rowid); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("changes.sweep", logx.Code(err, "db_write"), "old confirmed copies could not be deleted")
	}
}
