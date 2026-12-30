package core_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// atOnce is a change that the test's kind asks no yes for.
func atOnce(folder, mode string) json.RawMessage {
	b, _ := json.Marshal(modeContent{Folder: folder, Mode: mode, AtOnce: true})
	return b
}

// What a session asks for waits for the user's yes also where its kind asks for none,
// alone and as a revert; what a terminal asks for and what nestbox does itself go by the
// kind.
func TestWhatASessionAsksForAlwaysWaitsForAYes(t *testing.T) {
	t.Parallel()
	k := newModeKind()
	k.modes["web"] = "default"
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	session := func(kind string, content any) change.Proposed {
		t.Helper()
		b, _ := json.Marshal(content)
		r := h.Tool("entry", "cse_1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: b})
		if !strings.Contains(string(r.Data), "Now use changes_confirm with id chg-") {
			t.Errorf("the answer: %s", r.Data)
		}
		p := mustProposed(t, h, r)
		if p.State != "pending" || !p.NeedsConfirm || p.AppliedAtOnce || p.Ask {
			t.Fatalf("%s of a session: %+v", kind, p)
		}
		return p
	}
	confirmed := func(p change.Proposed) {
		t.Helper()
		if r := h.Confirm("cse_1", p.ID); !r.OK {
			t.Fatalf("%+v", r.Error)
		}
	}
	set := session("start_mode", atOnce("web", "plan"))
	if k.modes["web"] != "default" || k.applies != 0 {
		t.Fatalf("applied without a yes: %v", k.modes)
	}
	confirmed(set)
	if k.modes["web"] != "plan" {
		t.Fatalf("not applied after it: %v", k.modes)
	}
	back := session(change.KindRevert, change.RevertContent{ID: set.ID})
	if k.modes["web"] != "plan" || back.Kind != "start_mode" || back.RevertOf != set.ID || !strings.Contains(back.Statement, ", undoing "+set.ID) {
		t.Fatalf("the revert: %+v; %v", back, k.modes)
	}
	confirmed(back)
	if k.modes["web"] != "default" {
		t.Fatalf("not undone: %v", k.modes)
	}
	if p := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", "plan")})); !p.AppliedAtOnce {
		t.Errorf("at a terminal: %+v", p)
	}
	own, err := k.c.Changes().Propose(change.Proposal{Kind: "start_mode", Content: atOnce("web", "auto")})
	if err != nil || !own.AppliedAtOnce || k.modes["web"] != "auto" {
		t.Errorf("by nestbox itself: %+v, %v", own, err)
	}
}

// A module that hands a request on to the service cannot leave out who asked: any
// caller but a terminal and nestbox itself needs the yes.
func TestOnlyATerminalAndNestboxItselfChangeWithoutAYes(t *testing.T) {
	t.Parallel()
	k := newModeKind()
	coretest.New(t, coretest.Options{NoKeeper: true}, k)
	for class, waits := range map[decl.Class]bool{0: false, decl.Terminal: false, decl.ToolProcess: true, decl.Hook: true, decl.Other: true} {
		p, err := k.c.Changes().Propose(change.Proposal{Kind: "start_mode", Content: atOnce("web", "plan"), Caller: core.Caller{Class: class, Folder: "entry", Session: "cse_1"}, TTY: true})
		if err != nil || p.NeedsConfirm != waits {
			t.Errorf("%s: %+v, %v", class, p, err)
		}
	}
}

// In a session whose mode denies the question nothing is done, and the answer names the
// command that asks at a terminal, by the mode that its hooks told last, else by the one
// its folder's sessions start in.
func TestASessionInDontAskIsToldTheCommandThatConfirms(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		told, start string
		atTerminal  bool
	}{{"dontAsk", "", true}, {"dontAsk", "plan", true}, {"", "dontAsk", true}, {"auto", "dontAsk", false}, {"", "", false}} {
		k := newModeKind()
		sessions := &testModule{name: "sessions", start: func(co core.Core) error {
			co.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
				return []records.SessionRecord{{ID: "cse_1", Folder: "entry", Mode: c.told}}, nil
			}))
			co.Contribute(core.ModeReader(func(folder string) string { return map[string]string{"entry": c.start}[folder] }))
			return nil
		}}
		h := coretest.New(t, coretest.Options{NoKeeper: true}, k, sessions)
		r := h.Tool("entry", "cse_1", coredecl.ToolPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", "plan")})
		var text string
		_ = json.Unmarshal(r.Data, &text)
		p := mustProposed(t, h, r)
		names, asks := strings.Contains(text, "'nestbox changes confirm "+p.ID+"' in a terminal"), strings.Contains(text, "Now use changes_confirm")
		if names != c.atTerminal || asks == c.atTerminal || k.applies != 0 || p.State != "pending" {
			t.Errorf("%+v: %s\n%s", c, p.State, text)
		}
		var st change.StateReply
		h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}), &st)
		if st.State != "applied" || k.modes["web"] != "plan" {
			t.Errorf("confirmed at a terminal: %+v", st)
		}
	}
}

