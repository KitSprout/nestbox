package core_test

import (
	"encoding/json"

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

// The action that a program may ask for too, and its tool.
const (
	opAct   = "act_run"
	toolAct = "act_run"
)

// actModule is a module with that action and nothing else.
func actModule() *testModule {
	m := &testModule{name: "act", declare: declareAct}
	m.start = func(c core.Core) error {
		c.Handle(opAct, func(call *core.Call) { call.Reply(struct{}{}) })
		return nil
	}
	return m
}

func declareAct(d *decl.Decl) {
	d.Op(decl.Op{Name: opAct, Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: struct{}{}, Doc: "Act."})
	d.Tool(decl.Tool{Name: toolAct, Op: opAct, Alone: "a test acts by it", Confirm: decl.NoConfirm, Group: "act", Description: "Act.", Schema: json.RawMessage(`{"type":"object","properties":{}}`)})
	d.Noun("act", "Acting.")
}
