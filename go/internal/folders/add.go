package folders

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// ExpiryContent is an expiry in the content of a change: a time with its
// zone, or a duration from now, and what happens then.
type ExpiryContent struct {
	At     string `json:"at" doc:"when it expires" is:"a time with its zone, or a length from now such as 30d"`
	Action string `json:"action" doc:"what happens then" is:"disable or remove"`
}

// AddContent is the content of the change that adds a folder.
type AddContent struct {
	Path    string         `json:"path" doc:"the folder's path"`
	Folder  string         `json:"folder,omitempty" doc:"the short name it gets, else one made of the folder's own name"`
	Expires *ExpiryContent `json:"expires,omitempty" doc:"when it is disabled or removed by itself"`
	// Yes: the command states the add and does not ask.
	Yes bool `json:"yes,omitempty" set:"command"`
	// Source is set by the warden only, for an add that carries out a
	// confirmed direct edit of folders.toml.
	Source string `json:"source,omitempty" set:"nestbox"`
}

// addDetails is what the plan decided and the apply follows: the resolved
// path, the short name reserved, the trust key and the expiry as a time.
type addDetails struct {
	Short      string  `json:"folder"`
	Path       string  `json:"path"`
	TrustKey   string  `json:"trust_key"`
	CoversHome bool    `json:"covers_home,omitempty"`
	Expires    *expiry `json:"expires,omitempty"`
	Resume     bool    `json:"resume,omitempty"`
}

// The steps of an add, in the order they are done and recorded.
const (
	stepList  = "list"
	stepTrust = "trust"
	stepSpec  = "spec"
	stepStart = "start"
)

// holdAdding keeps a new folder's service from starting until its trust and
// launch spec are in place.
const holdAdding = "adding"

// stateOnline is the online verdict that ends the wait of an add.
const stateOnline = "online"

// resolveExpiry turns the expiry of a content into a time with its zone; an
// error is a refusal.
func (m *Module) resolveExpiry(x *ExpiryContent) (*expiry, error) {
	if x == nil {
		return nil, nil
	}
	now := m.c.Now()
	at, err := parseWhen(x.At, now)
	if err != nil {
		return nil, refuse("bad_expiry", "%v.", err)
	}
	e := expiry{At: at, Action: x.Action}
	if err := validExpiry(e); err != nil {
		return nil, refuse("bad_expiry", "The expiry %v.", err)
	}
	if !at.After(now) {
		return nil, refuse("expiry_not_future", "The expiry time %s is not in the future.", whenText(at))
	}
	return &e, nil
}

