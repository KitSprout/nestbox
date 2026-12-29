package extensions

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// proveAgain is how long after a try to give every extension its credential the next one
// follows, where one was left out: a command was at work on it, or its file could not be
// written.
const proveAgain = time.Minute

// prove gives the extension name of the row r a credential of its own where it has none:
// none was made yet, or its file does not hold the one that the row knows.
func prove(lay layout.Layout, name string, r *extension.Row) error {
	if r.Unread != "" || r.Known(extension.Credential(lay, name)) {
		return nil
	}
	hash, err := extension.IssueCredential(lay, name)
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
		if r.Unread != "" || r.Known(extension.Credential(b.lay, name)) {
			continue
		}
		release, err := extension.TryLockExtension(b.lay, name)
		if err != nil { // a command that is at work on it may be writing one
			left = true
			continue
		}
		if err = prove(b.lay, name, &r); err != nil {
			err = logx.Code(err, "file_write")
		} else {
			err = b.keep(name, func(row *extension.Row) { row.Credential, row.Messages = r.Credential, r.Messages })
		}
		release()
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

func (a asking) One(name string, then func(x *extension.Installed)) {
	a.Fresh(name, func() { then(a.of(name)) })
}
