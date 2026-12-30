package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/view"
	"nestbox/internal/changes/wording"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// claudeWriteTimeout bounds one write of a Claude Code settings file.
const claudeWriteTimeout = 30 * time.Second

// file finds the settings file of a target: the user settings, the entry
// folder's .claude/settings.json, or a listed folder's local file (where
// Claude Code reads it: the repository root, the main checkout) or shared
// file; and the other listed folders that read the same one.
func (m *Module) file(cc stored.Claude) (ccsettings.File, []string, error) {
	switch cc.Target {
	case "user":
		return ccsettings.File{Scope: ccsettings.User, Path: m.c.Layout().UserSettings()}, nil, nil
	case "entry":
		return ccsettings.File{Scope: ccsettings.Shared, Path: m.c.Layout().EntryProjectSettings()}, nil, nil
	case "managed":
		return ccsettings.File{}, nil, change.Refuse("settings_managed", "Managed settings are never written by nestbox.")
	case "local", "shared":
	default:
		return ccsettings.File{}, nil, stored.Usage("The target is user, entry, local or shared, not " + cc.Target + ".")
	}
	path, ok := values.FolderPath(m.c, cc.Folder)
	if !ok {
		return ccsettings.File{}, nil, stored.Usage(fmt.Sprintf("There is no listed folder %s.", cc.Folder))
	}
	set, err := m.loc.Files(path)
	if err != nil {
		return ccsettings.File{}, nil, err
	}
	scope := ccsettings.Local
	if cc.Target == "shared" {
		scope = ccsettings.Shared
	}
	f, err := set.Target(scope)
	if err != nil {
		return ccsettings.File{}, nil, err
	}
	if scope != ccsettings.Local {
		return f, nil, nil
	}
	var paths []string
	names := map[string]string{}
	for _, s := range m.c.Settings().Folders() {
		if p, ok := values.FolderPath(m.c, s); ok {
			paths, names[filepath.Clean(p)] = append(paths, p), s
		}
	}
	sharing, _ := m.loc.SharingLocal(f.Path, paths)
	var others []string
	for _, p := range sharing {
		if p = filepath.Clean(p); p != filepath.Clean(path) {
			others = append(others, names[p])
		}
	}
	return f, others, nil
}

// planWrite makes the write of a change from the file as it is now. A key
// that blacklist.settings covers now and in after, the settings once the whole
// change is applied, is refused. An undoing writes at the path that was written before,
// whatever that looks like.
func (m *Module) planWrite(cc stored.Claude, after *settings.Set, undoes bool) (ccsettings.Write, []string, error) {
	f, others, err := m.file(cc)
	if err != nil {
		return ccsettings.Write{}, nil, err
	}
	p, err := ccsettings.ParsePath(cc.Path)
	if err != nil {
		return ccsettings.Write{}, nil, stored.Usage(err.Error())
	}
	content, readErr := ccsettings.Read(f)
	if readErr == nil {
		p = content.Find(p)
		if quoted, ok := content.WantsQuotes(p); ok && !cc.Remove && !undoes {
			return ccsettings.Write{}, nil, stored.Usage(fmt.Sprintf("%s holds no objects, so a name with a dot in it is written in double quotes: %s. Nothing was changed.",
				p[0], quoted))
		}
	}
	_, blocked := ccsettings.Blocked(p, keyBlacklistSettings.Get(m.c.Settings()))
	if e, stays := ccsettings.Blocked(p, keyBlacklistSettings.Get(after)); blocked && stays {
		return ccsettings.Write{}, nil, change.Refuse("blacklisted",
			fmt.Sprintf("%s is covered by %s in blacklist.settings; nestbox never writes it.", cc.Path, e))
	}
	if readErr != nil {
		return ccsettings.Write{}, nil, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", values.Home(f.Path), readErr))
	}
	ops := cc.Ops()
	if len(ops) != 1 {
		return ccsettings.Write{}, nil, stored.Usage("Give one of value, remove, add and drop for " + cc.Path + ".")
	}
	ops[0].Path = p
	w, err := ccsettings.Plan(content, ops[0])
	if err != nil {
		switch {
		case errors.Is(err, ccsettings.ErrNoChange):
			// Kept as it is: applying a change whose value is in the file
			// already finishes it; a proposal shows the message.
			if text := wording.NoItem(cc); text != "" {
				err = errors.New(text)
			} else if cc.Remove {
				err = errors.New(cc.Path + " is not in the file; there is nothing to take out")
			}
			return w, nil, noChange{stored.Usage(err.Error())}
		case errors.Is(err, ccsettings.ErrManaged):
			return w, nil, change.Refuse("settings_managed", err.Error())
		case errors.Is(err, ccsettings.ErrNotJSON), errors.Is(err, ccsettings.ErrNotObject):
			return w, nil, change.Refuse("settings_file_invalid", fmt.Sprintf("%s is not valid JSON or not an object; "+
				"nothing was changed: %v", values.Home(f.Path), err))
		}
		return w, nil, stored.Usage(err.Error())
	}
	return w, others, nil
}

