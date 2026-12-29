package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/view"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// claudeWriteTimeout bounds one write of a Claude Code settings file.
const claudeWriteTimeout = 30 * time.Second

// ClaudeContent is the content of a change of one Claude Code setting: the target
// file, the key path and one operation. A revert carries the record of the
// write it undoes.
type ClaudeContent struct {
	Target string             `json:"target,omitempty" doc:"the file it is written into, local where a folder is named alone" is:"user, entry, local or shared"`
	Folder string             `json:"folder,omitempty" doc:"the folder of a local or shared file, by its short name"`
	Path   string             `json:"key_path" doc:"the setting, its parts separated by dots, a part with a dot of its own in double quotes"`
	Value  json.RawMessage    `json:"value,omitempty" doc:"the new value, as JSON"`
	Remove bool               `json:"remove,omitempty" doc:"take the setting out of the file"`
	Add    decl.Items         `json:"add,omitempty" doc:"what to add to a list, as JSON" is:"an item, or a list of several"`
	Drop   decl.Items         `json:"drop,omitempty" doc:"what to take out of a list, as JSON" is:"an item, or a list of several"`
	Revert *ccsettings.Record `json:"revert,omitempty" set:"nestbox"`
}

// normal is the content in its one form: a folder named alone means its local file.
func (cc ClaudeContent) normal() ClaudeContent {
	switch {
	case cc.Folder == core.EntryFolder && cc.Target == "entry":
		cc.Folder = ""
	case cc.Target == "" && cc.Folder != "":
		cc.Target = "local"
	}
	return cc
}

// check refuses a content without one place and one operation, in the words of a
// person at a terminal or of a session.
func (cc ClaudeContent) check(terminal bool) error {
	said := func(typed, proposed string) error {
		if terminal {
			return usage(typed)
		}
		return usage(proposed)
	}
	inFolder := cc.Target == "local" || cc.Target == "shared"
	switch {
	case cc.Target == "" || !inFolder && cc.Folder != "":
		return said("Name exactly one target: --user, --entry or --folder <name>.", "Name one target: user, entry, or local or shared with a folder.")
	case inFolder && cc.Folder == "":
		return said("--shared goes with --folder <name>.", "The target "+cc.Target+" goes with a folder.")
	}
	if n := len(cc.ops()); n != 1 {
		return said("Give exactly one operation: a value, --remove, --add <item> or --drop <item>.", "Give one of value, remove, add and drop.")
	}
	return noListItem(cc.Path, append(slices.Clip(cc.Add), cc.Drop...))
}

// ops are the operations it names; there is to be one.
func (cc ClaudeContent) ops() []ccsettings.Change {
	var out []ccsettings.Change
	if len(cc.Value) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpSet, Value: cc.Value})
	}
	if cc.Remove {
		out = append(out, ccsettings.Change{Op: ccsettings.OpRemove})
	}
	if len(cc.Add) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpAddItem, Items: cc.Add})
	}
	if len(cc.Drop) > 0 {
		out = append(out, ccsettings.Change{Op: ccsettings.OpRemoveItem, Items: cc.Drop})
	}
	return out
}

// of is the folder whose file it is, the entry, or "" for the user settings.
func (cc ClaudeContent) of() string {
	if cc.Target == "entry" {
		return core.EntryFolder
	}
	return cc.Folder
}

