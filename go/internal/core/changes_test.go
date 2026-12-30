package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// modeContent is the content of the test's change kind: a folder's start
// mode.
type modeContent struct {
	Folder string `json:"folder"`
	Mode   string `json:"mode"`
	AtOnce bool   `json:"at_once,omitempty"`
}

// modeKind is a change kind that sets a folder's start mode in memory; fail
// makes its applies fail, refuse lists modes it refuses for their content.
type modeKind struct {
	*testModule
	modes   map[string]string
	fail    int // applies that fail before one succeeds
	steps   []string
	ended   []string
	applies int
}

func newModeKind() *modeKind {
	k := &modeKind{modes: map[string]string{}}
	k.testModule = &testModule{name: "launch", start: func(c core.Core) error {
		c.Changes().Register(change.Kind{Name: "start_mode",
			Plan: func(r change.PlanRequest) (change.Plan, error) {
				var mc modeContent
				if err := json.Unmarshal(r.Content, &mc); err != nil {
					return change.Plan{}, err
				}
				if mc.Mode == "bypassPermissions" {
					return change.Plan{}, change.Refuse("bypass_forbidden", "nestbox does not set bypassPermissions.")
				}
				if mc.Mode == "unknown_name" {
					return change.Plan{}, change.Refuse("not_found", "There is no such folder.")
				}
				return change.Plan{Target: "folder " + mc.Folder, Folder: mc.Folder, What: "start mode " + mc.Mode,
					Timing: "at the service's next restart, when it is idle", Targets: []confirm.Target{{File: "folders.toml:" + mc.Folder}},
					NeedsConfirm: !mc.AtOnce, Old: k.modes[mc.Folder], New: mc.Mode}, nil
			},
			Apply: func(a *change.Applying) {
				k.applies++
				var mc modeContent
				json.Unmarshal([]byte(a.Change.Content), &mc)
				k.steps = append(k.steps, a.Progress())
				if a.Progress() == "" {
					a.Step("written")
				}
				if k.fail > 0 {
					k.fail--
					a.Fail(errors.New("the file is locked"))
					return
				}
				k.modes[mc.Folder] = mc.Mode
				a.Done()
			},
			Revert: func(r confirm.Record) (json.RawMessage, error) {
				var mc modeContent
				json.Unmarshal([]byte(r.Content), &mc)
				mc.Mode = r.Old
				return json.Marshal(mc)
			},
			Ended: func(r confirm.Record) { k.ended = append(k.ended, r.ID+":"+string(r.State)) },
			Outcome: func(r confirm.Record) string {
				var mc modeContent
				json.Unmarshal([]byte(r.Content), &mc)
				return mc.Folder + " starts in mode " + k.modes[mc.Folder] + "."
			},
		})
		return nil
	}}
	return k
}

func proposeArgs(folder, mode string) change.ProposeArgs {
	b, _ := json.Marshal(modeContent{Folder: folder, Mode: mode})
	return change.ProposeArgs{Kind: "start_mode", Content: b}
}

func mustProposed(t *testing.T, h *coretest.Harness, r api.Response) change.Proposed {
	t.Helper()
	var p change.Proposed
	h.Decode(r, &p)
	return p
}

func TestAChangeFromTheEntryAppliesOnlyOnceConfirmedWithItsText(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	if want := "Start mode plan for folder web at the service's next restart, when it is idle."; p.Statement != want {
		t.Errorf("the text is %q, want %q", p.Statement, want)
	}
	if p.State != "pending" || p.Ask || !p.Expires.Equal(coretest.Start.Add(24*time.Hour)) ||
		!strings.HasPrefix(p.ID, "chg-") || len(p.ID) != 8 {
		t.Fatalf("proposed %+v", p)
	}
	if k.modes["web"] != "" {
		t.Fatal("applied before confirmation")
	}
	r := h.Tool("entry", "cse_1", coredecl.ToolConfirm, change.ConfirmArgs{ID: p.ID, Summary: "something else"})
	if r.OK || r.Error.Code != "description_mismatch" || k.modes["web"] != "" {
		t.Fatalf("a wrong description: %+v", r)
	}
	var st change.StateReply
	h.Decode(h.Confirm("cse_1", p.ID), &st)
	if st.State != "applied" || k.modes["web"] != "plan" {
		t.Fatalf("state %+v, mode %q", st, k.modes["web"])
	}
}