// noChange is the refusal of a write that would change nothing; it is also
// ccsettings.ErrNoChange, so applying such a write finishes the change.
type noChange struct{ refusal error }

func (e noChange) Error() string { return e.refusal.Error() }
func (e noChange) Unwrap() error { return ccsettings.ErrNoChange }

// planClaude plans a Claude Code setting write, or the revert of one.
func (m *Module) planClaude(r change.PlanRequest) (change.Plan, error) {
	var cc stored.Claude
	if err := json.Unmarshal(r.Content, &cc); err != nil {
		return change.Plan{}, stored.Usage("The content of a Claude Code setting change does not read: " + err.Error())
	}
	if cc.Revert != nil {
		return m.planClaudeRevert(r.RevertOf, cc)
	}
	cc = cc.Normal()
	if err := cc.Check(r.Caller.Class == decl.Terminal); err != nil {
		return change.Plan{}, err
	}
	w, others, err := m.planWrite(cc, m.c.Settings(), false)
	if nc, ok := err.(noChange); ok {
		return change.Plan{}, nc.refusal
	}
	if err != nil {
		return change.Plan{}, err
	}
	sandbox := ""
	if view.HeadingOf(w.Path.String()) == view.HeadingSandbox {
		sandbox, _ = m.sandboxNow(cc)
	}
	switch w.Op { // what it leaves out now it does not do later either
	case ccsettings.OpAddItem:
		cc.Add = w.Items
	case ccsettings.OpRemoveItem:
		cc.Drop = w.Items
	}
	return change.Plan{Target: w.File.Path, What: wording.What(w),
		Sentence: wording.Summary(w, wording.In(cc, others)), Lines: wording.Rows(cc, w, others, sandbox), Diff: w.Diff,
		NeedsConfirm: true, Targets: claudeTargets(w), Folder: cc.Of(), Content: cc, Details: w.Record()}, nil
}

// claudeTargets are what a write is about, as the record of a change has it: a value,
// or items of a list.
func claudeTargets(w ccsettings.Write) []confirm.Target {
	return stored.ItemTargets(confirm.Target{File: w.File.Path, Key: w.Path.String()}, w.Items)
}

// storedClaude takes up a change that an earlier build stored: it added or dropped one
// item, a list among them, and named the key alone as what it is about.
func storedClaude(r *confirm.Record) {
	var cc struct{ Add, Drop json.RawMessage }
	var whole stored.Claude
	if len(r.Targets) != 1 || r.Targets[0].Item != "" || json.Unmarshal([]byte(r.Content), &cc) != nil || json.Unmarshal([]byte(r.Content), &whole) != nil {
		return
	}
	switch {
	case len(cc.Add) > 0:
		whole.Add = decl.Items{cc.Add}
		r.Targets = stored.ItemTargets(r.Targets[0], whole.Add)
	case len(cc.Drop) > 0:
		whole.Drop = decl.Items{cc.Drop}
		r.Targets = stored.ItemTargets(r.Targets[0], whole.Drop)
	default:
		return
	}
	r.Content = stored.AsJSON(whole)
}