// planAdd checks the path, chooses and reserves the short name and writes
// what the confirmation must say.
func (m *Module) planAdd(r change.PlanRequest) (change.Plan, error) {
	var ac AddContent
	if err := json.Unmarshal(r.Content, &ac); err != nil || ac.Path == "" {
		return change.Plan{}, refuse("bad_content", "Adding a folder needs its path.")
	}
	if x := ac.Expires; x != nil && r.Caller.Class == decl.Terminal && (x.At == "" || x.Action == "") {
		return change.Plan{}, usage("--expires and --expire-action go together.")
	}
	exp, err := m.resolveExpiry(ac.Expires)
	if err != nil {
		return change.Plan{}, err
	}
	abs, err := m.absolute(ac.Path, r.Caller)
	if err != nil {
		return change.Plan{}, err
	}
	if real, err := realPath(abs); err == nil {
		for _, e := range m.list() {
			if !sameFolder(e.Path, real) {
				continue
			}
			if _, adding := m.adding[e.Short]; adding {
				return m.resumePlan(e), nil
			}
			// A confirmed direct edit whose content is in force already:
			// settings that could not be used before it are put right.
			_, served := m.c.Facts().Enabled(e.Short)
			if _, edit := m.directEditOrigin(r); edit && !served && e.Short == ac.Folder {
				return m.resumePlan(e), m.usableName(e)
			}
		}
	}
	real, err := m.checkAddPath(ac.Path, r.Caller)
	if err != nil {
		return change.Plan{}, err
	}
	key, err := m.trustKey(real)
	if err != nil {
		return change.Plan{}, refuse("trust_key", "The trust key of %s cannot be worked out: %v.", real, err)
	}
	d := addDetails{Path: real, TrustKey: key, CoversHome: coversHome(key, m.home()), Expires: exp}
	now := m.c.Now()
	var refusal error
	if err := m.c.Tx(func(tx txn) error {
		taken, err := takenNames(tx)
		if err != nil {
			return err
		}
		// A folder a confirmed direct edit puts back on the list, as after
		// its entry could not be used, has its own name still.
		back := false
		if _, edit := m.directEditOrigin(r); edit && ac.Folder != "" {
			if back, err = nameOf(tx, ac.Folder, real); err != nil {
				return err
			}
		}
		isTaken := func(s string) bool { return taken[s] && !(back && s == ac.Folder) }
		if ac.Folder != "" {
			if err := checkShort(ac.Folder, isTaken); err != nil {
				refusal = refuse("bad_short", "%v. The first usable name is %q.", err, suggestShort(ac.Folder, isTaken))
				return nil
			}
			d.Short = ac.Folder
		} else {
			d.Short = shortFrom(filepath.Base(real), isTaken)
		}
		if back {
			return nil
		}
		return reserveName(tx, d.Short, real, now)
	}); err != nil {
		return change.Plan{}, err
	}
	if refusal != nil {
		return change.Plan{}, refusal
	}
	// The command waits for the service; a session's tools answer at once.
	timing := fmt.Sprintf("now; waits up to %s for the service to come online", shortDuration(keyAddWait.Get(m.c.Settings())))
	if r.Caller.Class == decl.ToolProcess {
		timing = "now; changes_confirm does not wait for the service to come online, 'nestbox status' shows when it is"
	}
	notes := m.addNotes(d, key, real)
	shown := m.homeShort(real)
	sentence := fmt.Sprintf("Add %s as %s and start its service.", shown, d.Short)
	lines := notes
	if x := d.Expires; x != nil {
		// The expiry is said in the statement's own line; its note is
		// for the description.
		lines = lines[:len(lines)-1]
		sentence += fmt.Sprintf(" It is %s when idle at %s", map[string]string{actionDisable: "disabled", actionRemove: "removed"}[x.Action],
			whenText(x.At))
		if x.Action == actionRemove {
			sentence += "; nothing on disk is deleted"
		}
		sentence += "."
	}
	p := change.Plan{
		Target:   "folder " + d.Short,
		Change:   "add " + shown,
		Timing:   timing,
		Affected: nil,
		Notes:    notes,
		Sentence: sentence,
		// What else the add does, before the question.
		Lines:        lines,
		Targets:      addTargets(real),
		Folder:       d.Short,
		NeedsConfirm: true,
		Yes:          ac.Yes,
		Details:      d,
	}
	ac.Yes = false // what the command was told, and no part of the change
	p.Content = ac
	if id, ok := m.directEditOrigin(r); ok {
		p.NeedsConfirm, p.Source = false, "the direct edit confirmed as change "+id
	}
	return p, nil
}

// addTargets are what an add writes: the entry of the folder at path, which has
// no name of its own before.
func addTargets(path string) []confirm.Target {
	return []confirm.Target{{File: settings.FoldersFile.Name(), Key: path}}
}

// folderTargets are what a change of a listed folder writes: the folder's own
// entry, so that of two that wait the newer one counts, and in it the keys.
func folderTargets(short string, keys ...string) []confirm.Target {
	out := []confirm.Target{{File: settings.FoldersFile.Name(), Folder: short}}
	for _, k := range keys {
		out = append(out, confirm.Target{File: settings.FoldersFile.Name(), Folder: short, Key: k})
	}
	return out
}

