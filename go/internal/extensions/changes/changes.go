// Package changes is how an installed extension is changed: as a change of nestbox like
// any other, stated, confirmed, recorded and, where the state before can be put back,
// undone. What is kept of the extensions the module extensions gives it, and writes.
package changes

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Book is what the module extensions keeps. It is asked in the loop.
type Book interface {
	// Now is the extension name as it is kept and as its files are; false when none is
	// installed.
	Now(name string) (*extform.Installed, extform.Row, bool)
	// Write writes what is chosen for the extension, nil to take it away; text is the
	// manifest that it takes up, "" to keep the one before.
	Write(name string, r *extform.Record, text string) error
	// Moving are the extensions with such a note.
	Moving() []string
	// Note notes a move of the extension's data, "" for none any more; Switch is Write
	// with the note in one.
	Note(name, moving string) error
	Switch(name string, r *extform.Record, text, moving string) error
	// Changed tells the other modules that the extension is another now.
	Changed(name string)
	// ServiceRuns says whether the background service of the extension runs.
	ServiceRuns(name string) bool
	// StopService has nothing of the extension run from now on until it is Changed,
	// stops its background service and calls done once that has ended.
	StopService(name string, done func(error))
	// Renewed says that the code of the extension is taken up anew, so that its background
	// service starts again once it is Changed, also one that is told of its choices.
	Renewed(name string)
	// SecretsGiven says that secret settings of the extension have new values, which its
	// configuration does not show.
	SecretsGiven(name string)
	// Quiet calls done once no command of the extension runs any more.
	Quiet(name string, done func(error))
	// Swept calls done once no version of the extension is being deleted that nothing
	// needs; none is from then on while a change of it is applied.
	Swept(name string, done func())
	// Environ is what a program runs with that nobody at a terminal asked for; false
	// while that is not known.
	Environ() ([]string, bool)
	// ReportReason is why its last report was not taken; "" when it was.
	ReportReason(name string) string
	// MaxBodyKB is the largest message that this host takes, in kilobytes; 0 for no limit.
	MaxBodyKB() int
}

// Module carries out the changes of extensions.
type Module struct {
	c    core.Core
	book Book
	// looks are what was fetched and checked for a menu or a proposal, by a token of
	// its own; what a change needs of it beside its record is kept until the change ends.
	looks map[string]*looked
	last  int
	// busy are the extensions that a change prepares or switches now, and stops ends the
	// preparation of a change, by the change.
	busy  map[string]bool
	stops map[string]func()
	// settling are who waits for the data of an extension to be in its place.
	settling map[string][]func(error)
	// after is what the switch before has left to do, and ends are who waits for the end
	// of an update, by the extension.
	after after
	ends  map[string]func(why string)
}

// Declare declares the kinds of change and what goes with them.
func Declare(d *decl.Decl) {
	d.ChangeKind(
		decl.ChangeKind{Name: extform.KindSet, Content: extform.SetContent{}, Session: true,
			Doc:    "Changes the settings of an extension and what Claude may run of it.",
			Undone: "the choices before; of a secret setting nestbox keeps no former value"},
		decl.ChangeKind{Name: extform.KindRemove, Content: extform.RemoveContent{}, Session: true,
			Doc:     "Removes an extension and keeps its data.",
			Instead: "`nestbox extensions add` adds it again, and it takes up its data"},
		decl.ChangeKind{Name: extform.KindAdd, Content: extform.AddContent{}, Session: true,
			Doc:     "Adds an extension from a folder, an address or the list of extensions.",
			Instead: "`nestbox extensions remove` removes it again"},
		decl.ChangeKind{Name: extform.KindUpdate, Content: extform.UpdateContent{}, Session: true,
			Doc:       "Updates an extension to its latest version, or takes it back to the version before.",
			Confirmed: "always; at a terminal the command itself is the yes where nothing new is asked, and after a switch of versions that was asked for, that was", Undone: "the version before with its data as it was, while it is kept"})
	d.Op(decl.Op{Name: extform.OpLook, Kind: decl.Action, Args: extform.LookArgs{}, Reply: extform.LookReply{},
		Doc: "Give the command that changes an extension what its menu shows: what is chosen now, and for an add or an update the version fetched and checked; nothing of it is run."},
		decl.Op{Name: extform.OpLookEnd, Kind: decl.Action, Args: extform.LookEndArgs{}, Reply: struct{}{},
			Doc: "Delete what was fetched for a menu that was left."})
	d.Op(decl.Op{Name: extform.OpAfterSwitch, Kind: decl.Query, Reply: extform.AfterSwitch{},
		Doc: "Say what became of the extensions that the version in use did not run after the last switch that was asked for, and which are being changed now."})
	d.Op(decl.Op{Name: extform.OpSecrets, Kind: decl.Action, Args: extform.SecretsArgs{}, Reply: struct{}{},
		Doc: "Give a change of an extension that waits for its yes the secret settings typed for it; they are kept apart from the change."})
}