// planClaudeRevert plans writing back the recorded value before. Where the
// value was changed since, both are shown: confirming writes back the
// recorded one, rejecting keeps the present one.
func (m *Module) planClaudeRevert(undoes string, cc stored.Claude) (change.Plan, error) {
	rec := *cc.Revert
	f := ccsettings.File{Path: rec.File, Scope: ccsettings.Local}
	switch filepath.Clean(rec.File) {
	case filepath.Clean(m.c.Layout().UserSettings()):
		f.Scope = ccsettings.User
	default:
		if filepath.Base(rec.File) == "settings.json" {
			f.Scope = ccsettings.Shared
		}
	}
	content, err := ccsettings.Read(f)
	if err != nil {
		return change.Plan{}, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", values.Home(f.Path), err))
	}
	var rev ccsettings.Reversal
	add := len(cc.Add) > 0
	items := append(slices.Clip(cc.Add), cc.Drop...)
	if len(items) > 0 {
		rev.Write, err = ccsettings.RevertItems(content, rec, add, items)
	} else {
		rev, err = ccsettings.Revert(content, rec)
	}
	if err != nil {
		if errors.Is(err, ccsettings.ErrNoChange) {
			return change.Plan{}, stored.Usage(fmt.Sprintf("What %s changed of %s in %s is as it was before already; there is nothing to undo.", undoes, rec.Path, values.Home(rec.File)))
		}
		return change.Plan{}, change.Refuse("settings_file_invalid", err.Error())
	}
	if cc.Target == "" { // the change it undoes is no longer recorded
		cc.Target = map[bool]string{true: "user"}[f.Scope == ccsettings.User]
	}
	key := rec.Path.String()
	var others []string
	if cc.Target != "" {
		if at, more, err := m.file(cc); err == nil && filepath.Clean(at.Path) == filepath.Clean(rec.File) {
			others = more
		}
	}
	if by := map[bool]ccsettings.Op{true: ccsettings.OpAddItem, false: ccsettings.OpRemoveItem}[add]; len(items) > 0 && rev.Write.Op != by {
		// The value before is written back whole, which is said by the items all the same.
		rev.Write.Op, rev.Write.Value, rev.Write.Items = by, nil, items
	}
	in := "in " + values.Home(rec.File)
	if cc.Target != "" {
		in = wording.In(cc, others)
	}
	what := "write back the value of " + key + " before nestbox's write"
	p := change.Plan{Target: rec.File, What: what, Diff: rev.Write.Diff,
		Sentence: wording.RevertSummary(key, in, rec.Before, rev.Changed), Lines: wording.Rows(cc, rev.Write, others, ""),
		NeedsConfirm: true, Targets: claudeTargets(rev.Write), Folder: cc.Of(), Details: rev.Write.Record()}
	if len(items) > 0 {
		cc.Add, cc.Drop = nil, nil // what it leaves out now it does not do later either
		if rev.Write.Op == ccsettings.OpAddItem {
			cc.Add = rev.Write.Items
		} else {
			cc.Drop = rev.Write.Items
		}
		p.What, p.Sentence, p.Content = wording.What(rev.Write), wording.Summary(rev.Write, in), cc
	}
	if rev.Changed {
		p.Lines = append(p.Lines, fmt.Sprintf("Changed since nestbox wrote it: now %s; a yes puts back what it was before that write, %s",
			wording.ValueText(rev.Present), wording.ValueText(rec.Before)))
	}
	return p, nil
}