// usableName refuses the short name of a listed folder that is new and whose
// name an add would refuse.
func (m *Module) usableName(e entry) error {
	var refusal error
	err := m.c.Tx(func(tx txn) error {
		own, err := nameOf(tx, e.Short, e.Path)
		if err != nil || own {
			return err
		}
		taken, err := takenNames(tx)
		if err != nil {
			return err
		}
		if err := checkShort(e.Short, func(s string) bool { return taken[s] }); err != nil {
			refusal = refuse("bad_short", "%v.", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return refusal
}

// resumePlan is the plan of an add asked for again while the folder is on
// the list with its add unfinished: it needs no new confirmation, since the
// first one stands, and carries on from the first step not done.
func (m *Module) resumePlan(e entry) change.Plan {
	key, _ := m.trustKeyOf(e.Short, resolveLoose(e.Path))
	return change.Plan{
		Target:   "folder " + e.Short,
		Change:   fmt.Sprintf("finish adding %s from the first step not done", e.Path),
		Sentence: fmt.Sprintf("Finish adding %s as %s from the first step not done, now.", e.Path, e.Short),
		Timing:   "now", Targets: addTargets(resolveLoose(e.Path)), Folder: e.Short, NeedsConfirm: false,
		Details: addDetails{Short: e.Short, Path: e.Path, TrustKey: key, CoversHome: coversHome(key, m.home()),
			Expires: e.Expires, Resume: true},
	}
}

// addNotes are the lines the add confirmation states beside the target and
// the change: how far the trust reaches and what it means, as Claude Code's own
// question says it, and a warning where the home directory is covered.
func (m *Module) addNotes(d addDetails, key, real string) []string {
	what := "the folder and everything under it"
	if key != real {
		what = "the whole git repository at " + m.homeShort(key)
	}
	trust := "This trusts " + what + ", except git repositories nested in it."
	if was, err := m.global().trusted(key); err == nil && was {
		trust = "Claude Code already trusts " + what + ", except git repositories nested in it."
	}
	notes := []string{trust + " Sessions there can read, edit and run files; its hooks, MCP servers, permission rules and " +
		"helper commands apply without asking."}
	switch {
	case real == m.home():
		notes = append(notes, "Warning: this is the home directory; everything under it, nestbox's own data included, is inside this folder's working folder.")
	case d.CoversHome:
		notes = append(notes, "Warning: the home directory is part of what is trusted.")
	}
	if d.Expires != nil {
		notes = append(notes, expiryNote(*d.Expires, nil))
	}
	return notes
}

// homeShort writes a path under the home folder with ~.
func (m *Module) homeShort(p string) string { return textfmt.HomePath(p, m.home()) }

// expiryNote says what an expiry does.
func expiryNote(x expiry, affected []string) string {
	s := fmt.Sprintf("Expires at %s: then %s when idle, without asking again; nothing on disk is deleted.",
		whenText(x.At), map[string]string{actionDisable: "disabled", actionRemove: "removed"}[x.Action])
	if len(affected) > 0 {
		s += " Affected now: " + joinItems(affected) + "."
	}
	return s
}

// endedAdd gives back the short name a pending add reserved.
func (m *Module) endedAdd(r confirm.Record) {
	var d addDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Resume || d.Short == "" {
		return
	}
	if err := m.c.Tx(func(tx txn) error { return releaseName(tx, d.Short) }); err != nil {
		m.c.Log().WarnErr("folders.add", logx.Code(err, "db_write"), "a reserved short name could not be released", "folder", d.Short)
	}
}

// addOutcome says, once an add is applied, whether the folder's service came
// online.
func (m *Module) addOutcome(r confirm.Record) string {
	var d addDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Short == "" {
		return ""
	}
	if m.c.Facts().Online(ipc.Folder(d.Short)).State == stateOnline {
		// A folder starts with no session, so the app shows it only as a folder
		// of this computer.
		return fmt.Sprintf("%s is online in the Claude app: Code, Devices, this computer, %s.", d.Short, filepath.Base(d.Path))
	}
	return d.Short + " was added, but its service is not online yet; run 'nestbox status' to check."
}

// addWaiting says, of an add still waiting for its service, that the folder
// is added and its service not online yet.
func addWaiting(r confirm.Record) string {
	var d addDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Short == "" {
		return ""
	}
	return d.Short + " was added, but its service is not online yet; run 'nestbox status' to check."
}

// applyAdd carries out a confirmed add by its recorded steps.
func (m *Module) applyAdd(a *change.Applying) {
	var d addDetails
	if err := json.Unmarshal([]byte(a.Change.Details), &d); err != nil {
		a.Refuse(fmt.Errorf("the add has no details: %w", err))
		return
	}
	if m.adding[d.Short].Since.IsZero() {
		m.adding[d.Short] = addingState{Step: "starting", Since: m.c.Now()}
	}
	steps := []step{
		{stepList, func(done func(error)) {
			if d.Expires != nil && !d.Expires.At.After(m.c.Now()) {
				_ = m.c.Tx(func(tx txn) error { return releaseName(tx, d.Short) })
				delete(m.adding, d.Short)
				a.Refuse(fmt.Errorf("the expiry time %s passed before the add was confirmed", whenText(d.Expires.At)))
				return
			}
			done(m.addToList(d))
		}},
		{stepTrust, func(done func(error)) { m.trustFor(d.Short, d.TrustKey, done) }},
		{stepSpec, func(done func(error)) {
			m.c.Services().InvalidateSpecs()
			done(nil)
		}},
		{stepStart, func(done func(error)) {
			m.c.Services().Release(ipc.Folder(d.Short), holdAdding)
			done(nil)
		}},
	}
	m.runSteps(a, steps, func(name string) { m.adding[d.Short] = addingState{Step: name, Since: m.adding[d.Short].Since} },
		func() { m.waitOnline(a, d.Short) })
}

// addToList writes the folder's entry, keeps its service from starting
// before its trust is in place, and makes the folder known and enabled.
func (m *Module) addToList(d addDetails) error {
	if err := m.appendEntry(d.Short, d.Path, d.Expires); err != nil {
		return err
	}
	if err := m.c.Tx(func(tx txn) error { return useName(tx, d.Short, d.Path, m.c.Now()) }); err != nil {
		return err
	}
	m.c.Services().Hold(ipc.Folder(d.Short), holdAdding)
	m.c.Publish(facts.SetEnabled(d.Short, true))
	m.c.Publish(facts.SetPathPresent(d.Short, true))
	return nil
}

// waitOnline ends an add or an enable once the folder's service is online,
// or after folders.add_wait: the change is applied either way, and the
// online module goes on judging the folder.
func (m *Module) waitOnline(a *change.Applying, short string) {
	if m.c.Facts().Online(ipc.Folder(short)).State == stateOnline {
		m.finishAdd(a, short)
		return
	}
	wait := keyAddWait.Get(m.c.Settings())
	t := m.c.At(m.c.Now().Add(wait), core.Judge, "add_wait", func() {
		if _, ok := m.onlineWait[short]; ok {
			m.c.Log().Info("folders.add", "the change ended without the service coming online in time", "folder", short, "wait", wait.String())
			m.finishAdd(a, short)
		}
	})
	m.onlineWait[short] = onlineWait{a: a, timer: t}
	a.Rest()
}

func (m *Module) finishAdd(a *change.Applying, short string) {
	if w, ok := m.onlineWait[short]; ok {
		if w.timer != nil {
			w.timer.Stop()
		}
		delete(m.onlineWait, short)
	}
	delete(m.adding, short)
	a.Done()
}

// onFactOnline ends the wait of an add or an enable whose folder came
// online.
func (m *Module) onFactOnline(ch facts.Change) {
	v, ok := ch.New.(facts.Verdict)
	if !ok || v.State != stateOnline {
		return
	}
	short := ch.Service.Name
	if m.trustRetried[short] {
		// The service runs with the trust nestbox wrote: the matter is over.
		delete(m.trustRetried, short)
		delete(m.trustMoved, short)
		m.c.Services().Release(ch.Service, holdTrust)
		m.c.Resolve(events.CodeFolderNeedsAction, short, holdTrust)
	}
	if w, ok := m.onlineWait[short]; ok {
		m.finishAdd(w.a, short)
	}
}

type addingState struct {
	Step  string
	Since time.Time
}

type onlineWait struct {
	a     *change.Applying
	timer *core.Timer
}

// shortDuration writes a duration without trailing zero units: 3m, not 3m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