func TestTheTextSaysThatTheTurnReadOtherSessions(t *testing.T) {
	k := newModeKind()
	sessions := &testModule{name: "sessions"}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k, sessions)
	sessions.c.Publish(facts.SetReadOthers("cse_2", true))
	p := mustProposed(t, h, h.Tool("entry", "cse_2", coredecl.ToolPropose, proposeArgs("web", "plan")))
	if !strings.Contains(p.Statement, ". The session that asked was given messages from others in the same turn, so the request may come from one of them.") {
		t.Fatalf("description:\n%s", p.Statement)
	}
}

func TestChangeToolsAreRefusedOutsideTheEntryAndTheRefusalIsRecorded(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	r := h.Tool("web", "cse_3", coredecl.ToolPropose, proposeArgs("web", "plan"))
	if r.OK || r.Error.Code != api.CodeNotAllowed || r.Error.Exit != api.ExitNotAllowed || r.Error.Where != "" ||
		r.Error.Message != "A listed folder's session cannot make nestbox changes; ask in a session of the host entry, or run nestbox in a terminal on the host." {
		t.Fatalf("answer %+v", r)
	}
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	r = h.Tool("web", "cse_3", coredecl.ToolConfirm, change.ConfirmArgs{ID: p.ID, Summary: p.Statement})
	if r.OK {
		t.Fatal("a folder's session confirmed a change")
	}
	refused := h.EventsOf("change_refused")
	if len(refused) != 2 || refused[0].Folder != "web" || refused[0].Fields["reason"] != "not_entry" {
		t.Fatalf("records %+v", refused)
	}
	if k.modes["web"] != "" {
		t.Fatal("something changed")
	}
}

func TestNoOtherCallerCanConfirmAChange(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	args := change.ConfirmArgs{ID: p.ID, Summary: p.Statement}
	cases := []struct {
		name   string
		caller core.Caller
		tty    bool
	}{
		{"a command run by a session", coretest.Other(), true},
		{"a terminal command without a real terminal", coretest.Terminal(), false},
		{"a hook program", coretest.HookOf("entry", "cse_1", "Stop"), false},
		{"the entry's tool process calling the operation directly", coretest.ToolOf("entry", "cse_1"), false},
	}
	for _, c := range cases {
		r := h.Call(c.caller, c.tty, coredecl.OpConfirm, args)
		if r.OK || r.Error.Exit != api.ExitNotAllowed {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
	if k.modes["web"] != "" {
		t.Fatal("applied")
	}
	if n := len(h.EventsOf("change_refused")); n != len(cases) {
		t.Fatalf("%d refusals recorded", n)
	}
	// Each record says in words what was refused and from where, not the
	// caller class or the check's code alone.
	for _, e := range h.EventsOf("change_refused") {
		if !regexp.MustCompile(` refused(: `+decl.NotOwnTerminal+`\.| for session \S+: a session may not do this\.)$`).MatchString(e.What) ||
			strings.Contains(e.What, "pid") {
			t.Errorf("the record reads %q", e.What)
		}
	}
	// A message relayed from another session is no confirmation
	// either: only the description's own channel counts.
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "pending" {
		t.Fatalf("state %+v", st)
	}
}

// A terminal is asked a short statement, without the id or its own
// source, and its yes confirms; the display shows the same statement again.
func TestATerminalConfirmsWithAYesToItsShortStatement(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "plan")))
	if !p.Ask || p.Statement != "Start mode plan for folder web at the service's next restart, when it is idle." {
		t.Fatalf("proposed %+v", p)
	}
	h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID})
	d := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: p.ID}))
	if !d.Ask || d.Statement != p.Statement {
		t.Fatalf("display %+v", d)
	}
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}), &st)
	if st.State != "applied" || k.modes["web"] != "plan" {
		t.Fatalf("state %+v", st)
	}
	recs, _ := k.c.Changes().Records()
	if recs[0].ConfirmedBy == "" {
		t.Fatalf("record %+v", recs[0])
	}
	// A session's change shown at a terminal carries who asked and
	// when, for the command to say.
	q := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("docs", "plan")))
	qd := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpDisplay, change.IDArgs{ID: q.ID}))
	if d := qd; strings.Contains(d.Statement, "Asked") || d.Source != "the entry's session" || d.Created.IsZero() || d.Expires.IsZero() {
		t.Fatalf("display %+v", d)
	}
}

