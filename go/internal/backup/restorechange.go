package backup

// A restore is a confirmed change. The operation finds what the request
// names and plans the files in a worker; the proposal carries the planned
// files, and its description lists every target, so what the user confirms
// is exactly what is written. The apply checks each copy again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// stepStarted is the apply's marker once it began writing.
const stepStarted = "started"

// restoreContent is a restore change's content: what is asked for, and what the
// operation makes of it before it proposes the change.
type restoreContent struct {
	AddressOrID string `json:"address_or_id,omitempty" doc:"the session, by its address or its id"`
	Folder      string `json:"folder,omitempty" doc:"the folder all of whose sessions are restored, by its short name"`
	To          string `json:"to,omitempty" doc:"the path it is restored under, not its own place"`

	Request     RestoreArgs `json:"request" set:"command"` // what was asked for
	What        string      `json:"what" set:"command"`
	Session     string      `json:"session,omitempty" set:"command"` // a recorded session's id
	Destination string      `json:"destination" set:"command"`
	Items       []item      `json:"items" set:"command"`
	Skipped     []string    `json:"skipped,omitempty" set:"command"` // sessions in progress left out of a folder's restore
	Unreadable  []string    `json:"unreadable,omitempty" set:"command"`
	Missing     []string    `json:"missing,omitempty" set:"command"`
}

// subject is what a request names.
type subject struct {
	what string
	path string // a folder's path: its project and memory folders are covered
	sel  selection
	row  *sessionRow
}

func refuse(msg string) error {
	return &api.Error{Code: "restore_refused", Exit: api.ExitError, Message: msg}
}

// findSubject finds the folder or session a request names.
func (m *Module) findSubject(a RestoreArgs, rows []sessionRow) (subject, error) {
	if a.Folder != "" {
		in, err := m.gather()
		if err != nil {
			return subject{}, err
		}
		for _, f := range in.folders {
			if f.Short == a.Folder {
				return subject{what: "folder " + f.Short, path: f.Path}, nil
			}
		}
		return subject{}, refuse(fmt.Sprintf("This host has no folder %s (listed, the entry or removed); nestbox folders lists them.", a.Folder))
	}
	name := a.AddressOrID
	for i, r := range rows {
		if r.ID == name || r.Address != "" && r.Address == name || r.LocalID != "" && r.LocalID == name {
			return subject{what: "session " + label(r), row: &rows[i], sel: rowSelection(r)}, nil
		}
	}
	if strings.Contains(name, "/") || !sessionIDShape.MatchString(name) {
		return subject{}, refuse(fmt.Sprintf("This host has no session %s; nestbox sessions --all lists them.", name))
	}
	// A session no record knows: its transcript by its local id.
	return subject{what: "session " + name, sel: selection{Locals: []string{name}}}, nil
}

// heldMax is how many sessions a refusal names before it counts the
// rest.
const heldMax = 10