// file finds the settings file of a target: the user settings, the entry
// folder's .claude/settings.json, or a listed folder's local file (where
// Claude Code reads it: the repository root, the main checkout) or shared
// file; and the other listed folders that read the same one.
func (m *Module) file(cc ClaudeContent) (ccsettings.File, []string, error) {
	switch cc.Target {
	case "user":
		return ccsettings.File{Scope: ccsettings.User, Path: m.c.Layout().UserSettings()}, nil, nil
	case "entry":
		return ccsettings.File{Scope: ccsettings.Shared, Path: m.c.Layout().EntryProjectSettings()}, nil, nil
	case "managed":
		return ccsettings.File{}, nil, change.Refuse("settings_managed", "Managed settings are never written by nestbox.")
	case "local", "shared":
	default:
		return ccsettings.File{}, nil, usage("The target is user, entry, local or shared, not " + cc.Target + ".")
	}
	path, ok := values.FolderPath(m.c, cc.Folder)
	if !ok {
		return ccsettings.File{}, nil, usage(fmt.Sprintf("There is no listed folder %s.", cc.Folder))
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
// change is applied, is refused.
func (m *Module) planWrite(cc ClaudeContent, after *settings.Set) (ccsettings.Write, []string, error) {
	f, others, err := m.file(cc)
	if err != nil {
		return ccsettings.Write{}, nil, err
	}
	p, err := ccsettings.ParsePath(cc.Path)
	if err != nil {
		return ccsettings.Write{}, nil, usage(err.Error())
	}
	content, readErr := ccsettings.Read(f)
	if readErr == nil {
		p = content.Find(p)
	}
	_, blocked := ccsettings.Blocked(p, keyBlacklistSettings.Get(m.c.Settings()))
	if e, stays := ccsettings.Blocked(p, keyBlacklistSettings.Get(after)); blocked && stays {
		return ccsettings.Write{}, nil, change.Refuse("blacklisted",
			fmt.Sprintf("%s is covered by %s in blacklist.settings; nestbox never writes it.", cc.Path, e))
	}
	if readErr != nil {
		return ccsettings.Write{}, nil, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", f.Path, readErr))
	}
	ops := cc.ops()
	if len(ops) != 1 {
		return ccsettings.Write{}, nil, usage("Give one of value, remove, add and drop for " + cc.Path + ".")
	}
	ops[0].Path = p
	w, err := ccsettings.Plan(content, ops[0])
	if err != nil {
		switch {
		case errors.Is(err, ccsettings.ErrNoChange):
			// Kept as it is: applying a change whose value is in the file
			// already finishes it; a proposal shows the message.
			if text := noItemText(cc); text != "" {
				err = errors.New(text)
			}
			return w, nil, noChange{usage(err.Error())}
		case errors.Is(err, ccsettings.ErrManaged):
			return w, nil, change.Refuse("settings_managed", err.Error())
		case errors.Is(err, ccsettings.ErrNotJSON), errors.Is(err, ccsettings.ErrNotObject):
			return w, nil, change.Refuse("settings_file_invalid", fmt.Sprintf("%s is not valid JSON or not an object; "+
				"nothing was changed: %v", f.Path, err))
		}
		return w, nil, usage(err.Error())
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
	var cc ClaudeContent
	if err := json.Unmarshal(r.Content, &cc); err != nil {
		return change.Plan{}, usage("The content of a Claude Code setting change does not read: " + err.Error())
	}
	if cc.Revert != nil {
		return m.planClaudeRevert(cc)
	}
	cc = cc.normal()
	if err := cc.check(r.Caller.Class == decl.Terminal); err != nil {
		return change.Plan{}, err
	}
	w, others, err := m.planWrite(cc, m.c.Settings())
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
	return change.Plan{Target: w.File.Path, What: writeText(w),
		Sentence: claudeSummary(w, cc.in(others)), Lines: writeRows(cc, w, others, sandbox), Diff: w.Diff,
		NeedsConfirm: true, Targets: claudeTargets(w), Folder: cc.of(), Content: cc, Details: w.Record()}, nil
}

// claudeTargets are what a write is about, as the record of a change has it: a value,
// or items of a list.
func claudeTargets(w ccsettings.Write) []confirm.Target {
	return itemTargets(confirm.Target{File: w.File.Path, Key: w.Path.String()}, w.Items)
}

// itemTargets are the items of the list at t, a target each; t itself without any.
func itemTargets(t confirm.Target, items []json.RawMessage) []confirm.Target {
	if len(items) == 0 {
		return []confirm.Target{t}
	}
	out := make([]confirm.Target, len(items))
	for i, it := range items {
		var v any
		_ = json.Unmarshal(it, &v)
		b, _ := json.Marshal(v) // in one form, however it was written
		out[i], out[i].Item = t, string(b)
	}
	return out
}

// storedClaude takes up a change that an earlier build stored: it added or dropped one
// item, a list among them, and named the key alone as what it is about.
func storedClaude(r *confirm.Record) {
	var cc struct{ Add, Drop json.RawMessage }
	var whole ClaudeContent
	if len(r.Targets) != 1 || r.Targets[0].Item != "" || json.Unmarshal([]byte(r.Content), &cc) != nil || json.Unmarshal([]byte(r.Content), &whole) != nil {
		return
	}
	switch {
	case len(cc.Add) > 0:
		whole.Add = decl.Items{cc.Add}
		r.Targets = itemTargets(r.Targets[0], whole.Add)
	case len(cc.Drop) > 0:
		whole.Drop = decl.Items{cc.Drop}
		r.Targets = itemTargets(r.Targets[0], whole.Drop)
	default:
		return
	}
	r.Content = asJSON(whole)
}

// planClaudeRevert plans writing back the recorded value before. Where the
// value was changed since, both are shown: confirming writes back the
// recorded one, rejecting keeps the present one.
func (m *Module) planClaudeRevert(cc ClaudeContent) (change.Plan, error) {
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
		return change.Plan{}, change.Refuse("settings_file_unwritable", fmt.Sprintf("%s cannot be read: %v", f.Path, err))
	}
	rev, err := ccsettings.Revert(content, rec)
	if err != nil {
		if errors.Is(err, ccsettings.ErrNoChange) {
			return change.Plan{}, usage(fmt.Sprintf("%s in %s has the value before already.", rec.Path, rec.File))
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
	in := "in " + values.Home(rec.File)
	if cc.Target != "" {
		in = cc.in(others)
	}
	what := "write back the value of " + key + " before nestbox's write"
	p := change.Plan{Target: rec.File, What: what, Diff: rev.Write.Diff,
		Sentence: revertSummary(key, in, rec.Before, rev.Changed), Lines: writeRows(cc, rev.Write, others, ""),
		NeedsConfirm: true, Targets: claudeTargets(rev.Write), Folder: cc.of(), Details: rev.Write.Record()}
	if rev.Changed {
		p.Lines = append(p.Lines, fmt.Sprintf("Changed since nestbox wrote it: now %s; a yes puts back what it was before that write, %s",
			valueText(rev.Present), valueText(rec.Before)))
	}
	return p, nil
}

// hasParts says whether a value is a list or a group.
func hasParts(v ccsettings.Value) bool {
	_, list := itemsIn(v)
	_, group := membersOf(v)
	return list || group
}

// writeText says a Claude Code setting write in words: "set model to
// \"opus\"", "remove model", "add \"Bash(ls)\" to permissions.allow".
func writeText(w ccsettings.Write) string {
	path := w.Path.String()
	switch w.Op {
	case ccsettings.OpRemove:
		return "remove " + path
	case ccsettings.OpAddItem:
		return fmt.Sprintf("add %s to %s", asWritten(w.Items), path)
	case ccsettings.OpRemoveItem:
		return fmt.Sprintf("drop %s from %s", asWritten(w.Items), path)
	}
	return fmt.Sprintf("set %s to %s", path, w.Value)
}

// asWritten are items as JSON writes them.
func asWritten(items []json.RawMessage) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = string(it)
	}
	return strings.Join(out, ", ")
}

// noItemText says that a list has every item to add already, or none to drop; "" for
// any other change.
func noItemText(cc ClaudeContent) string {
	switch {
	case len(cc.Add) > 0:
		return cc.Path + " has " + itemsText(cc.Add) + " already"
	case len(cc.Drop) > 0:
		return cc.Path + " does not have " + itemsText(cc.Drop)
	}
	return ""
}

// revertSummary says that the value before a write is put back; changed, that
// somebody has written another one since. Of a list or a group it does not name what
// is in it: the rows say what changes, and the rest may be a secret.
func revertSummary(key, in string, before ccsettings.Value, changed bool) string {
	text := "Put " + key + " back as it was before " + in
	if !before.Present {
		text = "Remove " + key + " again " + in
	} else if v, short := values.Short(values.Shown(before.Raw)); short && !hasParts(before) {
		text = "Put " + key + " back to " + v + " " + in
	}
	if changed {
		text += ", though it was changed since"
	}
	return text + "."
}

// claudeTiming says when a Claude Code setting takes effect, as the words
// after "applies"; for a key nestbox does not know, Claude Code decides, in
// new sessions at the latest.
func claudeTiming(p ccsettings.Path, op ccsettings.Op) string {
	s := p.String()
	switch {
	case s == "model" || s == "effortLevel" || s == "modelSettings" || s == "permissions.defaultMode" ||
		strings.HasPrefix(s, "modelSettings."):
		return "to new sessions"
	case strings.HasPrefix(s, "permissions.additionalDirectories") && (op == ccsettings.OpRemove || op == ccsettings.OpRemoveItem):
		return "at once to additions; a removed working folder needs its session restarted"
	case view.HeadingOf(s) == view.HeadingOther:
		return "to new sessions, maybe sooner"
	}
	return "at once, also in running sessions"
}

// claudeOutcome is what is true of a Claude Code setting once its change is
// applied: "cleanupPeriodDays is 30 in ~/.claude/settings.json.",
// "permissions.allow has \"Bash(ls)\" in ~/web/.claude/settings.json.".
func claudeOutcome(r confirm.Record) string {
	var cc ClaudeContent
	var rec ccsettings.Record
	if json.Unmarshal([]byte(r.Content), &cc) != nil || json.Unmarshal([]byte(r.Details), &rec) != nil || rec.File == "" {
		return ""
	}
	key, file := rec.Path.String(), values.Home(rec.File)
	switch {
	case cc.Revert != nil && !rec.Written.Present, cc.Revert == nil && cc.Remove:
		return fmt.Sprintf("%s is removed from %s.", key, file)
	case cc.Revert != nil:
		return fmt.Sprintf("%s is %s in %s.", key, rec.Written.Raw, file)
	case len(cc.Add) > 0:
		return fmt.Sprintf("%s has %s in %s.", key, asWritten(cc.Add), file)
	case len(cc.Drop) > 0:
		return fmt.Sprintf("%s no longer has %s in %s.", key, asWritten(cc.Drop), file)
	}
	return fmt.Sprintf("%s is %s in %s.", key, cc.Value, file)
}

// applyClaude writes the setting, re-planned from the file as it is now, in
// a worker by the shared-file rule, and records the write.
func (m *Module) applyClaude(a *change.Applying) {
	var cc ClaudeContent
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
		if present, err := content.Get(rec.Path); err == nil && !present.Equal(d.Before) && !present.Equal(d.Written) {
			a.Refuse(meanwhile(rec.Path.String(), cc.of(), claudeCell(present)))
			return
		}
		if w, err = ccsettings.Plan(content, ch); err != nil {
			if errors.Is(err, ccsettings.ErrNoChange) {
				a.Done()
				return
			}
			a.Refuse(err)
			return
		}
	} else {
		var err error
		if w, _, err = m.planWrite(cc, m.c.Settings()); err != nil {
			if errors.Is(err, ccsettings.ErrNoChange) {
				a.Done()
				return
			}
			a.Refuse(err)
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
// what was written, as the apply kept it.
func revertClaude(r confirm.Record) (json.RawMessage, error) {
	var rec ccsettings.Record
	if err := json.Unmarshal([]byte(r.Progress), &rec); err != nil || rec.File == "" {
		if err := json.Unmarshal([]byte(r.Details), &rec); err != nil {
			return nil, fmt.Errorf("change %s has no record of its write", r.ID)
		}
	}
	var cc ClaudeContent
	_ = json.Unmarshal([]byte(r.Content), &cc)
	return json.Marshal(ClaudeContent{Target: cc.Target, Folder: cc.Folder, Path: cc.Path, Revert: &rec})
}

// sandboxNow is the sandbox in effect for the folder a write targets (the
// entry for the entry's file); false for the user settings, which reach
// every folder.
func (m *Module) sandboxNow(cc ClaudeContent) (string, bool) {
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
