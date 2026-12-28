package core_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

// leaf is a change of keys in files: each target is "file key" or "file".
type leaf struct {
	Writes []string `json:"writes" doc:"what it writes"`
	Rest   bool     `json:"rest,omitempty" doc:"it waits for something before it ends"`
	Part   string   `json:"part,omitempty" doc:"what it writes by a change of its own"`
	Own    string   `json:"own,omitempty" set:"nestbox"`
	Menu   string   `json:"menu,omitempty" set:"command"`
}

// leaves is the module of that kind. A write of a file in broken fails; ended has
// each change that was applied by what it writes, in their order.
type leaves struct {
	*testModule
	broken         map[string]bool
	ended          []string
	resting        map[string]*change.Applying
	atStart, early []string // what the module changes in its own start, and what was applied by the end of that
}

func newLeaves() *leaves {
	m := &leaves{broken: map[string]bool{}, resting: map[string]*change.Applying{}}
	m.testModule = &testModule{name: "leaves", declare: func(d *decl.Decl) {
		d.ChangeKind(decl.ChangeKind{Name: "leaf", Content: leaf{}, Session: true, Doc: "Changes leaves.", Instead: "change them again"})
	}, start: func(c core.Core) error {
		c.Changes().Register(change.Kind{Name: "leaf",
			Plan: func(r change.PlanRequest) (change.Plan, error) {
				var l leaf
				if err := json.Unmarshal(r.Content, &l); err != nil {
					return change.Plan{}, err
				}
				p := change.Plan{Target: "leaves", What: strings.Join(l.Writes, ", "), Timing: "now", NeedsConfirm: r.Caller.Class != 0,
					Sentence: "Change " + strings.Join(l.Writes, ", ") + "?"}
				for _, w := range l.Writes {
					file, key, _ := strings.Cut(w, " ")
					p.Targets = append(p.Targets, confirm.Target{File: file, Key: key})
				}
				return p, nil
			},
			Apply: func(a *change.Applying) {
				var l leaf
				_ = json.Unmarshal([]byte(a.Change.Content), &l)
				name := strings.Join(l.Writes, ", ")
				if slices.ContainsFunc(l.Writes, func(w string) bool { return m.broken[strings.Split(w, " ")[0]] }) {
					a.Fail(errors.New("the file cannot be written"))
					return
				}
				if l.Part != "" {
					b, _ := json.Marshal(leaf{Writes: []string{l.Part}})
					_, _ = c.Changes().Propose(change.Proposal{Kind: "leaf", Content: b, PartOf: a.Change.ID})
				}
				if l.Rest && a.Progress() == "" {
					m.resting[name] = a
					a.Rest()
					return
				}
				m.ended = append(m.ended, name)
				a.Done()
			}})
		for _, w := range m.atStart {
			b, _ := json.Marshal(leaf{Writes: []string{w}})
			if _, err := c.Changes().Propose(change.Proposal{Kind: "leaf", Content: b}); err != nil {
				return err
			}
		}
		m.early = slices.Clone(m.ended)
		return nil
	}}
	return m
}

// rested ends the wait of a change.
func (m *leaves) rested(name string) {
	m.ended = append(m.ended, name)
	m.resting[name].Done()
}

func propose(t *testing.T, h *coretest.Harness, l leaf) change.Proposed {
	t.Helper()
	r := h.Call(coretest.Terminal(), true, "leaf", l)
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	return mustProposed(t, h, r)
}

func confirmed(t *testing.T, h *coretest.Harness, l leaf) string {
	t.Helper()
	p := propose(t, h, l)
	if r := h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	return p.ID
}

func stateOfChange(t *testing.T, h *coretest.Harness, id string) string {
	t.Helper()
	var rec change.RecordReply
	h.Decode(h.Call(coretest.Other(), false, coredecl.OpShow, change.IDArgs{ID: id}), &rec)
	return rec.State
}

func writes(what ...string) leaf { return leaf{Writes: what} }

func TestANewerChangeReplacesTheOnesThatShareATargetAndItsTextSaysWhich(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true}, newLeaves())
	one, other := propose(t, h, writes("a x")), propose(t, h, writes("a y"))
	if one.Statement != "Change a x?" || stateOfChange(t, h, one.ID) != "pending" {
		t.Fatalf("%q; the first is %s", one.Statement, stateOfChange(t, h, one.ID))
	}
	h.Clock.Advance(time.Second)
	both := propose(t, h, writes("a x", "b z"))
	if want := "Change a x, b z.\nThis replaces " + one.ID + "."; both.Statement != want {
		t.Errorf("statement %q, want %q", both.Statement, want)
	}
	if a, b := stateOfChange(t, h, one.ID), stateOfChange(t, h, other.ID); a != "superseded" || b != "pending" {
		t.Errorf("of the same place %s, of the same file %s", a, b)
	}
	last := propose(t, h, writes("a x", "a y"))
	if want := "Change a x, a y.\nThis replaces " + other.ID + ".\nThis replaces " + both.ID + ", which also changes z in b."; last.Statement != want {
		t.Errorf("statement %q, want %q", last.Statement, want)
	}
	// One that is refused, or applied, replaces nothing; nor is one replaced once
	// it was answered.
	h.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: last.ID})
	if again := propose(t, h, writes("a x")); again.Statement != "Change a x?" {
		t.Errorf("after a rejection %q", again.Statement)
	}
}