func TestAChangeRefusedForItsContentIsRecordedAndExitsOne(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	r := h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "bypassPermissions"))
	if r.OK || r.Error.Code != "bypass_forbidden" || r.Error.Exit != api.ExitError {
		t.Fatalf("answer %+v", r)
	}
	if ev := h.EventsOf("change_refused"); len(ev) != 1 || ev[0].Fields["reason"] != "bypass_forbidden" {
		t.Fatalf("records %+v", ev)
	}
}

func TestAChangeNeedingNoConfirmationIsAppliedAtOnceRecordedAndRevertible(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	k.modes["web"] = "default"
	b, _ := json.Marshal(modeContent{Folder: "web", Mode: "plan", AtOnce: true})
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b}))
	if !p.AppliedAtOnce || p.State != "applied" || k.modes["web"] != "plan" {
		t.Fatalf("proposed %+v", p)
	}
	var list change.ListReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpList, change.ListArgs{All: true}), &list)
	if len(list.Changes) != 1 || list.Changes[0].Old != "default" || list.Changes[0].New != "plan" ||
		list.Changes[0].Source != "terminal" || list.Changes[0].What != "start mode plan" || list.Changes[0].Folder != "web" {
		t.Fatalf("history %+v", list.Changes)
	}
	rv := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: p.ID}))
	if !rv.AppliedAtOnce || k.modes["web"] != "default" || !strings.Contains(rv.Statement, ", undoing "+p.ID) {
		t.Fatalf("revert %+v", rv)
	}
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || st.RevertedBy != rv.ID {
		t.Errorf("an answer about the reverted change: %+v", st)
	}
}

func TestANewerPendingChangeSupersedesTheOlder(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	first := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	second := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "acceptEdits")))
	var st change.StateReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: first.ID}), &st)
	if st.State != "superseded" || st.Reason != "replaced by "+second.ID {
		t.Fatalf("state %+v", st)
	}
	r := h.Confirm("cse_1", first.ID)
	if r.OK || r.Error.Code != "change_superseded" {
		t.Fatalf("confirming the old one: %+v", r)
	}
	if len(k.ended) != 1 || k.ended[0] != first.ID+":superseded" {
		t.Fatalf("ended %v", k.ended)
	}
}

func TestAPendingChangeExpiresAndCanBeRejected(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	a := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	b := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("api", "plan")))
	var st change.StateReply
	h.Decode(h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: b.ID}), &st)
	if st.State != "rejected" {
		t.Fatalf("reject %+v", st)
	}
	h.Advance(24*time.Hour - time.Second)
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: a.ID}), &st)
	if st.State != "pending" || !st.Expires.Equal(coretest.Start.Add(24*time.Hour)) {
		t.Fatalf("before expiry %+v", st)
	}
	h.Advance(time.Second)
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: a.ID}), &st)
	if st.State != "expired" {
		t.Fatalf("after expiry %+v", st)
	}
	if len(k.ended) != 2 {
		t.Fatalf("ended %v", k.ended)
	}
}

func TestAConfirmedChangeThatFailsIsRetriedFromTheFailedStepAndStallsOnTheThirdFailure(t *testing.T) {
	k := newModeKind()
	k.fail = 4
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "plan")))
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}), &st)
	if st.State != "applying" || st.Failures != 1 || st.Reason == "" {
		t.Fatalf("after the first try %+v", st)
	}
	h.Advance(30 * time.Second) // second try
	h.Advance(time.Minute)      // third try: stalled
	if ev := h.EventsOf("change_apply_stalled"); len(ev) != 1 || ev[0].State != "open" || ev[0].Key != p.ID {
		t.Fatalf("events %+v", ev)
	}
	// A restarted warden retries from the failed step at once.
	h.Restart()
	if k.applies != 4 {
		t.Fatalf("%d applies", k.applies)
	}
	h.Advance(4 * time.Minute)
	st = change.StateReply{}
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || k.modes["web"] != "plan" || st.Reason != "" {
		t.Fatalf("finally %+v", st)
	}
	for i, s := range k.steps[1:] {
		if s != "written" {
			t.Fatalf("try %d did not resume after the failed step: %v", i+2, k.steps)
		}
	}
	if ev := h.EventsOf("change_apply_stalled"); ev[0].State == "open" {
		t.Fatal("the stalled event stays open after it applied")
	}
}