// heldText ends the refusal of a session the backups do not hold with
// the sessions they do hold, each by the name restore takes: its address
// when a record knows it, else its local id. No command lists them.
func heldText(held []string, rows []sessionRow) string {
	if len(held) == 0 {
		return ", nor of any other session."
	}
	var names []string
	seen := map[string]bool{}
	for _, id := range held {
		name := id
		for _, r := range rows {
			if r.LocalID == id || r.ID == id {
				name = label(r)
				break
			}
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	more := ""
	if len(names) > heldMax {
		more = fmt.Sprintf(" and %d more", len(names)-heldMax)
		names = names[:heldMax]
	}
	return "; give one of: " + strings.Join(names, ", ") + more + "."
}

func label(r sessionRow) string {
	if r.Address != "" {
		return r.Address
	}
	return r.ID
}

// rowSelection covers a recorded session's transcripts.
func rowSelection(r sessionRow) selection {
	s := selection{Locals: []string{r.LocalID, r.ID}}
	if r.Transcript != "" {
		s.Transcripts = []string{r.Transcript}
	}
	return s
}

// inPlace: a restore with this --to writes the files to their own place.
func inPlace(l layout.Layout, to string) bool {
	return to == "" || filepath.Clean(to) == filepath.Clean(l.ConfigDir) || resolved(to) == resolved(l.ConfigDir)
}

// planIn is what the planning worker gets.
type planIn struct {
	lay   layout.Layout
	dest  string
	names []string
	sub   subject
	to    string
}

// restoreOp plans a restore and proposes it.
func (m *Module) restoreOp(call *core.Call) {
	var a RestoreArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	a.AddressOrID, a.Folder, a.To = strings.TrimSpace(a.AddressOrID), strings.TrimSpace(a.Folder), strings.TrimSpace(a.To)
	if (a.AddressOrID == "") == (a.Folder == "") {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: "Name either one session (an address or an id) or one folder (--folder <name>)."})
		return
	}
	if a.To != "" && !filepath.IsAbs(a.To) {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "--to needs an absolute path."})
		return
	}
	dest := m.destination()
	if dest == "" {
		call.FailErr(refuse("No backup destination is set in backup.destination, so there is no backup to restore from."))
		return
	}
	var rows []sessionRow
	if err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = m.readSessions(tx); return }); err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	sub, err := m.findSubject(a, rows)
	if err != nil {
		call.FailErr(err)
		return
	}
	here := inPlace(m.c.Layout(), a.To)
	if here && sub.row != nil && sub.row.Active {
		call.FailErr(refuse(activeText(sub.what)))
		return
	}
	in, err := m.gather()
	if err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	pin := planIn{lay: m.c.Layout(), dest: dest, names: in.opts.Names, sub: sub, to: a.To}
	core.Go(m.c, "backup.plan", 0, pin, doPlan, func(p plan, err error) {
		if err != nil {
			call.FailErr(refuse("Nothing can be restored: " + err.Error()))
			return
		}
		items, skipped := p.Items, []string(nil)
		if here && a.Folder != "" {
			items, skipped = m.withoutActive(items)
		}
		same := 0
		for _, it := range items {
			if it.Same {
				same++
			}
		}
		switch {
		case len(items) == 0 && len(skipped) > 0:
			call.FailErr(refuse("The backed-up files of " + sub.what + " all belong to sessions in progress, which a restore in place leaves out; add --to <path> to restore elsewhere."))
			return
		case len(items) == 0 && a.Folder != "":
			call.FailErr(refuse("The backups hold no files of " + sub.what + "; nestbox folders lists the folders."))
			return
		case len(items) == 0:
			call.FailErr(refuse("The backups hold no " + sub.what + heldText(p.Held, rows)))
			return
		case same == len(items):
			call.FailErr(refuse(fmt.Sprintf("All %d backed-up files of %s are already in place with the backup's content.", same, sub.what)))
			return
		}
		rc := restoreContent{Request: a, What: sub.what, Destination: dest, Items: items, Skipped: skipped, Unreadable: p.Unreadable,
			Missing: p.Missing}
		if sub.row != nil {
			rc.Session = sub.row.ID
		}
		content, _ := json.Marshal(rc)
		prop, err := m.c.Changes().Propose(change.Proposal{Kind: KindRestore, Content: content, Caller: call.Caller, TTY: call.TTY})
		if err != nil {
			call.FailErr(err)
			return
		}
		call.Reply(prop)
	})
}

// doPlan is the planning worker.
func doPlan(_ context.Context, in planIn) (plan, error) {
	sel := in.sub.sel
	if in.sub.path != "" {
		sel = selection{Projects: transcriptMatch(in.lay, in.sub.path), Dirs: memoryCandidates(in.lay, in.sub.path)}
	}
	return makePlan(in.lay, in.dest, in.names, sel, in.to)
}

// withoutActive leaves out the files of the sessions in progress
// (Claude Code may be writing them) and names each with its count.
func (m *Module) withoutActive(items []item) (keep []item, skipped []string) {
	var rows []sessionRow
	if err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = m.readSessions(tx); return }); err != nil {
		m.c.Log().WarnErr("backup.restore", logx.Code(err, "db_read"), "the sessions in progress could not be read")
	}
	count := map[string]int{}
	var order []string
	for _, it := range items {
		name := ""
		for _, r := range rows {
			if r.Active && rowSelection(r).covers(m.c.Layout(), it.Path) {
				name = "session " + label(r)
				break
			}
		}
		if name == "" {
			keep = append(keep, it)
			continue
		}
		if count[name] == 0 {
			order = append(order, name)
		}
		count[name]++
	}
	for _, n := range order {
		skipped = append(skipped, fmt.Sprintf("%s (%d files)", n, count[n]))
	}
	return keep, skipped
}