// Where nestbox knows that the hooks of the session's folder do not run, the question
// would show nothing of the change, so the answer names the terminal at once.
func TestASessionWhoseHooksDoNotRunIsToldTheCommandThatConfirms(t *testing.T) {
	t.Parallel()
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	for _, run := range []bool{true, false, true} {
		k.c.Publish(facts.SetPluginHealthy(ipc.Folder("entry"), run))
		h.Settle()
		r := h.Tool("entry", "cse_1", coredecl.ToolPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce("web", "plan")})
		var text string
		_ = json.Unmarshal(r.Data, &text)
		p := mustProposed(t, h, r)
		names, asks := strings.Contains(text, "hooks do not run in it") && strings.Contains(text, "'nestbox changes confirm "+p.ID+"' in a terminal"), strings.Contains(text, "Now use changes_confirm")
		if names == run || asks != run || k.applies != 0 || p.State != "pending" {
			t.Errorf("the hooks run %v: %s\n%s", run, p.State, text)
		}
	}
}

// A revert that is refused says what became of the change and what to do.
func TestARefusedRevertSaysWhichItIsAndWhatToDo(t *testing.T) {
	t.Parallel()
	k := newModeKind()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, k)
	refused := func(id string, want ...string) {
		t.Helper()
		b, _ := json.Marshal(change.RevertContent{ID: id})
		for _, r := range []struct {
			by  string
			got func() (string, string)
		}{
			{"a terminal", func() (string, string) {
				r := h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: id})
				if r.OK {
					return "", string(r.Data)
				}
				return r.Error.Code, r.Error.Message
			}},
			{"a session", func() (string, string) {
				r := h.Tool("entry", "cse_1", coredecl.ToolPropose, change.ProposeArgs{Kind: change.KindRevert, Content: b})
				if r.OK {
					return "", string(r.Data)
				}
				return r.Error.Code, r.Error.Message
			}},
		} {
			code, text := r.got()
			for _, w := range want {
				w = strings.ReplaceAll(w, "ID", id)
				if by, only, ok := strings.Cut(w, ">"); ok {
					if by != r.by {
						continue
					}
					w = only
				}
				if code != "not_revertible" || !strings.Contains(text, w) {
					t.Errorf("%s, %s: %s: %s\nwant %s", id, r.by, code, text, w)
				}
			}
		}
	}
	at := func(folder, mode string) change.Proposed {
		t.Helper()
		return mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "start_mode", Content: atOnce(folder, mode)}))
	}
	pending := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	refused(pending.ID, "ID still waits for a yes and is not in force; ", "a terminal>'nestbox changes reject ID' ends it.", "a session>changes_reject with this id ends it.")
	h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: pending.ID})
	refused(pending.ID, "ID was rejected and changed nothing, so there is nothing to undo.")

	older := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "plan")))
	newer := mustProposed(t, h, h.Tool("entry", "cse_1", coredecl.ToolPropose, proposeArgs("web", "auto")))
	refused(older.ID, "ID was replaced by "+newer.ID+" and changed nothing, so there is nothing to undo.")

	first := at("web", "plan")
	back := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: first.ID}))
	refused(first.ID, "ID was undone already, by "+back.ID+"; undoing "+back.ID+" brings it back.")
	again := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: back.ID}))
	if again.State != "applied" || k.modes["web"] != "plan" {
		t.Fatalf("the revert of the revert: %+v", again)
	}
	third := mustProposed(t, h, h.Call(coretest.Terminal(), true, coredecl.OpRevert, change.IDArgs{ID: first.ID}))
	if third.State != "applied" || k.modes["web"] != "" {
		t.Fatalf("a change that is in force again is undone again: %+v", third)
	}

	k.fail = 9
	stuck := at("api", "plan")
	refused(stuck.ID, "ID is confirmed and still being applied; undo it once it is applied. 'nestbox changes show ID' tells its state.")
	for range 3 {
		h.Advance(4 * time.Minute)
	}
	refused(stuck.ID, "ID is not applied yet: it failed ", "a terminal>'nestbox changes reject ID' ends it.")
	h.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: stuck.ID})
	refused(stuck.ID, "steps already made: written. Change back what is not wanted.")
}

// An unknown field, or no id, is refused as in every kind.
func TestARevertIsAskedForByItsIDAlone(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, newModeKind())
	for content, want := range map[string]string{`{}`: "A revert needs the id", `{"id":"chg-NONE"}`: "No change chg-NONE; run 'nestbox changes --all'",
		`{"id":"chg-NONE","now":true}`: `has no field "now"; its fields are id.`} {
		r := h.Tool("entry", "cse_1", coredecl.ToolPropose, change.ProposeArgs{Kind: change.KindRevert, Content: json.RawMessage(content)})
		if r.OK || !strings.Contains(r.Error.Message, want) {
			t.Errorf("%s: %+v", content, r)
		}
	}
	if r := h.Tool("web", "cse_w", coredecl.ToolPropose, change.ProposeArgs{Kind: change.KindRevert, Content: json.RawMessage(`{"id":"chg-NONE"}`)}); r.OK || r.Error.Code != "not_allowed" {
		t.Errorf("a listed folder's session: %+v", r)
	}
}
