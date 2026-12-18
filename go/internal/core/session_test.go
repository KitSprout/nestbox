package core_test

import (
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
)

func TestTheSessionFactIsWrittenAndForgottenByItsOneWriter(t *testing.T) {
	var c core.Core
	var changes []facts.Change
	m := &testModule{name: "sessions", start: func(cc core.Core) error {
		c = cc
		cc.On(core.OnFact(facts.FactSession, core.Observe, func(fc facts.Change) { changes = append(changes, fc) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	c.Publish(facts.SetSession("cse_1", &facts.Session{ID: "cse_1", Folder: "web", Address: "box/web/1"}))
	h.Settle()
	if v, ok := c.Facts().Session("cse_1"); !ok || v.Address != "box/web/1" {
		t.Fatalf("got %+v %v", v, ok)
	}
	c.Publish(facts.SetSession("cse_1", nil))
	h.Settle()
	if _, ok := c.Facts().Session("cse_1"); ok || len(changes) != 2 {
		t.Fatalf("not forgotten: %d changes", len(changes))
	}
}
