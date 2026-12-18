package core_test

import (
	"encoding/json"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

type readArgs struct {
	ID string `json:"id"`
}

func TestARefusedReadIsToldToTheModulesThatWatchForIt(t *testing.T) {
	var got []core.ReadRefused
	m := &testModule{name: "reader",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "kept_read", Kind: decl.Read, Args: readArgs{}, Reply: readArgs{}, Doc: "Read."})
		},
		start: func(c core.Core) error {
			c.Handle("kept_read", func(call *core.Call) { call.Reply(readArgs{ID: "ok"}) })
			c.On(core.OnNotify(core.NotifyReadRefused, core.Observe, func(d any) { got = append(got, d.(core.ReadRefused)) }))
			return nil
		}}
	h := coretest.New(t, coretest.Options{}, m)
	if r := h.Call(coretest.Terminal(), true, "kept_read", readArgs{ID: "a"}); !r.OK {
		t.Fatalf("a terminal with a real terminal was refused: %+v", r.Error)
	}
	if len(got) != 0 {
		t.Fatalf("a read that worked was told as refused: %+v", got)
	}
	if r := h.Call(coretest.Terminal(), false, "kept_read", readArgs{ID: "b"}); r.OK {
		t.Fatal("a read without a real terminal worked")
	}
	if len(got) != 1 || got[0].Op != "kept_read" || got[0].Caller.Class != decl.Terminal {
		t.Fatalf("refusals: %+v", got)
	}
	var a readArgs
	if err := json.Unmarshal(got[0].Args, &a); err != nil || a.ID != "b" {
		t.Fatalf("args: %s %v", got[0].Args, err)
	}
}