func activeText(what string) string {
	return what + " is in progress and Claude Code may be writing its record, so it is not restored in place; add --to <path> to restore it elsewhere."
}

// planRestore checks a restore's content and describes it. The content
// must carry planned files: a restore is proposed by its own operation.
func (m *Module) planRestore(r change.PlanRequest) (change.Plan, error) {
	var rc restoreContent
	if err := json.Unmarshal(r.Content, &rc); err != nil || len(rc.Items) == 0 || rc.Destination == "" {
		return change.Plan{}, change.Refuse("restore_unplanned", "A restore is proposed with nestbox backup restore, which finds the backed-up files first.")
	}
	if rc.Destination != m.destination() {
		return change.Plan{}, change.Refuse("restore_other_destination",
			"The restore names "+rc.Destination+", which is not the backup destination backup.destination sets now.")
	}
	for _, it := range rc.Items {
		if !filepath.IsAbs(it.Target) || !filepath.IsLocal(filepath.FromSlash(it.Rel)) || !filepath.IsLocal(filepath.FromSlash(it.Run)) {
			return change.Plan{}, change.Refuse("restore_bad_item", "The restore names a file it cannot write: "+it.Target)
		}
	}
	// What confirming does to each file, said before the code is typed.
	var notes []string
	for _, it := range rc.Items {
		switch {
		case it.Same:
			notes = append(notes, "Leaves as it is, the same as the backup: "+it.Target)
		case it.Exists:
			notes = append(notes, "Replaces, renaming the file there "+preRestore+"<time> first: "+it.Target)
		default:
			notes = append(notes, "Writes: "+it.Target)
		}
	}
	for _, s := range rc.Skipped {
		notes = append(notes, "left out, in progress: "+s)
	}
	for _, u := range rc.Unreadable {
		notes = append(notes, "not considered, its manifest cannot be read: run "+u)
	}
	for _, f := range rc.Missing {
		notes = append(notes, "not restored, no intact copy in the backups: "+f)
	}
	files := "files"
	if len(rc.Items) == 1 {
		files = "file"
	}
	replaced := 0
	for _, it := range rc.Items {
		if it.Exists && !it.Same {
			replaced++
		}
	}
	var lines []string
	if replaced > 0 && len(rc.Items) > 1 {
		lines = append(lines, fmt.Sprintf("%d of them replace a file there, which is renamed %s<time> first.", replaced, preRestore))
	}
	for _, n := range notes {
		if strings.HasPrefix(n, "left out") || strings.HasPrefix(n, "not ") {
			lines = append(lines, confirm.Capital(n)+".")
		}
	}
	home := func(p string) string { return textfmt.HomePath(p, m.c.Layout().Home) }
	to := "its original place"
	if rc.Request.To != "" {
		to = home(rc.Request.To)
	}
	return change.Plan{Target: rc.What, Change: fmt.Sprintf("restore %s (%d %s) to %s", rc.What, len(rc.Items), files, to),
		Sentence: fmt.Sprintf("Restore %s (%d %s) from %s to %s?", rc.What, len(rc.Items), files,
			home(rc.Destination), targetText(rc.Items, to, home)),
		Lines:  lines,
		Timing: "now", Notes: notes, Targets: []confirm.Target{{File: "backup.restore"}}, Folder: rc.Request.Folder, NeedsConfirm: true}, nil
}

// targetText is where a restore writes: the file of a restore of one file
// and what is there now (none, a file it replaces, or one that matches the
// backup already); for more files, the place, as they are counted.
func targetText(items []item, place string, home func(string) string) string {
	if len(items) != 1 {
		return place
	}
	it := items[0]
	switch {
	case it.Same:
		return home(it.Target) + " (the same as the backup; left as it is)"
	case it.Exists:
		return home(it.Target) + " (the file there is kept with " + preRestore + "<time> added to its name)"
	}
	return home(it.Target) + " (no file there now)"
}

