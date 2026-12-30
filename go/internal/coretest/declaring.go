package coretest

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// Declaring is a module that declares what a test needs of another one, and answers each of
// its operations with the same.
type Declaring struct {
	Module  string
	Decls   func(d *decl.Decl)
	Answers map[string]any // by operation
}

// Name is the module's name.
func (m Declaring) Name() string { return m.Module }

// Declare declares it.
func (m Declaring) Declare(d *decl.Decl) { m.Decls(d) }

// Start handles the operations.
func (m Declaring) Start(c core.Core) error {
	for op, data := range m.Answers {
		c.Handle(op, func(call *core.Call) { call.Reply(data) })
	}
	return nil
}
