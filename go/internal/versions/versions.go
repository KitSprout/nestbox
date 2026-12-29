// Package versions is the warden's module for whatever has versions on the host:
// Claude Code and nestbox itself. Each has a part of its own that checks, fetches,
// tries and repairs, in the sub-packages claude and nestbox; the rows of both are
// kept in one form (items). The parts do not know each other: what an update of
// nestbox needs of Claude Code it is given here.
package versions

import (
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
	"nestbox/internal/versions/nestbox"
)

// Name is the module's name.
const Name = items.Module

// Module is the versions of Claude Code and of nestbox.
type Module struct {
	claude  *claude.Part
	nestbox *nestbox.Part
}

// Options are those of the parts.
type Options struct {
	Claude  []claude.Option
	Nestbox []nestbox.Option
}

// New returns the module.
func New(o Options) *Module {
	return &Module{claude: claude.New(o.Claude...), nestbox: nestbox.New(o.Nestbox...)}
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Declare lists the declarations of both parts, and the tables of the rows.
func (m *Module) Declare(d *decl.Decl) {
	items.Declare(d)
	declareVersion(d)
	d.Converter(convertRows)
	m.claude.Declare(d)
	m.nestbox.Declare(d)
}

// Start starts Claude Code's part and then nestbox's.
func (m *Module) Start(c core.Core) error {
	if err := m.claude.Start(c, items.Of(items.Claude, c.Log())); err != nil {
		return err
	}
	if err := m.nestbox.Start(c, items.Of(items.Nestbox, c.Log()), m.claude); err != nil {
		return err
	}
	c.Handle(OpVersion, func(call *core.Call) { m.version(c, call) })
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) { m.sweep(c) }))
	return nil
}

// sweep deletes, of every kind, the versions that nothing needs.
func (m *Module) sweep(c core.Core) {
	for _, shelf := range []func() (kept.Shelf, bool){m.claude.Shelf, m.nestbox.Shelf} {
		if s, now := shelf(); now {
			kept.Sweep(c, s)
		}
	}
	for _, x := range core.Extensions(c).Versions() {
		kept.Sweep(c, extensionShelf(c, x))
	}
}

// extensionShelf is where the versions of the installed extension of stand. The lock is
// the extension's own, which a command holds from placing a version until its row names
// it. A folder that a step set aside begins with a dot; the next step settles it.
func extensionShelf(c core.Core, of installed.Versions) kept.Shelf {
	return kept.Shelf{Kind: items.OfExtension, Name: of.Name, Folder: of.Folder,
		IsVersion: func(v string) bool { return !strings.HasPrefix(v, ".") },
		Lock: func() (func(), error) {
			release, busy, err := of.Lock()
			if busy {
				err = kept.ErrBusy
			}
			return release, err
		},
		Grounds: func() (kept.Grounds, error) {
			for _, x := range core.Extensions(c).Versions() { // as they are now that the lock is held
				if x.Name == of.Name && !x.Unread {
					return kept.Grounds{InUse: x.InUse, Previous: x.Previous}, nil
				}
			}
			return kept.Grounds{Unknown: "the extension"}, nil
		}}
}