// applyClaude writes the setting, re-planned from the file as it is now, in
// a worker by the shared-file rule, and records the write.
func (m *Module) applyClaude(a *change.Applying) {
	var cc stored.Claude
	_ = json.Unmarshal([]byte(a.Change.Content), &cc)
	var w ccsettings.Write
	if cc.Revert != nil {
		rec := *cc.Revert
		var d ccsettings.Record
		if json.Unmarshal([]byte(a.Change.Details), &d) != nil {
			a.Refuse(errors.New("the revert has no planned write"))
			return
		}
		f := ccsettings.File{Path: rec.File, Scope: ccsettings.Local}
		if filepath.Clean(rec.File) == filepath.Clean(m.c.Layout().UserSettings()) {
			f.Scope = ccsettings.User
		} else if filepath.Base(rec.File) == "settings.json" {
			f.Scope = ccsettings.Shared
		}
		content, err := ccsettings.Read(f)
		if err != nil {
			a.Fail(err)
			return
		}
		ch := ccsettings.Change{Path: rec.Path, Op: ccsettings.OpRemove}
		if rec.Before.Present {
			ch = ccsettings.Change{Path: rec.Path, Op: ccsettings.OpSet, Value: rec.Before.Raw}
		}
		// What was shown is the way from the value there was: another one since is not
		// written over.
		byItems := append(slices.Clip(cc.Add), cc.Drop...)
		if present, err := content.Get(rec.Path); len(byItems) == 0 && err == nil && !present.Equal(d.Before) && !present.Equal(d.Written) {
			a.Refuse(meanwhile(rec.Path.String(), cc.Of(), wording.CellNow(present)))
			return
		}
		if len(byItems) > 0 { // these alone, in the list as it is now
			w, err = ccsettings.RevertItems(content, rec, len(cc.Add) > 0, byItems)
		} else {
			w, err = ccsettings.Plan(content, ch)
		}
		if err != nil {
			if errors.Is(err, ccsettings.ErrNoChange) {
				a.Done()
				return
			}
			a.Refuse(err)
			return
		}
	} else {
		var err error
		if w, _, err = m.planWrite(cc, m.c.Settings(), false); err != nil {
			if errors.Is(err, ccsettings.ErrNoChange) {
				a.Done()
				return
			}
			a.Refuse(err)
			return
		}
		// The question named the value there was: another one since is not written over.
		var d ccsettings.Record
		if now := w.Record().Before; len(cc.Add)+len(cc.Drop) == 0 && json.Unmarshal([]byte(a.Change.Details), &d) == nil && d.File != "" && !now.Equal(d.Before) {
			a.Refuse(meanwhile(d.Path.String(), cc.Of(), wording.CellNow(now)))
			return
		}
	}
	clk, log := m.c.Clock(), m.c.Log()
	core.Go(m.c, "claude_setting_write", claudeWriteTimeout, w, func(ctx context.Context, w ccsettings.Write) (ccsettings.Record, error) {
		return w.Record(), ccsettings.Apply(ctx, clk, log, w)
	}, func(rec ccsettings.Record, err error) {
		if err != nil {
			if errors.Is(err, ccsettings.ErrNotJSON) || errors.Is(err, ccsettings.ErrNotObject) {
				a.Refuse(err)
				return
			}
			a.Fail(err)
			return
		}
		b, _ := json.Marshal(rec)
		a.Step(string(b))
		a.Done()
	})
}

// revertClaude is the change that undoes a recorded write: the record of
// what was written, as the apply kept it, and of a write of items those that it added
// or dropped, the other way round.
func revertClaude(r confirm.Record) (json.RawMessage, error) {
	var rec ccsettings.Record
	if err := json.Unmarshal([]byte(r.Progress), &rec); err != nil || rec.File == "" {
		if err := json.Unmarshal([]byte(r.Details), &rec); err != nil {
			return nil, fmt.Errorf("change %s has no record of its write", r.ID)
		}
	}
	var cc stored.Claude
	_ = json.Unmarshal([]byte(r.Content), &cc)
	back := stored.Claude{Target: cc.Target, Folder: cc.Folder, Path: cc.Path, Revert: &rec, Add: rec.Did(false, cc.Drop), Drop: rec.Did(true, cc.Add)}
	if len(cc.Add)+len(cc.Drop) > 0 && len(back.Add)+len(back.Drop) == 0 {
		return nil, &api.Error{Code: "not_revertible", Exit: api.ExitError, Message: fmt.Sprintf("Change %s changed nothing, so there is nothing to undo.", r.ID)}
	}
	return json.Marshal(back)
}

// sandboxNow is the sandbox in effect for the folder a write targets (the
// entry for the entry's file); false for the user settings, which reach
// every folder.
func (m *Module) sandboxNow(cc stored.Claude) (string, bool) {
	short := cc.Folder
	if cc.Target == "entry" {
		short = core.EntryFolder
	}
	path, ok := values.FolderPath(m.c, short)
	if short == "" || !ok {
		return "", false
	}
	files, err := m.loc.Files(path)
	if err != nil {
		return "", false
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(short).Parts())}
	return view.SandboxLine(view.SandboxOf(ccsettings.ReadEffective(files, values.StartMode(m.c, m.c.Settings(), short)))), true
}
