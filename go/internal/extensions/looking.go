package extensions

import (
	"context"
	"maps"
	"slices"
	"time"

	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/fetching"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extform"
	"nestbox/internal/logx"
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