func TestRejectingAStalledChangeEndsItWithTheStepsMadeAndTheNextOfItsFileProceeds(t *testing.T) {
	k := newModeKind()
	k.fail = 3
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	b1, _ := json.Marshal(modeContent{Folder: "web", Mode: "plan", AtOnce: true})
	b2, _ := json.Marshal(modeContent{Folder: "web", Mode: "acceptEdits", AtOnce: true})
	first := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b1}))
	second := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b2}))
	// Failing, not yet stalled: a rejection leaves it as it is.
	var st change.StateReply
	h.Decode(h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: first.ID}), &st)
	if st.State != "applying" {
		t.Fatalf("a failing change that is not stalled: %+v", st)
	}
	h.Advance(30 * time.Second)
	h.Advance(time.Minute) // the third failure stalls it
	if ev := h.EventsOf("change_apply_stalled"); len(ev) != 1 || ev[0].State != "open" {
		t.Fatalf("events %+v", ev)
	}
	h.Decode(h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: first.ID}), &st)
	if st.State != "rejected" || !st.Stopped || st.Steps != "written" {
		t.Fatalf("rejected %+v", st)
	}
	if ev := h.EventsOf("change_apply_stalled"); ev[0].State == "open" {
		t.Fatal("the stalled event stays open")
	}
	if len(k.ended) != 1 || k.ended[0] != first.ID+":rejected" {
		t.Fatalf("ended %v", k.ended)
	}
	h.Advance(5 * time.Minute)
	if k.modes["web"] != "acceptEdits" {
		t.Fatalf("the change behind it did not proceed: mode %q", k.modes["web"])
	}
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: second.ID}), &st)
	if st.State != "applied" {
		t.Fatalf("second %+v", st)
	}
	if r := h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: first.ID}); r.OK || r.Error.Code != "not_revertible" {
		t.Fatalf("revert of the stopped change: %+v", r)
	}
}

func TestChangesOfOneFileApplyOneAfterTheOther(t *testing.T) {
	k := newModeKind()
	k.fail = 1
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	b1, _ := json.Marshal(modeContent{Folder: "web", Mode: "plan", AtOnce: true})
	b2, _ := json.Marshal(modeContent{Folder: "web", Mode: "acceptEdits", AtOnce: true})
	first := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b1}))
	second := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b2}))
	if first.State != "applying" || second.State != "applying" || k.applies != 1 {
		t.Fatalf("first %+v second %+v applies %d", first, second, k.applies)
	}
	h.Advance(30 * time.Second)
	if k.modes["web"] != "acceptEdits" || k.applies != 3 {
		t.Fatalf("mode %q after %d applies", k.modes["web"], k.applies)
	}
}

func TestChangeQueriesRunAnywhere(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	for _, c := range []core.Caller{coretest.Other(), coretest.Terminal()} {
		var rec change.RecordReply
		h.Decode(h.Call(c, false, coredecl.OpShow, change.IDArgs{ID: p.ID}), &rec)
		if rec.ID != p.ID || rec.State != "pending" || rec.Statement != p.Statement {
			t.Fatalf("show %+v", rec)
		}
	}
	r := h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: "chg-NONE"})
	if r.OK || r.Error.Code != api.CodeNotFound {
		t.Fatalf("unknown id %+v", r)
	}
}

func TestOldChangeRecordsArePruned(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	b, _ := json.Marshal(modeContent{Folder: "web", Mode: "plan", AtOnce: true})
	h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b})
	pending := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("api", "plan")))
	n, err := k.c.Changes().Prune(coretest.Start.Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	recs, _ := k.c.Changes().Records()
	if len(recs) != 1 || recs[0].ID != pending.ID {
		t.Fatalf("left %+v", recs)
	}
}

// Rejecting a change that is no longer pending changes nothing: an applied
// change stays applied and its kind is not told it ended unapplied.
func TestRejectingAChangeThatIsNotPendingChangesNothing(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	b, _ := json.Marshal(modeContent{Folder: "web", Mode: "plan", AtOnce: true})
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b}))
	var st change.StateReply
	h.Decode(h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || len(k.ended) != 0 {
		t.Fatalf("reject of an applied change: %+v, ended %v", st, k.ended)
	}
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" {
		t.Fatalf("recorded as %+v", st)
	}
}

