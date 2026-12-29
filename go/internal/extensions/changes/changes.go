// Package changes is how an installed extension is changed: as a change of nestbox like
// any other, stated, confirmed, recorded and, where the state before can be put back,
// undone. What is kept of the extensions the module extensions gives it, and writes.
package changes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Book is what the module extensions keeps. It is asked in the loop.
type Book interface {
	// Now is the extension name as it is kept and as its files are; false when none is
	// installed.
	Now(name string) (*extension.Installed, extension.Row, bool)
	// Installed says whether the extension is, also in a worker.
	Installed(name string) bool
	// Write writes what is chosen for the extension, nil to take it away; text is the
	// manifest that it takes up, "" to keep the one before.
	Write(name string, r *extension.Record, text string) error
	// Changed tells the other modules that the extension is another now.
	Changed(name string)
	// ServiceRuns says whether the background service of the extension runs.
	ServiceRuns(name string) bool
	// StopService has nothing of the extension run from now on until it is Changed,
	// stops its background service and calls done once that has ended.
	StopService(name string, done func(error))
}

// Module carries out the changes of extensions.
type Module struct {
	c    core.Core
	book Book
}

// Declare declares the kinds of change and what goes with them.
func Declare(d *decl.Decl) {
	d.ChangeKind(
		decl.ChangeKind{Name: extension.KindSet, Content: extension.SetContent{}, Session: true,
			Doc:    "Changes the settings of an extension and what Claude may run of it.",
			Undone: "the choices before; of a secret setting nestbox keeps no former value"},
		decl.ChangeKind{Name: extension.KindRemove, Content: extension.RemoveContent{}, Session: true,
			Doc:     "Removes an extension and keeps its data.",
			Instead: "`nestbox extensions add` adds it again, and it takes up its data"})
	d.Op(decl.Op{Name: extension.OpSecrets, Kind: decl.Action, Args: extension.SecretsArgs{}, Reply: struct{}{},
		Doc: "Give a change of an extension that waits for its yes the secret settings typed for it; they are kept apart from the change."})
}

// Start registers the kinds.
func Start(c core.Core, b Book) {
	m := &Module{c, b}
	c.Changes().Register(change.Kind{Name: extension.KindSet, Plan: m.planSet, Apply: m.applySet, Revert: m.revertSet, Ended: m.ended, Outcome: m.setOutcome})
	c.Changes().Register(change.Kind{Name: extension.KindRemove, Plan: m.planRemove, Apply: m.applyRemove, Instead: m.addAgain, Ended: m.removalEnded,
		Outcome: m.removed, Waiting: m.removing})
	c.Handle(extension.OpSecrets, m.secretsOp)
	m.sweep()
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
	// Data is where the data of a removed extension is kept, "" without any, and Source
	// what adds it again.
	Data   string `json:"data,omitempty"`
	Source string `json:"source,omitempty"`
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

// digest is what a manifest is known again by.
func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// manifestOf reads the manifest that the extension runs by now.
func manifestOf(x *extension.Installed) string {
	b, _ := os.ReadFile(filepath.Join(x.Dir, manifest.File))
	return string(b)
}

// installed is the extension name for a change that is asked for: one that is there and
// that no other command changes. from is the revision that the menu was made from, 0
// without one.
func (m *Module) installed(name string, from int64) (*extension.Installed, extension.Row, error) {
	x, r, ok := m.book.Now(name)
	if !ok {
		return nil, r, change.Refuse(api.CodeNotFound, fmt.Sprintf("No extension named %q is installed.", name))
	}
	if from != 0 && from != r.Revision {
		return nil, r, refuse("%v", meanwhile(name))
	}
	release, err := extension.TryLockExtension(m.c.Layout(), name)
	if err != nil {
		return nil, r, refuse("%v", err)
	}
	release()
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

// free calls then once no command is at work on the extension and no switch of versions
// may put back what is stored. Else the change fails for now, and is tried again.
func (m *Module) free(a *change.Applying, name string, then func()) {
	m.files(name, func() error { return nil }, func(err error) {
		if err != nil {
			a.Fail(err)
			return
		}
		then()
	})
}

// files does fn, which works on the files of the extension name, in a worker while no
// command does, and calls then with what came of it.
func (m *Module) files(name string, fn func() error, then func(error)) {
	core.Go(m.c, "change_files", 0, name, func(_ context.Context, name string) (struct{}, error) {
		own, err := extension.TryLockExtension(m.c.Layout(), name)
		if err != nil {
			return struct{}{}, logx.Code(err, "extension_busy")
		}
		defer own()
		all, err := extension.Lock(m.c.Layout(), m.c.Clock())
		if err != nil {
			return struct{}{}, logx.Code(err, "extension_busy")
		}
		defer all()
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

// ended lets go of what waited for a change that is not made.
func (m *Module) ended(r confirm.Record) {
	if d := detailsOf(r); len(d.Secrets) > 0 {
		var c extension.SetContent
		_ = json.Unmarshal([]byte(r.Content), &c)
		m.drop(c.Extension, r.ID)
	}
}

func (m *Module) drop(name, id string) {
	if err := extension.DropWaiting(m.c.Layout(), name, id); err != nil {
		m.c.Log().WarnErr("extensions.secrets", logx.Code(err, "file_write"), "the secret settings of a change that was not made could not be deleted", "extension", name)
	}
}

// sweep deletes the secrets of changes that ended without this module: a warden that
// was stopped as it recorded the end.
func (m *Module) sweep() {
	waiting := extension.WaitingSecrets(m.c.Layout())
	if len(waiting) == 0 {
		return
	}
	for id, name := range waiting {
		if r, ok := m.recordOf(id); !ok || r.State.Ended() {
			m.drop(name, id)
		}
	}
}

// secretsOp takes the secret settings for a change that waits.
func (m *Module) secretsOp(call *core.Call) {
	var a extension.SecretsArgs
	if err := call.Args(&a); err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The secret settings do not read."}) // the decoder can name what was typed
		return
	}
	r, ok := m.recordOf(a.ID)
	d := detailsOf(r)
	var c extension.SetContent
	_ = json.Unmarshal([]byte(r.Content), &c)
	if !ok || r.State != confirm.Pending || r.Kind != extension.KindSet {
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "No change of an extension waits with that id."})
		return
	}
	for key := range a.Values {
		if !slices.Contains(d.Secrets, key) {
			call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: a.ID + " waits for no secret setting of that name."})
			return
		}
	}
	if x, _, ok := m.book.Now(c.Extension); ok && x.Manifest != nil {
		for key, v := range a.Values {
			if s, _ := x.Manifest.Setting(key); v == "" || s.Check(v) != nil {
				call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf("The setting %q does not take the value given.", key)})
				return
			}
		}
	}
	call.Later()
	core.Go(m.c, "change_secrets", 0, a, func(_ context.Context, a extension.SecretsArgs) (struct{}, error) {
		return struct{}{}, extension.KeepWaiting(m.c.Layout(), c.Extension, a.ID, a.Values)
	}, func(_ struct{}, err error) {
		if r, ok := m.recordOf(a.ID); !ok || r.State != confirm.Pending { // rejected or expired as they were written
			m.drop(c.Extension, a.ID)
		}
		if err != nil {
			call.FailErr(logx.Code(errors.New("the secret settings could not be written"), "file_write"))
			return
		}
		call.Reply(struct{}{})
	})
}

func kept(r extension.Record) json.RawMessage { return tables.Choices(r) }

// chosen is a record with what was chosen by text alone.
func chosen(text json.RawMessage) (r extension.Record) {
	_ = tables.FromChoices(text, &r)
	return r
}
