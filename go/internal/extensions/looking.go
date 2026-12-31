package extensions

import (
	"context"
	"maps"
	"slices"
	"time"

	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/fetching"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// looking is what the runs that look for messages ask of the module.
type looking struct{ *book }

func (l looking) Names() []string { return slices.Sorted(maps.Keys(*l.rows.Load())) }

func (l looking) Of(name string) *extform.Installed { return l.of(name) }

func (l looking) Row(name string) (extform.Row, bool) { return l.row(name) }

func (l looking) Keep(name string, change func(*extform.Row)) error { return l.keep(name, change) }

func (l looking) Runnable(name string) bool { return !l.use.isClosed(name) }

func (l looking) Looker() fetching.Looker { return l.files.look }

// look runs the program of the extension name that looks for messages, as its files are now.
func (f files) look(ctx context.Context, name string, env []string, since time.Time, log *logx.Logger) programs.Looked {
	row, there := f.row(name)
	mine := &run{what: "its look for messages"}
	if !there || !f.use.begin(name, mine) {
		return programs.Looked{Unready: true}
	}
	defer f.use.end(name, func(r *run) bool { return r == mine })
	h := f.host(env)
	return programs.Look(ctx, f.lay, disk.Look(f.lay, h, name, row), h, f.clk, env, since, log)
}

func (l looking) Written(name, id string) (is bool, err error) {
	err = l.c.Tx(func(tx *store.Tx) (err error) { is, err = tables.Found(tx, name, id); return })
	return is, logged(err, "db_read")
}

func (l looking) NoteWritten(name string, ids []string) error {
	return logged(l.c.Tx(func(tx *store.Tx) error { return tables.NoteFound(tx, name, ids) }), "db_write")
}

func (l looking) ForgetWritten(name string) error {
	return logged(l.c.Tx(func(tx *store.Tx) error { return tables.ForgetFound(tx, name) }), "db_write")
}

// logged is err with a code for the log; nil stays nil.
func logged(err error, code string) error {
	if err == nil {
		return nil
	}
	return logx.Code(err, code)
}