// Only an applied change can be reverted: a pending or a rejected one is
// refused, and nothing is proposed.
func TestOnlyAnAppliedChangeCanBeReverted(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	pending := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	rejected := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("api", "plan")))
	h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: rejected.ID})
	for _, id := range []string{pending.ID, rejected.ID} {
		r := h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id})
		if r.OK || r.Error.Code != "not_revertible" {
			t.Fatalf("revert of %s: %+v", id, r)
		}
	}
	recs, _ := k.c.Changes().Records()
	if len(recs) != 2 {
		t.Fatalf("records %+v", recs)
	}
}

// Changes of one lock apply one after the other even when an apply ends
// later, from a worker's result: the next starts only once it is done.
func TestAnApplyThatEndsLaterKeepsTheNextOfItsLockWaiting(t *testing.T) {
	var running, most int
	m := &testModule{name: "launch"}
	m.start = func(c core.Core) error {
		c.Changes().Register(change.Kind{Name: "slow",
			Plan: func(r change.PlanRequest) (change.Plan, error) {
				return change.Plan{Target: "folder web", What: string(r.Content), Targets: []confirm.Target{{File: "folders.toml:web"}}}, nil
			},
			Apply: func(a *change.Applying) {
				running++
				most = max(most, running)
				core.Go(c, "write", 0, a.Change.ID, func(context.Context, string) (string, error) { return "", nil },
					func(string, error) {
						running--
						a.Done()
					})
			}})
		return nil
	}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	var ids []string
	for _, content := range []string{`{"n":1}`, `{"n":2}`, `{"n":3}`} {
		p, err := m.c.Changes().Propose(change.Proposal{Kind: "slow", Content: json.RawMessage(content), Caller: coretest.Terminal()})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	h.Settle()
	if most != 1 {
		t.Fatalf("%d applies of one lock ran at once", most)
	}
	for _, id := range ids {
		var st change.StateReply
		h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: id}), &st)
		if st.State != "applied" {
			t.Fatalf("%s: %+v", id, st)
		}
	}
}

// Changes are asked for only from the entry's sessions: a tool on a
// change operation is entry-only, the declarations check requires it, and the
// warden refuses it in any other folder.
func TestAChangeToolIsRefusedOutsideTheEntry(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	r := h.Tool("web", "cse_2", coredecl.ToolPropose, proposeArgs("web", "plan"))
	if r.OK || r.Error.Code != api.CodeNotAllowed {
		t.Fatalf("from a listed folder: %+v", r)
	}
	if ev := h.EventsOf("change_refused"); len(ev) != 1 {
		t.Fatalf("refusals recorded %+v", ev)
	}
	if r := h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")); !r.OK {
		t.Fatalf("from the entry: %+v", r.Error)
	}
}

func TestAModuleWithdrawsAPendingChangeOfItsOwnThatBecameMoot(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	k.c.Changes().Withdraw(p.ID, "the file was put back by hand")
	var st change.StateReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "superseded" || st.Reason != "the file was put back by hand" {
		t.Fatalf("state %+v", st)
	}
	if len(k.ended) != 1 {
		t.Fatalf("ended %v", k.ended)
	}
	k.c.Changes().Withdraw(p.ID, "again")
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.Reason != "the file was put back by hand" || len(k.ended) != 1 {
		t.Fatalf("an ended change was withdrawn again: %+v %v", st, k.ended)
	}
}

func TestATypoOrUnknownNameAtATerminalIsRefusedButNotRecorded(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	r := h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "unknown_name"))
	if r.OK || r.Error.Code != "not_found" {
		t.Fatalf("answer %+v", r)
	}
	if ev := h.EventsOf("change_refused"); len(ev) != 0 {
		t.Fatalf("a person's own mistake was recorded: %+v", ev)
	}
}

