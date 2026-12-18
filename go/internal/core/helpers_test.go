package core_test

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// testModule is a feature module whose parts the test fills in.
type testModule struct {
	name    string
	declare func(d *decl.Decl)
	start   func(c core.Core) error
	c       core.Core
}

func (m *testModule) Name() string { return m.name }
func (m *testModule) Declare(d *decl.Decl) {
	if m.declare != nil {
		m.declare(d)
	}
}
func (m *testModule) Start(c core.Core) error {
	m.c = c
	if m.start != nil {
		return m.start(c)
	}
	return nil
}