func TestAChangeOfTheSameFileWaitsForAStalledOneAndGoesOnOnceThatIsEnded(t *testing.T) {
	m := newLeaves()
	m.broken["a"] = true
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	stalled := confirmed(t, h, writes("a x"))
	for range 4 {
		h.Advance(5 * time.Minute)
	}
	if len(h.EventsOf("change_apply_stalled")) != 1 {
		t.Fatal("it did not stall")
	}
	m.broken["a"] = false
	waits, two, free := confirmed(t, h, writes("a y")), confirmed(t, h, writes("b z", "a z")), confirmed(t, h, writes("c z"))
	behind := confirmed(t, h, writes("b y"))
	if !slices.Equal(m.ended, []string{"c z"}) {
		t.Fatalf("applied %q", m.ended)
	}
	for _, id := range []string{stalled, waits, two, behind} {
		if s := stateOfChange(t, h, id); s != "applying" {
			t.Errorf("%s is %s", id, s)
		}
	}
	// Each says which one it waits for and what the user can do about that: in the
	// reply to whoever confirms it, in the record and in the text of a tool.
	for id, want := range map[string]string{
		stalled: "",
		waits:   stalled + ", which failed to apply 7 times; 'nestbox changes show " + stalled + "' says why, and 'nestbox changes reject " + stalled + "' ends it",
		two:     stalled + ", which failed to apply 7 times; 'nestbox changes show " + stalled + "' says why, and 'nestbox changes reject " + stalled + "' ends it",
		behind:  two + ", which waits for " + stalled + ", which failed to apply 7 times; 'nestbox changes show " + stalled + "' says why, and 'nestbox changes reject " + stalled + "' ends it",
	} {
		var st change.StateReply
		h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: id}), &st)
		var rec change.RecordReply
		h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpShow, change.IDArgs{ID: id}), &rec)
		if want == "" {
			if st.WaitsFor != "" || rec.WaitsFor != "" || rec.Reason != "the file cannot be written" || st.Stuck {
				t.Errorf("the stalled one: %+v", rec)
			}
			continue
		}
		if st.Outcome != id+" waits for "+want+"." || rec.Reason != "waits for "+want || !strings.HasPrefix(want, rec.WaitsFor+", ") || st.WaitsFor != rec.WaitsFor {
			t.Errorf("%s says %q, its record %q for %q", id, st.Outcome, rec.Reason, rec.WaitsFor)
		}
		if !st.Stuck {
			t.Errorf("%s does not say that only the user ends what it waits for", id)
		}
		// A rejection does not end it, and says so.
		var text string
		h.Decode(h.Tool("entry", "cse_1", coredecl.ToolReject, change.IDArgs{ID: id}), &text)
		if want := id + " was not rejected, since it is confirmed; it waits for " + want + "."; strings.TrimSpace(text) != want {
			t.Errorf("rejected: %q, want %q", text, want)
		}
	}
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpReject, change.IDArgs{ID: stalled}), &st)
	if !st.Stopped || stateOfChange(t, h, stalled) != "rejected" {
		t.Errorf("rejected: %+v", st)
	}
	if want := []string{"c z", "a y", "b z, a z", "b y"}; !slices.Equal(m.ended, want) {
		t.Errorf("applied %q, want %q", m.ended, want)
	}
	h.Advance(time.Hour)
	if stateOfChange(t, h, stalled) != "rejected" || len(m.ended) != 4 || stateOfChange(t, h, free) != "applied" {
		t.Errorf("tried again: %q", m.ended)
	}
}

func TestAFailedChangeIsTriedAgainBeforeWhatWaitsBehindIt(t *testing.T) {
	m := newLeaves()
	m.broken["a"] = true
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	confirmed(t, h, writes("a x"))
	m.broken["a"] = false
	confirmed(t, h, writes("a y"))
	if len(m.ended) != 0 {
		t.Fatalf("applied %q", m.ended)
	}
	h.Advance(31 * time.Second)
	if !slices.Equal(m.ended, []string{"a x", "a y"}) {
		t.Errorf("applied %q", m.ended)
	}
}

func TestAChangeThatOnlyWaitsKeepsNobodyFromItsFile(t *testing.T) {
	m := newLeaves()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	confirmed(t, h, leaf{Writes: []string{"a x"}, Rest: true})
	confirmed(t, h, writes("a y"))
	same := confirmed(t, h, writes("a x", "b x"))
	confirmed(t, h, writes("b y"))
	if !slices.Equal(m.ended, []string{"a y", "b y"}) || stateOfChange(t, h, same) != "applying" {
		t.Fatalf("applied %q", m.ended)
	}
	m.rested("a x")
	h.Settle()
	if want := []string{"a y", "b y", "a x", "a x, b x"}; !slices.Equal(m.ended, want) {
		t.Errorf("applied %q, want %q", m.ended, want)
	}
}