// Start registers the kinds, and gives what tells how the extensions stand after a switch.
func Start(c core.Core, b Book) func() extform.AfterSwitch {
	m := &Module{c: c, book: b, ends: map[string]func(why string){}, looks: map[string]*looked{}, busy: map[string]bool{}, stops: map[string]func(){}, settling: map[string][]func(error){}}
	c.Changes().Register(change.Kind{Name: extform.KindSet, Plan: m.planSet, Apply: m.applySet, Revert: m.revertSet, Ended: m.ended, Outcome: m.setOutcome})
	c.Changes().Register(change.Kind{Name: extform.KindRemove, Plan: m.planRemove, Apply: m.applyRemove, Instead: m.addAgain, Ended: m.removalEnded,
		Outcome: m.removed, Waiting: m.removing})
	c.Changes().Register(change.Kind{Name: extform.KindAdd, Prepare: m.lookAdd, Plan: m.planAdd, Apply: m.applyAdd, Ended: m.addEnded, Stop: m.stop, Output: m.output,
		Instead: func(r confirm.Record) string {
			return fmt.Sprintf("Run 'nestbox extensions remove %s' to remove it.", nameIn(r))
		}, Outcome: m.added, Waiting: m.preparing})
	c.Changes().Register(change.Kind{Name: extform.KindUpdate, Prepare: m.lookUpdate, Plan: m.planUpdate, Apply: m.applyUpdate, Revert: m.revertUpdate, Ended: m.updateEnded,
		Stop: m.stop, Output: m.output, Outcome: m.updated, Waiting: m.preparing})
	c.Handle(extform.OpSecrets, m.secretsOp)
	c.Handle(extform.OpLook, m.lookOp)
	c.Handle(extform.OpLookEnd, m.lookEndOp)
	m.sweep()
	m.followSwitches()
	return m.afterSwitch
}

// details are what nestbox keeps beside what was asked for.
type details struct {
	// From is the revision of the row that the change was stated from, Manifest the
	// digest of the manifest it was stated by: where either is another by the time it
	// is applied, it is another extension than the one the yes was for.
	From     int64  `json:"from"`
	Manifest string `json:"manifest,omitempty"`
	// Before and After are what was chosen then and what is to be, in the form in which
	// it is kept.
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
	Rows   []row           `json:"rows,omitempty"`
	// Secrets are the secret settings that get another value, by their keys.
	Secrets []string `json:"secrets,omitempty"`
	// Edited says that the manifest is another than the one last agreed to.
	Edited bool `json:"edited,omitempty"`
	// Alone says that it is, or may be, and that nobody was shown that: it is not agreed to.
	Alone bool `json:"alone,omitempty"`
	// Data is where the data of a removed extension is kept, "" without any, and Source
	// what adds it again.
	Data   string `json:"data,omitempty"`
	Source string `json:"source,omitempty"`

	// Of an add and an update: Look is the token of what was looked at, Copy the folder
	// that holds what was fetched, "" for one that runs in place.
	Look string `json:"look,omitempty"`
	Copy string `json:"copy,omitempty"`
	// Version is the one that is to run, Was the one that ran, Older the one that is
	// kept no longer.
	Version string `json:"version,omitempty"`
	Was     string `json:"was,omitempty"`
	Older   string `json:"older,omitempty"`
	// At is where the extension comes from. Environment is the entry of its environment
	// that was prepared.
	At          *extform.Source `json:"at,omitempty"`
	Environment string          `json:"environment,omitempty"`
	// Off is what does not work without the background service that was refused.
	Off string `json:"off,omitempty"`
	// Setup says that it is prepared, and What of an update which one it is.
	Setup bool   `json:"setup,omitempty"`
	What  string `json:"what,omitempty"`
	// NoBack is the interface of Was, where that is served no more: there is no way back then.
	NoBack int `json:"no_back,omitempty"`
	// Why is why the version in use stays, once that is so.
	Why string `json:"why,omitempty"`
}