// The confirm command first asks for the change's display; a refusal of that
// request is recorded under the command a person typed, never under the
// operation's own name.
func TestARefusedDisplayIsRecordedAsTheConfirmCommand(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	if r := h.Call(coretest.Other(), true, coredecl.OpDisplay, change.IDArgs{ID: p.ID}); r.OK {
		t.Fatal("a command run by a session was shown the code")
	}
	refused := h.EventsOf("change_refused")
	if len(refused) != 1 || !strings.HasPrefix(refused[0].What, "nestbox changes confirm refused: ") ||
		strings.Contains(refused[0].What, coredecl.OpDisplay) {
		t.Fatalf("records %+v", refused)
	}
}

// Once applied, a change's state says what is true now of its target, in the
// kind's own words; before that it says nothing of the kind.
func TestAnAppliedChangeSaysWhatIsTrueNowOfItsTarget(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("web", "plan")))
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "pending" || st.Outcome != "" {
		t.Fatalf("pending %+v", st)
	}
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}), &st)
	h.Settle()
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "applied" || st.Outcome != "web starts in mode plan." {
		t.Fatalf("applied %+v", st)
	}
	b, _ := json.Marshal(modeContent{Folder: "docs", Mode: "plan", AtOnce: true})
	at := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: b}))
	if !at.AppliedAtOnce || at.Outcome != "docs starts in mode plan." {
		t.Fatalf("applied at once %+v", at)
	}
}

func TestAChangeConfirmedByASessionNamesItsAddressBesideTheRecordedCaller(t *testing.T) {
	k := newModeKind()
	sessions := &testModule{name: "sessions", start: func(c core.Core) error {
		c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
			return []records.SessionRecord{{ID: "cse_1", Address: "box/entry/1", Folder: "entry"}}, nil
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k, sessions)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	h.Confirm("cse_1", p.ID)
	var rec change.RecordReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: p.ID}), &rec)
	if !strings.Contains(rec.ConfirmedBy, "cse_1") || rec.ConfirmedByAddress != "box/entry/1" || rec.AskedByAddress != "box/entry/1" {
		t.Errorf("confirmed by %q, address %q", rec.ConfirmedBy, rec.ConfirmedByAddress)
	}
	// A terminal's decision has no address.
	q := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, proposeArgs("docs", "plan")))
	h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: q.ID})
	var term change.RecordReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: q.ID}), &term)
	if term.ConfirmedBy == "" || term.ConfirmedByAddress != "" {
		t.Errorf("terminal: %q, address %q", term.ConfirmedBy, term.ConfirmedByAddress)
	}
}

func TestAPendingChangeExpiresByTheCalendar(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true, HostClock: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	h.Clock.Sleep(25 * time.Hour)
	h.Advance(time.Minute)
	var st change.StateReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.State != "expired" {
		t.Fatalf("a day after it was proposed, most of it asleep: %+v", st)
	}
}