// The parts of a change that make changes of their own, as a hand edit that adds a
// folder, are carried out while it is applied and not behind it.
func TestAPartOfAChangeDoesNotWaitForIt(t *testing.T) {
	m := newLeaves()
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	confirmed(t, h, leaf{Writes: []string{"a"}, Part: "a x"})
	if !slices.Equal(m.ended, []string{"a x", "a"}) {
		t.Errorf("applied %q", m.ended)
	}
}

// A warden that ends between the yes and the writing: the next one goes on, in the
// order of the yeses, and a pending one still waits.
func TestTheNextWardenAppliesWhatWasConfirmedInItsOrder(t *testing.T) {
	m := newLeaves()
	m.broken["a"] = true
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	// Asked for in the other order than answered.
	later := propose(t, h, writes("a y"))
	h.Clock.Advance(time.Second)
	first := confirmed(t, h, writes("a x"))
	h.Clock.Advance(time.Second)
	h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: later.ID})
	second := later.ID
	open := propose(t, h, writes("a z"))
	m.broken["a"] = false
	h.Restart()
	h.Settle()
	if !slices.Equal(m.ended, []string{"a x", "a y"}) {
		t.Errorf("applied %q", m.ended)
	}
	if a, b, c := stateOfChange(t, h, first), stateOfChange(t, h, second), stateOfChange(t, h, open.ID); a != "applied" || b != "applied" || c != "pending" {
		t.Errorf("%s, %s, %s", a, b, c)
	}
	// What it writes was kept with it: a newer one replaces it still.
	if p := propose(t, h, writes("a z")); !strings.Contains(p.Statement, "This replaces "+open.ID+".") {
		t.Errorf("%q", p.Statement)
	}
}

// What a module changes in its own start, as a hand edit found then, is in force for
// the modules after it, unless a change of the warden before holds its file.
func TestAChangeMadeInAStartIsAppliedThereUnlessAnEarlierOneHoldsItsFile(t *testing.T) {
	m := newLeaves()
	m.broken["a"] = true
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	confirmed(t, h, writes("a x"))
	m.broken["a"], m.atStart = false, []string{"a y", "b y"}
	h.Restart()
	if !slices.Equal(m.early, []string{"b y"}) || !slices.Equal(m.ended, []string{"b y", "a x", "a y"}) {
		t.Errorf("in the start %q, in all %q", m.early, m.ended)
	}
}

func TestAFieldIsRefusedFromWhomItIsNotFor(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true}, newLeaves())
	session := func(kind, content string) api.Response {
		return h.Tool("entry", "c1", coredecl.ToolPropose, change.ProposeArgs{Kind: kind, Content: json.RawMessage(content)})
	}
	for name, c := range map[string]struct {
		r    api.Response
		says string // "" when it is taken
	}{
		"no such field":                      {session("leaf", `{"writes":["a"],"leaf":1}`), `A change of kind leaf has no field "leaf"; its fields are writes, rest, part.`},
		"nestbox's own, by a session":        {session("leaf", `{"writes":["a"],"own":"x"}`), `has no field "own"`},
		"nestbox's own, by a command":        {h.Call(coretest.Terminal(), true, "leaf", leaf{Writes: []string{"a"}, Own: "x"}), `has no field "own"`},
		"a command's, by a session":          {session("leaf", `{"writes":["a"],"MENU":"x"}`), `has no field "MENU"`},
		"a command's":                        {h.Call(coretest.Terminal(), true, "leaf", leaf{Writes: []string{"a"}, Menu: "x"}), ""},
		"a command's, by the tool's request": {h.Call(coretest.Terminal(), true, coredecl.OpPropose, change.ProposeArgs{Kind: "leaf", Content: json.RawMessage(`{"writes":["a"],"menu":"x"}`)}), `has no field "menu"`},
		"a kind that is not there yet":       {session("run", `{}`), "A change of kind run is reserved and cannot be set yet."},
		"no kind":                            {session("twig", `{}`), `nestbox has no change kind "twig".`},
	} {
		if (c.says == "") != c.r.OK || !c.r.OK && (c.r.Error.Exit != api.ExitUsage || !strings.Contains(c.r.Error.Message, c.says)) {
			t.Errorf("%s: %+v", name, c.r)
		}
	}
}

// A change that failed once and waits for its folder since is not being tried again.
func TestWhatWaitsForAChangeThatRestsSaysNothingOfItsFormerFailure(t *testing.T) {
	m := newLeaves()
	m.broken["a"] = true
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	first := confirmed(t, h, leaf{Writes: []string{"a x"}, Rest: true})
	m.broken["a"] = false
	h.Advance(31 * time.Second)
	second := confirmed(t, h, writes("a x"))
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), true, coredecl.OpStatus, change.IDArgs{ID: second}), &st)
	if st.WaitsFor != first || st.Reason != "waits for "+first+", which is being applied" || st.Stuck {
		t.Errorf("%+v", st)
	}
}
