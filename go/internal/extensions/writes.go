package extensions

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// writes gives the command line what is kept of an extension and writes what it made of
// it. It prepares the change itself; here is only seen that nothing came between.
type writes struct {
	c    core.Core
	book *book
	told func() // the sessions' lists of tools are looked at again
}

func newWrites(c core.Core, b *book, told func()) {
	w := &writes{c, b, told}
	c.Handle(extension.OpRow, w.rowOp)
	c.Handle(extension.OpWrite, w.writeOp)
}

func (w *writes) rowOp(call *core.Call) {
	var a extension.RowArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	r, ok := w.book.row(a.Extension)
	if !ok {
		call.Fail(notInstalled(a.Extension))
		return
	}
	reply := extension.RowReply{Row: r}
	if w.book.report != nil && r.Report != nil && r.Report.On {
		reply.ReportReason = w.book.report(a.Extension).Reason
	}
	call.Reply(reply)
}

func notInstalled(name string) *api.Error {
	return &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: fmt.Sprintf("no extension named %q", name)}
}

func (w *writes) writeOp(call *core.Call) {
	var a extension.WriteArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if err := manifest.CheckName(a.Extension); err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: err.Error()})
		return
	}
	call.Later()
	core.Go(w.c, "extensions.manifest", 0, manifestAt(w.c.Layout(), a), func(_ context.Context, file string) (string, error) {
		if file == "" {
			return "", nil
		}
		b, err := os.ReadFile(file)
		return string(b), err
	}, func(text string, err error) { w.write(call, a, text, err == nil) })
}

// manifestAt is the file of the manifest that a write takes up.
func manifestAt(lay layout.Layout, a extension.WriteArgs) string {
	switch {
	case a.Record == nil:
		return ""
	case a.Record.Source.Kind == extension.FromFolder:
		return filepath.Join(a.Record.Source.Address, manifest.File)
	}
	return filepath.Join(lay.ExtensionVersion(a.Extension, a.Record.Version), manifest.File)
}

// write writes the row, text being the manifest it takes up; read is false for one that
// could not be read, and then the one before counts.
func (w *writes) write(call *core.Call, a extension.WriteArgs, text string, read bool) {
	before, there := w.book.row(a.Extension)
	switch {
	case !there && a.From != 0 && a.Record == nil,
		there && a.Record != nil && (a.From == 0 || before.Revision == a.From+1) && tables.Same(before.Record, *a.Record):
		// The answer to it did not arrive, and it is asked again.
		call.Reply(struct{}{})
		return
	case !there && a.From != 0:
		call.Fail(notInstalled(a.Extension))
		return
	case before.Revision != a.From:
		call.Fail(&api.Error{Code: extension.CodeChanged, Exit: api.ExitError, Message: extension.ErrChanged.Error()})
		return
	}
	if !read {
		text = ""
	}
	if err := w.book.Write(a.Extension, a.Record, text); err != nil {
		call.FailErr(err)
		return
	}
	w.told()
	call.Reply(struct{}{})
}

// Write writes the row of the extension name with the record r, nil to take it away;
// text is the manifest that it takes up, "" where the one before counts.
func (b *book) Write(name string, r *extension.Record, text string) error {
	before, there := b.row(name)
	var next *extension.Row
	if r != nil {
		rec := *r
		rec.Settings = maps.Clone(r.Settings)
		if m, err := manifest.Parse([]byte(text), b.c.Version()); err == nil {
			// One that became a secret is given anew, into a file of its own.
			for _, s := range m.Settings {
				if s.Secret {
					delete(rec.Settings, s.Key)
				}
			}
		}
		next = &extension.Row{Record: rec, Revision: before.Revision + 1, BuiltFrom: before.BuiltFrom, Failure: before.Failure,
			Unsettled: before.Unsettled, Manifest: before.Manifest, Credential: before.Credential}
		if m := rec.Messages; m != nil && m.Credential != "" {
			next.Credential = m.Credential // made with what was chosen for them
		}
		if !there { // it begins above every one that the name had before
			next.Revision = max(next.Revision, b.c.Now().UnixMilli())
		}
		if text != "" {
			next.Manifest = text
		}
		if err := prove(b.lay, name, next); err != nil {
			b.c.Log().WarnErr("extensions.credential", logx.Code(err, "file_write"), "an extension could not be given a credential", "extension", name)
		}
	}
	err := b.c.Tx(func(tx *store.Tx) error {
		if next == nil {
			return tables.Remove(tx, name)
		}
		return tables.Save(tx, name, *next)
	})
	if err != nil {
		return logx.Code(err, "db_write")
	}
	b.readNow()
	b.c.Log().Info("extensions.write", "what is kept of an extension was changed", "extension", name, "removed", r == nil)
	return nil
}

