package core_test

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

func TestARefusedMessageIsHandedToTheModuleThatKeepsContent(t *testing.T) {
	var got core.Refused
	keeper := &testModule{name: "a", start: func(c core.Core) error {
		c.Contribute(core.KeepPart(func(r core.Refused) core.KeptRef {
			got = r
			return core.KeptRef{ID: "blk-1"}
		}))
		return nil
	}}
	writer := &testModule{name: "b"}
	coretest.New(t, coretest.Options{}, keeper, writer)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ref := writer.c.Keep(core.Refused{Kind: "message", Sender: "web/1", Target: "docs", Time: at, Reason: "scope", Content: []byte("hello")})
	if ref.ID != "blk-1" || ref.NotRecorded != "" {
		t.Fatalf("ref: %+v", ref)
	}
	if got.Sender != "web/1" || got.Target != "docs" || got.Reason != "scope" || string(got.Content) != "hello" || !got.Time.Equal(at) {
		t.Fatalf("handed over: %+v", got)
	}
}

func TestWithNoModuleKeepingContentARefusalSaysItWasNotRecorded(t *testing.T) {
	m := &testModule{name: "a"}
	coretest.New(t, coretest.Options{}, m)
	ref := m.c.Keep(core.Refused{Kind: "message", Reason: "size", Content: []byte("x")})
	if ref.ID != "" || ref.NotRecorded != core.NotRecordedNoKeeper {
		t.Fatalf("ref: %+v", ref)
	}
}

func TestOnlyTheFirstModuleKeepsContent(t *testing.T) {
	a := &testModule{name: "a", start: func(c core.Core) error {
		c.Contribute(core.KeepPart(func(core.Refused) core.KeptRef { return core.KeptRef{ID: "first"} }))
		return nil
	}}
	b := &testModule{name: "b", start: func(c core.Core) error {
		c.Contribute(core.KeepPart(func(core.Refused) core.KeptRef { return core.KeptRef{ID: "second"} }))
		return nil
	}}
	coretest.New(t, coretest.Options{}, a, b)
	if ref := b.c.Keep(core.Refused{}); ref.ID != "first" {
		t.Fatalf("ref: %+v", ref)
	}
}

func TestALimitOfRunningAsRootIsListedOnlyWhileRunningAsRoot(t *testing.T) {
	names := func(asRoot bool) []string {
		m := &testModule{name: "a", declare: func(d *decl.Decl) {
			d.Limit(decl.Limit{Name: "root_only", Text: "holds as root", AsRoot: true}, decl.Limit{Name: "always", Text: "holds"})
		}}
		coretest.New(t, coretest.Options{AsRoot: asRoot}, m)
		var out []string
		for _, l := range m.c.Limits() {
			if l.Name == "root_only" || l.Name == "always" {
				out = append(out, l.Name)
			}
		}
		return out
	}
	if got := names(false); !slices.Equal(got, []string{"always"}) {
		t.Fatalf("not root: %v", got)
	}
	if got := names(true); !slices.Equal(got, []string{"root_only", "always"}) {
		t.Fatalf("root: %v", got)
	}
}