// row is one choice that changes, as its menu names it.
type row struct {
	Label string `json:"label"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

func (r row) text() string { return fmt.Sprintf("%s: from %s to %s", r.Label, r.Old, r.New) }

func detailsOf(r confirm.Record) (d details) {
	_ = json.Unmarshal([]byte(r.Details), &d)
	return d
}

const codeRefused = "extension_refused"

func refuse(format string, a ...any) error {
	return change.Refuse(codeRefused, confirm.Capital(strings.TrimSuffix(fmt.Sprintf(format, a...), "."))+".")
}

// target is what a change of the extension name writes: a newer one takes the place of
// one that waits, and they are applied one after the other.
func target(name string) []confirm.Target {
	return []confirm.Target{{File: "the extension " + name, Key: "extensions." + name}}
}

// digest is what a manifest is known again by: by what it says, not by the ends of its lines
// or the order of its fields.
func digest(text string) string {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var says any
	if d.Decode(&says) == nil && d.Decode(new(any)) == io.EOF {
		if b, err := json.Marshal(says); err == nil {
			text = string(b)
		}
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// manifestOf reads the manifest that the extension runs by now.
func manifestOf(x *extform.Installed) string {
	b, _ := os.ReadFile(filepath.Join(x.Dir, manifest.File))
	return string(b)
}

// prepares refuses a change of the extension name while another one prepares it.
func (m *Module) prepares(name string) error {
	if m.busy[name] {
		return refuse("%s is being prepared; try again when it is done", name)
	}
	return nil
}

// installed is the extension name for a change that is asked for: one that is there and
// that no other change prepares. from is the revision that the menu was made from, 0
// without one.
func (m *Module) installed(name string, from int64) (*extform.Installed, extform.Row, error) {
	x, r, ok := m.book.Now(name)
	if !ok {
		return nil, r, change.Refuse(api.CodeNotFound, fmt.Sprintf("No extension named %q is installed.", name))
	}
	if from != 0 && from != r.Revision {
		return nil, r, refuse("%v", meanwhile(name))
	}
	if why := m.prepares(name); why != nil {
		return nil, r, why
	}
	return x, r, nil
}

func meanwhile(name string) error {
	return fmt.Errorf("%s was changed meanwhile, so nothing was changed; ask for the change again", name)
}

// folders are the listed ones, the entry among them.
func (m *Module) folders() []string {
	out := m.c.Facts().Folders()
	if !slices.Contains(out, core.EntryFolder) {
		out = append([]string{core.EntryFolder}, out...)
	}
	return out
}

func (m *Module) home(path string) string { return textfmt.HomePath(path, m.c.Layout().Home) }

// recordOf is a recorded change.
func (m *Module) recordOf(id string) (confirm.Record, bool) {
	all, _ := m.c.Changes().Records()
	i := slices.IndexFunc(all, func(r confirm.Record) bool { return r.ID == id })
	if i < 0 {
		return confirm.Record{}, false
	}
	return all[i], true
}

// free calls then unless a switch of versions may put back what is stored: then the
// change fails for now, and is tried again.
func (m *Module) free(a *change.Applying, then func()) {
	m.files(func() error { return nil }, func(err error) {
		if err != nil {
			a.Fail(err)
			return
		}
		then()
	})
}

// files does fn, which works on the files of extensions, in a worker, and calls then
// with what came of it.
func (m *Module) files(fn func() error, then func(error)) {
	core.Go(m.c, "change_files", 0, m.c.Layout(), func(_ context.Context, lay layout.Layout) (struct{}, error) {
		if err := disk.Unswitched(lay); err != nil {
			return struct{}{}, logx.Code(err, "updating")
		}
		if err := fn(); err != nil {
			return struct{}{}, logx.Code(err, "file_write")
		}
		return struct{}{}, nil
	}, func(_ struct{}, err error) { then(err) })
}

func (m *Module) refuse(a *change.Applying, name string, why error) {
	m.drop(name, a.Change.ID)
	a.Refuse(why)
}

// Applying says whether one of the records is an add or an update of the extension name
// that is confirmed and not through.
func Applying(all []confirm.Record, name string) bool {
	return slices.ContainsFunc(all, func(r confirm.Record) bool {
		return r.State == confirm.Applying && (r.Kind == extform.KindUpdate || r.Kind == extform.KindAdd) && nameIn(r) == name
	})
}

// nameIn is the extension that a change is of.
func nameIn(r confirm.Record) string {
	var c struct{ Extension, Name string }
	_ = json.Unmarshal([]byte(r.Content), &c)
	return cmp.Or(c.Extension, c.Name)
}

// ended lets go of what waited for a change that is not made.
func (m *Module) ended(r confirm.Record) {
	d := detailsOf(r)
	if len(d.Secrets) > 0 {
		m.drop(nameIn(r), r.ID)
	}
	m.letGo(d)
}

// letGo deletes what was fetched for a change.
func (m *Module) letGo(d details) {
	delete(m.looks, d.Look)
	if d.Copy != "" {
		m.files(func() error { disk.DropCopy(d.Copy); return nil }, func(error) {})
	}
}

func (m *Module) drop(name, id string) {
	if err := disk.DropWaiting(m.c.Layout(), name, id); err != nil {
		m.c.Log().WarnErr("extensions.secrets", logx.Code(err, "file_write"), "the secret settings of a change that was not made could not be deleted", "extension", name)
	}
}

// sweep deletes what waited for changes that have ended or were never made, when the
// warden before was stopped: secrets, and what was fetched. A move of data that no
// change goes on with is settled.
func (m *Module) sweep() {
	all, err := m.c.Changes().Records()
	if err != nil {
		return
	}
	waits, moves := map[string]confirm.Record{}, map[string]bool{}
	copies := map[string]bool{}
	for _, r := range all {
		if !r.State.Ended() {
			waits[r.ID], copies[detailsOf(r).Copy] = r, true
			moves[nameIn(r)] = moves[nameIn(r)] || r.State == confirm.Applying && r.Kind == extform.KindUpdate
		}
	}
	for id, name := range disk.WaitingSecrets(m.c.Layout()) {
		if _, ok := waits[id]; !ok {
			m.drop(name, id)
		}
	}
	for _, path := range disk.Copies(m.c.Layout()) {
		if !copies[path] {
			m.files(func() error { disk.DropCopy(path); return nil }, func(error) {})
		}
	}
	for _, name := range m.book.Moving() {
		if !moves[name] {
			m.settleOpen(name)
		}
	}
}

// secretsOp takes the secret settings for a change that waits.
func (m *Module) secretsOp(call *core.Call) {
	var a extform.SecretsArgs
	if err := call.Args(&a); err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The secret settings do not read."}) // the decoder can name what was typed
		return
	}
	r, ok := m.recordOf(a.ID)
	d := detailsOf(r)
	name := nameIn(r)
	if !ok || r.State != confirm.Pending || r.Kind != extform.KindSet && r.Kind != extform.KindAdd && r.Kind != extform.KindUpdate {
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "No change of an extension waits with that id."})
		return
	}
	for key := range a.Values {
		if !slices.Contains(d.Secrets, key) {
			call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: a.ID + " waits for no secret setting of that name."})
			return
		}
	}
	if x, _, ok := m.book.Now(name); ok && x.Manifest != nil {
		for key, v := range a.Values {
			if s, _ := x.Manifest.Setting(key); v == "" || s.Check(v) != nil {
				call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf("The setting %q does not take the value given.", key)})
				return
			}
		}
	}
	call.Later()
	core.Go(m.c, "change_secrets", 0, a, func(_ context.Context, a extform.SecretsArgs) (struct{}, error) {
		return struct{}{}, disk.KeepWaiting(m.c.Layout(), name, a.ID, a.Values)
	}, func(_ struct{}, err error) {
		if r, ok := m.recordOf(a.ID); !ok || r.State != confirm.Pending { // rejected or expired as they were written
			m.drop(name, a.ID)
		}
		if err != nil {
			call.FailErr(logx.Code(errors.New("the secret settings could not be written"), "file_write"))
			return
		}
		call.Reply(struct{}{})
	})
}

func kept(r extform.Record) json.RawMessage { return tables.Choices(r) }

// chosen is a record with what was chosen by text alone.
func chosen(text json.RawMessage) (r extform.Record) {
	_ = tables.FromChoices(text, &r)
	return r
}
