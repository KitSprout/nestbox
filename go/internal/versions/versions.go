// Package versions is the warden's module for whatever has versions on the host:
// Claude Code and nestbox itself. Each has a part of its own that checks, fetches,
// tries and repairs, in the sub-packages claude and nestbox; the rows of both are
// kept in one form (items). The parts do not know each other: what an update of
// nestbox needs of Claude Code it is given here.
package versions

import (
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/releases"
	"nestbox/internal/versions/asked"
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
	// given is the last text with a result, by its request, and what notes that it was told.
	given map[string][]func()
	// brought is the switch whose extensions were told of.
	brought string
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
	declareUpdate(d)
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
	c.Handle(asked.OpUpdate, func(call *core.Call) { m.update(c, call) })
	c.Contribute(core.TextPart(func(r hooktext.Request) hooktext.Piece { return m.resultPart(c, r) }))
	c.On(core.OnNotify(core.NotifyTextArrived, core.Act, func(id any) {
		name, _ := id.(string)
		for _, told := range m.given[name] {
			told()
		}
		delete(m.given, name)
	}))
	c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) { m.sweep(c) }))
	return nil
}

// sweep deletes, of every kind, the versions that nothing needs. Those of nestbox that are
// passed over for a check are swept once it has ended.
func (m *Module) sweep(c core.Core) {
	sweepOne(c, m.claude.Shelf)
	if !sweepOne(c, m.nestbox.Shelf) {
		m.nestbox.SweepLater(func() { sweepOne(c, m.nestbox.Shelf) })
	}
	for _, x := range core.Extensions(c).Versions() {
		kept.Sweep(c, extensionShelf(c, x))
	}
}

// sweepOne sweeps a shelf, unless a version may be on its way there: that is told, and false.
func sweepOne(c core.Core, shelf func() (kept.Shelf, bool)) bool {
	s, now := shelf()
	if !now {
		c.Log().Info("versions.sweep", "a check, a repair or an update is under way; the versions are passed over", "kind", s.Kind.Name)
		return false
	}
	kept.Sweep(c, s)
	return true
}

// extensionShelf is where the versions of the installed extension of stand. A folder that a step set aside begins with a dot and is none; the next step settles it.
func extensionShelf(c core.Core, of installed.Versions) kept.Shelf {
	return kept.Shelf{Kind: items.OfExtension, Name: of.Name, Folder: of.Folder,
		IsVersion: releases.ValidVersion,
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
