package extensions

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// Write writes the row of the extension name with the record r, nil to take it away;
// text is the manifest that it takes up, "" where the one before counts.
func (b *book) Write(name string, r *extform.Record, text string) error {
	before, _ := b.row(name)
	return b.write(name, r, text, before.Moving)
}

// Switch is Write with the note of a move.
func (b *book) Switch(name string, r *extform.Record, text, moving string) error {
	return b.write(name, r, text, moving)
}

// Note notes a move of the extension's data, "" for none any more.
func (b *book) Note(name, moving string) error {
	return b.keep(name, func(r *extform.Row) { r.Moving = moving })
}

// Moving are the extensions with such a note, by their names.
func (b *book) Moving() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(*b.rows.Load())), func(name string) bool { r, _ := b.row(name); return r.Moving == "" })
}

// Environ is what the services inherit; false while it is not read.
func (b *book) Environ() ([]string, bool) { return b.c.Facts().Environ() }

// ReportReason is why the last report of the host was not taken; "" when it was.
func (b *book) ReportReason(name string) string {
	if b.report == nil {
		return ""
	}
	return b.report(name).Reason
}

// MaxBodyKB is the largest message that this host takes, by the setting of the module
// that has the messages.
func (b *book) MaxBodyKB() int {
	for _, d := range b.c.Declarations() {
		for _, k := range d.Keys() {
			if limit, ok := k.(*settings.Key[settings.Cap[int]]); ok && k.Name() == "messaging.max_body_kb" {
				if v := limit.Get(b.c.Settings()); !v.Off {
					return v.V
				}
				return 0
			}
		}
	}
	return manifest.DefaultMaxBodyKB
}

func (b *book) write(name string, r *extform.Record, text, moving string) error {
	before, there := b.row(name)
	var next *extform.Row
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
		next = &extform.Row{Record: rec, Revision: before.Revision + 1, BuiltFrom: before.BuiltFrom, Failure: before.Failure,
			Unsettled: before.Unsettled, Moving: moving, Says: before.Says, Fetched: before.Fetched, Manifest: before.Manifest, Credential: before.Credential}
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
		if next.Messages != nil { // the one it has counts for them too
			m := *next.Messages
			m.Credential, next.Messages = next.Credential, &m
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

// Now is the extension name as it is kept and as its files are, read in the loop.
func (b *book) Now(name string) (*extform.Installed, extform.Row, bool) {
	r, ok := b.row(name)
	if !ok {
		return nil, r, false
	}
	return disk.Look(b.lay, b.host(nil), name, r), r, true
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
		done, err := disk.SettleData(b.lay, name, r.Unsettled)
		if err != nil {
			b.c.Log().WarnErr("extensions.settle", logx.Code(err, "file_write"), "the data folders of an extension could not be put in order", "extension", name)
		}
		if !done {
			continue // its state says so
		}
		if err := b.keep(name, func(r *extform.Row) { r.Unsettled = "" }); err != nil {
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