// The answer to a proposal has the text and asks for the id alone; the question shows
// that text, whatever the session gives, and the answer after the yes says what the user
// agreed to.
func TestTheAnswerToAProposalAsksForTheIDAloneAndTheHookGivesTheText(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	const said = "Start mode plan for folder web at the service's next restart, when it is idle."
	var text string
	h.Decode(h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")), &text)
	id := regexp.MustCompile(`(?m)^ID: +(chg-\S+)$`).FindStringSubmatch(text)
	if id == nil || !strings.HasSuffix(text, "\n\n"+said+"\n\nNothing is changed yet, and the user has not been asked. "+
		"Now use changes_confirm with id "+id[1]+": this call is what asks them. Claude Code then shows them this text with the question, "+
		"and nothing changes before the yes. Do not ask them yourself, and do not tell them to confirm before this call.\n") {
		t.Fatalf("the answer:\n%s", text)
	}
	r := h.Tool("entry", "cse_1", coredecl.ToolConfirm, map[string]string{"id": id[1]})
	if r.OK || r.Error.Code != "description_mismatch" || !strings.Contains(r.Error.Message, "'nestbox changes confirm "+id[1]+"' in a terminal") || k.modes["web"] != "" {
		t.Fatalf("without the hook: %+v, %v", r, k.modes)
	}
	h.Decode(h.Confirm("cse_1", id[1]), &text)
	if want := "The user said yes to: " + said + "\nweb starts in mode plan.\n"; text != want || k.modes["web"] != "plan" {
		t.Fatalf("after the yes:\n%s\nwant\n%s", text, want)
	}
}

// A yes counts for the text that the question showed, and for the change as it is when
// the yes comes.
func TestAYesToATextThatIsNoLongerTheChangesAppliesNothing(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	propose := func(mode string) change.Proposed {
		return mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", mode)))
	}
	question := func(id string) change.ConfirmArgs {
		t.Helper()
		var q change.QuestionReply
		h.Decode(h.Call(coretest.HookOf("entry", "cse_1", "ChangesConfirm"), false, coredecl.OpQuestion, change.IDArgs{ID: id}), &q)
		return change.ConfirmArgs{ID: id, Summary: q.Summary, Details: q.Details}
	}
	refused := func(what string, a change.ConfirmArgs, code string) {
		t.Helper()
		if r := h.Tool("entry", "cse_1", coredecl.ToolConfirm, a); r.OK || r.Error.Code != code {
			t.Errorf("%s: %+v", what, r)
		}
	}
	first := question(propose("plan").ID)
	second := question(propose("acceptEdits").ID)
	refused("replaced while the question stood", first, "change_superseded")
	refused("the text of another change", change.ConfirmArgs{ID: second.ID, Summary: first.Summary, Details: first.Details}, "description_mismatch")
	refused("no rows where there are some", change.ConfirmArgs{ID: second.ID, Summary: second.Summary}, "description_mismatch")
	refused("a row more", change.ConfirmArgs{ID: second.ID, Summary: second.Summary, Details: second.Details + "\nApplies never."}, "description_mismatch")
	if k.applies != 0 {
		t.Fatalf("applied: %v", k.modes)
	}
	if r := h.Tool("entry", "cse_1", coredecl.ToolConfirm, second); !r.OK || k.modes["web"] != "acceptEdits" {
		t.Fatalf("%+v, %v", r, k.modes)
	}
	refused("a second call with the same yes", second, "change_not_pending")
	if k.applies != 1 {
		t.Errorf("applied %d times", k.applies)
	}
	late := question(propose("default").ID)
	h.Advance(24 * time.Hour)
	refused("expired while the question stood", late, "change_expired")
}

// The text of a change is given to the hook of a session of the entry alone, and only
// while the change waits; another caller is refused alike whether there is one or not.
func TestTheQuestionsTextIsGivenToTheEntrysHookAloneWhileTheChangeWaits(t *testing.T) {
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	p := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	ask := func(c core.Caller, id string) api.Response {
		return h.Call(c, true, coredecl.OpQuestion, change.IDArgs{ID: id})
	}
	for name, c := range map[string]core.Caller{"a folder's hook": coretest.HookOf("web", "cse_2", "ChangesConfirm"), "a terminal": coretest.Terminal(),
		"a command of a session": coretest.Other(), "a hook of a session opened by hand": coretest.HandHookOf("s", "ChangesConfirm"),
	} {
		there, not := ask(c, p.ID), ask(c, "chg-NONE")
		if there.OK || not.OK || there.Error.Code != api.CodeNotAllowed || *there.Error != *not.Error || strings.Contains(there.Error.Message, "plan") {
			t.Errorf("%s: %+v; with an unknown id %+v", name, there.Error, not.Error)
		}
	}
	entry := coretest.HookOf("entry", "cse_1", "ChangesConfirm")
	if r := ask(entry, "chg-NONE"); r.OK || r.Error.Code != api.CodeNotFound {
		t.Errorf("unknown: %+v", r)
	}
	if r := ask(entry, p.ID); !r.OK {
		t.Errorf("%+v", r.Error)
	}
	if r := h.Confirm("cse_1", p.ID); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if r := ask(entry, p.ID); r.OK || r.Error.Code != "change_not_pending" {
		t.Errorf("applied: %+v", r)
	}
}

// Arguments of the wrong sort are refused in words, not in those of the decoder.
func TestAnArgumentOfTheWrongSortIsRefusedInWords(t *testing.T) {
	h := coretest.New(t, coretest.Options{})
	r := h.Call(coretest.Terminal(), false, coredecl.OpShow, map[string]any{"id": 4})
	if r.OK || r.Error.Code != api.CodeBadArgs || !strings.Contains(r.Error.Message, "id takes a text, not a number") || strings.Contains(r.Error.Message, "json") {
		t.Errorf("%+v", r.Error)
	}
}