// restoredOutcome is the result line of a confirmed restore: what it
// restored and where.
func (m *Module) restoredOutcome(r confirm.Record) string {
	var rc restoreContent
	if json.Unmarshal([]byte(r.Content), &rc) != nil {
		return ""
	}
	name := rc.Request.AddressOrID
	if name == "" {
		name = rc.Request.Folder
	}
	to := "its original place"
	if rc.Request.To != "" {
		to = textfmt.HomePath(rc.Request.To, m.c.Layout().Home)
	}
	return name + " is restored to " + to + "."
}

// applyIn is what the restore worker gets.
type applyIn struct {
	lay   layout.Layout
	rc    restoreContent
	items []item
	plan  planIn // the request planned again: every item must be one of its files
}

// errNotPlanned: an item the request, planned again, does not give.
var errNotPlanned = errors.New("the restore names a file the backups do not hold for its request")

// planned checks that every item is a file the request's own plan writes,
// at the same target.
func planned(items []item, p plan) error {
	ok := map[[2]string]bool{}
	for _, it := range p.Items {
		ok[[2]string{it.Rel, it.Target}] = true
	}
	for _, it := range items {
		if !ok[[2]string{it.Rel, it.Target}] {
			return fmt.Errorf("%s: %w", it.Target, errNotPlanned)
		}
	}
	return nil
}

// applyRestore carries out a confirmed restore. One that a stopped warden
// left half done is not carried on: what it wrote and renamed stays.
func (m *Module) applyRestore(a *change.Applying) {
	if a.Progress() == stepStarted {
		a.Refuse(errors.New("the warden stopped during this restore; the files written and those renamed " + preRestore + "<time> stay; propose it again to restore the rest"))
		return
	}
	var rc restoreContent
	if err := json.Unmarshal([]byte(a.Change.Content), &rc); err != nil {
		a.Refuse(fmt.Errorf("the restore's content cannot be read: %w", err))
		return
	}
	items := rc.Items
	if rc.Destination != m.destination() {
		a.Refuse(errors.New("the backup destination changed since this restore was proposed; propose it again"))
		return
	}
	var rows []sessionRow
	if err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = m.readSessions(tx); return }); err != nil {
		a.Fail(logx.Code(err, "db_read"))
		return
	}
	sub, err := m.findSubject(rc.Request, rows)
	if err != nil {
		a.Refuse(err)
		return
	}
	in, err := m.gather()
	if err != nil {
		a.Fail(logx.Code(err, "db_read"))
		return
	}
	pin := planIn{lay: m.c.Layout(), dest: rc.Destination, names: in.opts.Names, sub: sub, to: rc.Request.To}
	if inPlace(m.c.Layout(), rc.Request.To) {
		for _, r := range rows {
			if rc.Session != "" && r.ID == rc.Session && r.Active {
				a.Refuse(errors.New(activeText(rc.What)))
				return
			}
		}
		if rc.Request.Folder != "" {
			items, _ = m.withoutActive(items)
			if len(items) == 0 {
				a.Refuse(errors.New("the files to restore all belong to sessions in progress now; add --to <path> to restore elsewhere"))
				return
			}
		}
	}
	a.Step(stepStarted)
	at := m.c.Now()
	core.Go(m.c, "backup.restore", 0, applyIn{lay: m.c.Layout(), rc: rc, items: items, plan: pin},
		func(ctx context.Context, in applyIn) (outcome, error) {
			p, err := doPlan(ctx, in.plan)
			if err != nil {
				return outcome{}, err
			}
			if err := planned(in.items, p); err != nil {
				return outcome{}, err
			}
			return applyRestore(ctx, in.lay, in.rc.Destination, in.rc.Request.To, in.items, at)
		},
		func(out outcome, err error) {
			if err != nil {
				m.c.Log().WarnErr("backup.restore", logx.Code(err, "restore_failed"), "the restore failed",
					"written", len(out.Written), "renamed", len(out.Renamed))
				a.Refuse(fmt.Errorf("%w (written %d, renamed %d)", err, len(out.Written), len(out.Renamed)))
				return
			}
			m.c.Log().Info("backup.restore", "restored", "what", rc.What, "written", len(out.Written),
				"renamed", len(out.Renamed), "same", len(out.Same))
			a.Done()
		})
}
