package extensions

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// proveAgain is how long after a try to give every extension its credential the next one
// follows, where one was left out: a command was at work on it, or its file could not be
// written.
const proveAgain = time.Minute

// prove gives the extension name of the row r a credential of its own where it has none:
// none was made yet, or its file does not hold the one that the row knows.
func prove(lay layout.Layout, name string, r *extform.Row) error {
	if r.Unread != "" || r.Known(extform.Credential(lay, name)) {
		return nil
	}
	hash, err := disk.IssueCredential(lay, name)
	if err != nil {
		return err
	}
	if r.Credential = hash; r.Messages != nil {
		m := *r.Messages
		m.Credential = hash
		r.Messages = &m
	}
	return nil
}

// proveAll does so for every extension, before anything of it is run: those that an
// earlier version installed have one only where they have messages.
func (b *book) proveAll() {
	left, given := false, false
	for _, name := range slices.Sorted(maps.Keys(*b.rows.Load())) {
		r, _ := b.row(name)
		if r.Unread != "" || r.Known(extform.Credential(b.lay, name)) {
			continue
		}
		err := prove(b.lay, name, &r)
		if err != nil {
			err = logx.Code(err, "file_write")
		} else {
			err = b.keep(name, func(row *extform.Row) { row.Credential, row.Messages = r.Credential, r.Messages })
		}
		if err != nil {
			left = true
			b.c.Log().WarnErr("extensions.credential", err, "an extension could not be given a credential", "extension", name)
			continue
		}
		given = true
		b.c.Log().Info("extensions.credential", "an extension was given a credential", "extension", name)
	}
	if given {
		b.readNow()
	}
	if left {
		b.c.At(b.c.Now().Add(proveAgain), core.Act, "extensions.credential", b.proveAll)
	}
}

// asking is what the requests of the extensions' programs ask of the book.
type asking struct{ *book }

func (a asking) Known(name, credential string) bool {
	r, ok := a.row(name)
	return ok && r.Known(credential)
}

// SetTargets tells the extension's program too, whose configuration they are a part of.
func (a asking) SetTargets(tx *store.Tx, name, scheme string, targets []extform.Target) error {
	a.c.At(a.c.Now(), core.Act, "extensions.targets", func() { a.channels.Changed(name) })
	return a.book.SetTargets(tx, name, scheme, targets)
}

func (a asking) Delivers(x *extform.Installed) *extform.Choices {
	return a.delivers(x.Name, x.Manifest, listing.ChoicesOf(x))
}

func (a asking) One(name string, then func(x *extform.Installed)) {
	a.Fresh(name, func() { then(a.of(name)) })
}
