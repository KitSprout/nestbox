package backup

// A restore is a confirmed change. What is asked for names a session or a folder;
// before the change is planned a worker finds the backed-up files and what is at
// their places now, and the change keeps both beside its content. Its statement
// names what is replaced, and the apply writes over nothing else: it looks at each
// copy and each place again.

import (
	"cmp"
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
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// stepStarted is the apply's marker once it may have begun to write.
const stepStarted = "started"

// RestoreContent is a restore change's content: what is asked for.
type RestoreContent struct {
	Session string `json:"session,omitempty" doc:"the session, by its address or its id"`
	Folder  string `json:"folder,omitempty" doc:"the folder whose sessions and memory are restored, by its short name" is:"entry for the entry"`
	To      string `json:"to,omitempty" doc:"the path it is restored under, not its own place" is:"an absolute path; without it each file goes back to its own place"`
}

// restoreDetails are what nestbox keeps beside it: the files that were found when
// it was asked for, and then what became of them.
type restoreDetails struct {
	What        string   `json:"what"`
	Session     string   `json:"session,omitempty"` // a recorded session's id
	Destination string   `json:"destination"`
	Items       []item   `json:"items"`
	Skipped     []string `json:"skipped,omitempty"` // sessions in progress left out of a folder's restore
	Unreadable  []string `json:"unreadable,omitempty"`
	Missing     []string `json:"missing,omitempty"`
	Clash       []string `json:"clash,omitempty"` // files whose place a newer backup has another use for

	// Replaces are the files that it was stated to replace, whatever became of them.
	Replaces []string `json:"replaces,omitempty"`

	Stamp   string   `json:"stamp,omitempty"`   // what the names of the files kept end with, once it began
	Left    []string `json:"left,omitempty"`    // sessions in progress by then, left out too
	Written []string `json:"written,omitempty"` // the targets that hold the backup's files since
	Kept    []string `json:"kept,omitempty"`    // the names under which what was replaced is kept
}

// subject is what a request names.
type subject struct {
	what string
	path string // a folder's path: its project and memory folders are covered
	sel  selection
	row  *sessionRow
}

func refuse(msg string) error { return change.Refuse("restore_refused", msg) }

// entryName names the entry where a folder is named by its short name.
const entryName = "the entry"

// findSubject finds the folder or session a request names.
func (m *Module) findSubject(a RestoreContent, rows []sessionRow) (subject, error) {
	if a.Folder != "" {
		in, err := m.gather()
		if err != nil {
			return subject{}, err
		}
		for _, f := range in.folders {
			if f.Short == a.Folder {
				what := "folder " + f.Short
				if f.Short == core.EntryFolder {
					what = entryName
				}
				return subject{what: what, path: f.Path}, nil
			}
		}
		return subject{}, refuse(fmt.Sprintf("This host has no folder %s (listed, the entry or removed); nestbox folders lists them.", a.Folder))
	}
	name, addresses := a.Session, []string{a.Session}
	_ = m.c.Tx(func(tx *store.Tx) error { addresses = records.Addresses(records.Hosts(m.c, tx), name); return nil })
	for i, r := range rows {
		if r.ID == name || r.Address != "" && slices.Contains(addresses, r.Address) || r.LocalID != "" && r.LocalID == name {
			return subject{what: sessionLead + cmp.Or(r.Address, r.ID), row: &rows[i], sel: rowSelection(r)}, nil
		}
	}
	if strings.Contains(name, "/") || !sessionIDShape.MatchString(name) {
		return subject{}, refuse(fmt.Sprintf("This host has no session %s; nestbox sessions --all lists those of the account in use.", name))
	}
	// A session no record knows: its transcript by its local id.
	return subject{what: "session " + name, sel: selection{Locals: []string{name}}}, nil
}

// heldMax is how many sessions a refusal names before it counts the
// rest.
const heldMax = 10

// heldText ends the refusal of a session the backups do not hold with
// the sessions they do hold, each by the name restore takes: its address
// when a record knows it, else its local id. No command lists them. Those
// that shown does not hold for are of another account than the one in use, and
// are counted alone.
func heldText(held []string, rows []sessionRow, label func(sessionRow) string, shown func(account string) bool) string {
	if len(held) == 0 {
		return ", nor of any other session."
	}
	var names []string
	seen := map[string]bool{}
	unshown := 0
	for _, id := range held {
		name, account := id, ""
		for _, r := range rows {
			if r.LocalID == id || r.ID == id {
				name, account = label(r), r.Organization
				break
			}
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if !shown(account) {
			unshown++
			continue
		}
		names = append(names, name)
	}
	others := ""
	if unshown > 0 {
		others = fmt.Sprintf("; they hold %d of another account than the one in use", unshown)
	}
	if len(names) == 0 {
		return others + "."
	}
	slices.Sort(names)
	more := ""
	if len(names) > heldMax {
		more = fmt.Sprintf(" and %d more", len(names)-heldMax)
		names = names[:heldMax]
	}
	return "; give one of: " + strings.Join(names, ", ") + more + others + "."
}

// sessionLead begins the name of a session in a restore's record, before its address.
const sessionLead = "session "

// subjectText is what is restored, as a text names it: the record has a session's whole address.
func (m *Module) subjectText(what string) string {
	if address, is := strings.CutPrefix(what, sessionLead); is {
		return sessionLead + core.Address(m.c, address)
	}
	return what
}

func (m *Module) label(r sessionRow) string {
	if r.Address != "" {
		return core.Address(m.c, r.Address)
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

// toOption is how whoever asks gives another place: a session by the field, a person
// by the command's option.
func toOption(by change.Caller) string {
	if by.Class == decl.ToolProcess {
		return "give the field to, another path,"
	}
	return "add --to <path>"
}

// restoreAsked reads what is asked for and refuses what no restore can be.
func (m *Module) restoreAsked(r change.PlanRequest) (RestoreContent, error) {
	var a RestoreContent
	session := r.Caller.Class == decl.ToolProcess
	bad := func(terminal, tool string) error {
		if session {
			terminal = tool
		}
		return &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: terminal}
	}
	if err := json.Unmarshal(r.Content, &a); err != nil {
		return a, bad("The restore does not read.", "The content of a restore has session or folder, and to, each a text.")
	}
	a.Session, a.Folder, a.To = strings.TrimSpace(a.Session), strings.TrimSpace(a.Folder), strings.TrimSpace(a.To)
	if (a.Session == "") == (a.Folder == "") {
		return a, bad("Name either one session (an address or an id) or one folder (--folder <name>).",
			"A restore needs either session (an address or an id) or folder (a short name).")
	}
	if rest, ok := strings.CutPrefix(a.To, "~/"); ok { // as a person says it; a shell has written it out
		a.To = filepath.Join(m.c.Layout().Home, rest)
	}
	if a.To != "" {
		if !filepath.IsAbs(a.To) {
			return a, bad("--to needs an absolute path.", "The field to needs an absolute path.")
		}
		a.To = filepath.Clean(a.To)
	}
	return a, nil
}

// prepareRestore finds the files of a restore in a worker, before it is planned and
// stated.
func (m *Module) prepareRestore(r change.PlanRequest, done func(any, error)) {
	a, err := m.restoreAsked(r)
	if err != nil {
		done(nil, err)
		return
	}
	dest := m.destination()
	if dest == "" {
		done(nil, refuse("No backup destination is set in backup.destination, so there is no backup to restore from."))
		return
	}
	rows, err := m.sessionsNow()
	if err != nil {
		done(nil, err)
		return
	}
	sub, err := m.findSubject(a, rows)
	if err != nil {
		done(nil, err)
		return
	}
	if inPlace(m.c.Layout(), a.To) && sub.row != nil && sub.row.Active {
		done(nil, refuse(activeText(m.subjectText(sub.what), toOption(r.Caller))))
		return
	}
	in, err := m.gather()
	if err != nil {
		done(nil, err)
		return
	}
	pin := planIn{lay: m.c.Layout(), dest: dest, names: in.opts.Names, sub: sub, to: a.To}
	core.Go(m.c, "backup.plan", 0, pin, doPlan, func(p plan, err error) {
		if err != nil {
			done(nil, refuse("Nothing can be restored: "+m.errorText(err)))
			return
		}
		d := restoreDetails{What: sub.what, Destination: dest, Items: p.Items, Unreadable: p.Unreadable, Missing: p.Missing, Clash: p.Clash}
		if sub.row != nil {
			d.Session = sub.row.ID
		}
		if len(p.Items) == 0 && a.Folder == "" {
			done(nil, refuse("The backups hold no "+m.subjectText(sub.what)+heldText(p.Held, rows, m.label, m.c.Facts().OfAccountInUse)))
			return
		}
		done(d, nil)
	})
}

// sessionsNow reads the sessions' records.
func (m *Module) sessionsNow() (rows []sessionRow, err error) {
	if err := m.c.Tx(func(tx *store.Tx) (err error) { rows, err = m.readSessions(tx); return }); err != nil {
		return nil, logx.Code(err, "db_read")
	}
	return rows, nil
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
func (m *Module) withoutActive(items []item, rows []sessionRow) (keep []item, skipped []string) {
	count := map[string]int{}
	var order []string
	for _, it := range items {
		name := ""
		for _, r := range rows {
			if r.Active && rowSelection(r).covers(m.c.Layout(), it.Path) {
				name = "session " + m.label(r)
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
		skipped = append(skipped, n+" ("+filesText(count[n])+")")
	}
	return keep, skipped
}

func activeText(what, to string) string {
	return what + " is in progress and Claude Code may be writing its record, so it is not restored in place; " + to + " to restore it elsewhere."
}

// planRestore says what a restore of the files that were found does. A restore is
// planned with them alone: nothing that is asked for names a file.
func (m *Module) planRestore(r change.PlanRequest) (change.Plan, error) {
	d, ok := r.Found.(restoreDetails)
	a, err := m.restoreAsked(r)
	if err != nil {
		return change.Plan{}, err
	}
	if !ok {
		return change.Plan{}, change.Refuse("restore_unplanned", "The files of a restore have to be found before it is stated; ask for it again.")
	}
	if d.Destination != m.destination() {
		return change.Plan{}, refuse("The backup destination was changed while the files were looked for; ask for the restore again.")
	}
	rows, err := m.sessionsNow()
	if err != nil {
		return change.Plan{}, err
	}
	if inPlace(m.c.Layout(), a.To) {
		d.Items, d.Skipped = m.withoutActive(d.Items, rows)
		if len(d.Skipped) > 0 && a.Folder == "" {
			return change.Plan{}, refuse(activeText(m.subjectText(d.What), toOption(r.Caller)))
		}
	}
	same := 0
	for _, it := range d.Items {
		if it.Same {
			same++
		}
	}
	switch {
	case len(d.Items) == 0 && len(d.Skipped) > 0:
		return change.Plan{}, refuse("The backed-up files of " + m.subjectText(d.What) + " all belong to sessions in progress, which a restore in place leaves out; " + toOption(r.Caller) + " to restore elsewhere.")
	case len(d.Items) == 0:
		return change.Plan{}, refuse("The backups hold no files of " + m.subjectText(d.What) + "; nestbox folders lists the folders.")
	case same == len(d.Items):
		return change.Plan{}, refuse(fmt.Sprintf("All %d backed-up files of %s are already in place with the backup's content.", same, m.subjectText(d.What)))
	}
	for _, it := range d.Items {
		if it.replaces() {
			d.Replaces = append(d.Replaces, it.Target)
		}
	}
	folder := a.Folder
	for _, r := range rows {
		if folder == "" && r.ID == d.Session {
			folder = r.Folder
		}
	}
	what, sentence, lines := m.restoreText(a, d)
	return change.Plan{Target: d.What, What: what, Sentence: sentence, Lines: lines,
		Targets: restoreTargets(a, d.What), Folder: folder, Content: a, Details: d, NeedsConfirm: true}, nil
}

// restoreTargets are what a restore writes: the same files at the same place are one
// thing, and all restores are applied one after the other. The slash says that the
// key is no name of a setting, which others could lie in.
func restoreTargets(a RestoreContent, what string) []confirm.Target {
	return []confirm.Target{{File: "backup.restore", Key: "/" + what + " to " + a.To}}
}

// applyIn is what the restore worker gets.
type applyIn struct {
	lay  layout.Layout
	d    restoreDetails
	to   string
	at   func(string) // of applyRestore
	plan planIn       // the request planned again: every item must be one of its files
}

// applyOut is what it returns. An error is in it, since what was written before it
// counts.
type applyOut struct {
	outcome
	err error
}

// errNotPlanned: an item the request, planned again, does not give.
var errNotPlanned = errors.New("the backups do not hold it for this restore any more")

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
// left half done is not carried on: what it restored stays and is told.
func (m *Module) applyRestore(a *change.Applying) {
	var rc RestoreContent
	var d restoreDetails
	if err := errors.Join(json.Unmarshal([]byte(a.Change.Content), &rc), json.Unmarshal([]byte(a.Change.Details), &d)); err != nil {
		a.Refuse(fmt.Errorf("the restore's files cannot be read: %w", err))
		return
	}
	if a.Progress() != "" {
		m.cutOff(a, d)
		return
	}
	if core.JobRuns(m.c, jobs.Switch) { // the end of this warden would cut it off
		a.Later("it waits for the switch of nestbox's version under way")
		return
	}
	by := change.Caller{}
	if strings.Contains(a.Change.AskedBy, " of session ") {
		by.Class = decl.ToolProcess
	}
	unchanged := func(why string) { a.Refuse(errors.New(why)) }
	if d.Destination != m.destination() {
		unchanged("the backup destination was changed since; nothing was restored. " + askAgain)
		return
	}
	rows, err := m.sessionsNow()
	if err != nil {
		a.Fail(err)
		return
	}
	sub, err := m.findSubject(rc, rows)
	if err != nil {
		a.Refuse(err)
		return
	}
	in, err := m.gather()
	if err != nil {
		a.Fail(logx.Code(err, "db_read"))
		return
	}
	if inPlace(m.c.Layout(), rc.To) {
		d.Items, d.Left = m.withoutActive(d.Items, rows)
		switch {
		case len(d.Left) > 0 && rc.Folder == "":
			unchanged(activeText(m.subjectText(d.What), toOption(by)))
			return
		case len(d.Items) == 0:
			unchanged("its files all belong to sessions in progress now; nothing was restored. " + confirm.Capital(toOption(by)) + " to restore them elsewhere.")
			return
		}
	}
	d.Stamp = stampOf(m.c.Now())
	a.Wrote("", "", d)
	a.Step(stepStarted)
	m.restores(true)
	pin := planIn{lay: m.c.Layout(), dest: d.Destination, names: in.opts.Names, sub: sub, to: rc.To}
	core.Go(m.c, "backup.restore", 0, applyIn{lay: m.c.Layout(), d: d, to: rc.To, plan: pin, at: m.atRestore},
		func(ctx context.Context, in applyIn) (applyOut, error) {
			p, err := doPlan(ctx, in.plan)
			if err == nil {
				err = planned(in.d.Items, p)
			}
			if err != nil {
				return applyOut{err: err}, nil
			}
			out, err := applyRestore(ctx, in.lay, in.d.Destination, in.to, in.d.Items, in.d.Stamp, in.at)
			return applyOut{out, err}, nil
		},
		func(out applyOut, err error) {
			m.restores(false)
			m.restored(a, d, out.outcome, errors.Join(out.err, err))
		})
}

// restores says that a restore writes or has ended; one keeps the services and the
// warden from being restarted at once, as a backup does.
func (m *Module) restores(now bool) {
	m.restoring = now
	if now && !m.running {
		m.jobBegins()
		return
	}
	core.JobsChanged(m.c)
}

// restored records what a restore did, and how it ended.
func (m *Module) restored(a *change.Applying, d restoreDetails, out outcome, err error) {
	d.Written = out.Written
	for _, r := range out.Renamed {
		d.Kept = append(d.Kept, r.To)
	}
	a.Wrote("", "", d)
	if err == nil {
		m.c.Log().Info("backup.restore", "restored", "what", d.What, "written", len(out.Written),
			"renamed", len(out.Renamed), "same", len(out.Same))
		a.Done()
		return
	}
	m.c.Log().WarnErr("backup.restore", logx.Code(err, "restore_failed"), "the restore failed",
		"written", len(out.Written), "renamed", len(out.Renamed))
	if len(d.Written) == 0 {
		a.Step("") // no step was made that somebody could want to undo
	} else {
		a.Step(d.steps())
	}
	a.Refuse(errors.New(m.failedText(d, out.Same, err)))
}

// errCutOff: nestbox was stopped during a restore.
var errCutOff = errors.New("nestbox was stopped while it restored")

// cutOff ends a restore that the end of a warden cut off: a worker looks at what
// stands and clears away what is neither the old nor the new.
func (m *Module) cutOff(a *change.Applying, d restoreDetails) {
	m.restores(true)
	core.Go(m.c, "backup.restore", 0, d, func(_ context.Context, d restoreDetails) (outcome, error) {
		return standing(d.Items, d.Stamp), nil
	}, func(out outcome, err error) {
		m.restores(false)
		if d.Stamp == "" && len(out.Written)+len(out.Same) < len(d.Items) {
			// A version before did not record what it kept, nor what it had written.
			const stay = "the files that were written stay, and those that were replaced, with " + preRestore + "<time> added to their names"
			a.Step(stay)
			a.Refuse(errors.New(errCutOff.Error() + "; " + stay + ". Ask for the restore again for the rest."))
			return
		}
		if err == nil && len(out.Written)+len(out.Same) < len(d.Items) {
			err = errCutOff
		}
		m.restored(a, d, out, err)
	})
}
