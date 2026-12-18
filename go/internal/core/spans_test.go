package core_test

import (
	"errors"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/logx"
)

func TestARefusalIsNotATimingFailureButAnInternalErrorIs(t *testing.T) {
	m := &testModule{name: "spans",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "span_refuse", Kind: decl.Query, Args: readArgs{}, Reply: readArgs{}, Doc: "Refuse."})
			d.Op(decl.Op{Name: "span_break", Kind: decl.Query, Args: readArgs{}, Reply: readArgs{}, Doc: "Break."})
		},
		start: func(c core.Core) error {
			c.Handle("span_refuse", func(call *core.Call) {
				call.Fail(&api.Error{Code: api.CodeNotFound, Message: "No such thing.", Exit: api.ExitError})
			})
			c.Handle("span_break", func(call *core.Call) { call.FailErr(errors.New("the disk is gone")) })
			return nil
		}}
	h := coretest.New(t, coretest.Options{}, m)
	h.Call(coretest.Terminal(), true, "span_refuse", readArgs{})
	h.Call(coretest.Terminal(), true, "span_break", readArgs{})
	failed := map[string]bool{}
	for _, r := range h.Logs.Find("", "core.request", "", "") {
		if r.Kind == logx.KindSpan {
			failed[r.Attr("op")] = r.Attr("ok") == "false" || r.Code != ""
		}
	}
	if failed["span_refuse"] {
		t.Error("a refusal was timed as a failure")
	}
	if !failed["span_break"] {
		t.Error("an internal error was not timed as a failure")
	}
}

// A warning is what a person should look at: a handler that holds the
// loop for a second or more, during which nothing else is answered. A
// shorter one, and a request that waits for work outside the loop (Claude
// Code's /usage, a folder coming online), are timings of diag perf and, with
// debug on, debug records.
func TestOnlyAHandlerHoldingTheLoopASecondOrMoreIsAWarning(t *testing.T) {
	var h *coretest.Harness
	m := &testModule{name: "spans",
		declare: func(d *decl.Decl) {
			for _, name := range []string{"span_busy", "span_stuck", "span_wait"} {
				d.Op(decl.Op{Name: name, Kind: decl.Query, Args: readArgs{}, Reply: readArgs{}, Doc: "Time."})
			}
		},
		start: func(c core.Core) error {
			c.Handle("span_busy", func(call *core.Call) {
				h.Clock.Advance(300 * time.Millisecond)
				call.Reply(readArgs{})
			})
			c.Handle("span_stuck", func(call *core.Call) {
				h.Clock.Advance(1500 * time.Millisecond)
				call.Reply(readArgs{})
			})
			c.Handle("span_wait", func(call *core.Call) {
				c.At(c.Now().Add(20*time.Second), core.Judge, "spans.wait", func() { call.Reply(readArgs{}) })
			})
			return nil
		}}
	h = coretest.New(t, coretest.Options{}, m)
	h.Call(coretest.Terminal(), true, "span_busy", readArgs{})
	h.Call(coretest.Terminal(), true, "span_stuck", readArgs{})
	req, _ := api.NewRequest("span_wait", "", readArgs{})
	answered := false
	h.W.Request(coretest.Terminal(), req, func(api.Response) { answered = true })
	h.Settle()
	h.Advance(20 * time.Second)
	if !answered {
		t.Fatal("the waiting request was not answered")
	}
	var warned []string
	for _, r := range h.Logs.Find("", "", "", "") {
		if r.Level == logx.Warn {
			warned = append(warned, r.Code+" "+r.Attr("ms"))
		}
	}
	if len(warned) != 1 || warned[0] != "slow_handler 1500" {
		t.Errorf("warnings %v, want the one of the handler that held the loop 1.5 s", warned)
	}
}

// A request of a session's tool process or hook is timed with the session,
// so the logs show which session asked for what.
func TestARequestOfASessionIsTimedWithItsSession(t *testing.T) {
	m := &testModule{name: "spans",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "span_ask", Kind: decl.ToolCall, Args: readArgs{}, Reply: readArgs{}, Doc: "Ask."})
		},
		start: func(c core.Core) error {
			c.Handle("span_ask", func(call *core.Call) { call.Reply(readArgs{}) })
			return nil
		}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	if r := h.Call(coretest.ToolOf("web", "cse_a"), false, "span_ask", readArgs{}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	h.Call(coretest.Terminal(), true, "span_ask", readArgs{})
	sessions := map[string]bool{}
	for _, r := range h.Logs.Find("", "core.request", "", "") {
		if r.Kind == logx.KindSpan && r.Attr("op") == "span_ask" {
			sessions[r.Session] = true
		}
	}
	if !sessions["cse_a"] || !sessions[""] || len(sessions) != 2 {
		t.Errorf("the timings' sessions %v, want cse_a for the tool's and none for the terminal's", sessions)
	}
}
