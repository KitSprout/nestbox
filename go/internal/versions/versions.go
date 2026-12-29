// Package versions is the warden's module for whatever has versions on the host:
// Claude Code and nestbox itself. Each has a part of its own that checks, fetches,
// tries and repairs, in the sub-packages claude and nestbox; the rows of both are
// kept in one form (items). The parts do not know each other: what an update of
// nestbox needs of Claude Code it is given here.
package versions

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/items"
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
	d.Converter(convertRows)
	m.claude.Declare(d)
	m.nestbox.Declare(d)
}

// Start starts Claude Code's part and then nestbox's.
func (m *Module) Start(c core.Core) error {
	if err := m.claude.Start(c, items.Of(items.Claude, c.Log())); err != nil {
		return err
	}
	return m.nestbox.Start(c, items.Of(items.Nestbox, c.Log()), m.claude)
}