// Installed says whether the extension name is, also in a worker.
func (b *book) Installed(name string) bool {
	_, ok := b.row(name)
	return ok
}

// Now is the extension name as it is kept and as its files are, read in the loop.
func (b *book) Now(name string) (*extension.Installed, extension.Row, bool) {
	r, ok := b.row(name)
	if !ok {
		return nil, r, false
	}
	return extension.Look(b.lay, b.host(nil), name, r), r, true
}

// declareWrites declares the two operations of the command line.
func declareWrites(d *decl.Decl) {
	d.Op(decl.Op{Name: extension.OpRow, Kind: decl.Action, Args: extension.RowArgs{}, Reply: extension.RowReply{},
		Doc: "Give the command that changes an extension what is kept of it: where it is from, its versions and what was chosen."},
		decl.Op{Name: extension.OpWrite, Kind: decl.Action, Args: extension.WriteArgs{}, Reply: struct{}{},
			Doc: "Write what the command that adds, sets, updates or removes an extension made of that, unless something else changed it meanwhile."})
}

// unsettled are the extensions whose data folders were left by a change that was cut
// off under an earlier version.
func (b *book) unsettled() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(*b.rows.Load())), func(name string) bool { r, _ := b.row(name); return r.Unsettled == "" })
}

// settleAgain is how long after the start of a warden it is looked whether the switch of
// versions that started it is through.
const settleAgain = 5 * time.Second

// settleOpen is how often it is looked again at folders that could not be put in order:
// somebody may have done it.
const settleOpen = time.Minute

// settle puts the data folders in order that a command of an earlier version left when
// it was cut off, before anything of the extension runs. As long as the switch of
// versions can go back they stay as that version left them, and the extension rests.
func (b *book) settle() {
	names := b.unsettled()
	if len(names) == 0 {
		return
	}
	if j, err := switchlog.Risk(b.lay.SwitchJournal()); j != nil || err != nil {
		b.c.At(b.c.Now().Add(settleAgain), core.Act, "extensions.settle", b.settle)
		return
	}
	for _, name := range names {
		r, _ := b.row(name)
		release, err := extension.TryLockExtension(b.lay, name)
		if err != nil {
			continue // a command is at work on it
		}
		done, err := extension.SettleData(b.lay, name, r.Unsettled)
		release()
		if err != nil {
			b.c.Log().WarnErr("extensions.settle", logx.Code(err, "file_write"), "the data folders of an extension could not be put in order", "extension", name)
		}
		if !done {
			continue // its state says so
		}
		if err := b.keep(name, func(r *extension.Row) { r.Unsettled = "" }); err != nil {
			b.c.Log().WarnErr("extensions.settle", err, "that the data folders of an extension are in order could not be recorded", "extension", name)
			continue
		}
		b.c.Log().Info("extensions.settle", "the data folders of an extension that a cut-off change had left were put in order", "extension", name)
		b.Changed(name)
	}
	if len(b.unsettled()) > 0 {
		b.c.At(b.c.Now().Add(settleOpen), core.Act, "extensions.settle", b.settle)
	}
}
