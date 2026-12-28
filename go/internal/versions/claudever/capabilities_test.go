package claudever

import (
	"os"
	"slices"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// hearer records what the module tells of the versions.
type hearer struct {
	lists   [][]core.ClaudeVersion
	checked []core.ClaudeChecked
}

func (*hearer) Name() string       { return "hearer" }
func (*hearer) Declare(*decl.Decl) {}
func (h *hearer) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifyClaudeVersions, core.Observe, func(d any) { h.lists = append(h.lists, d.([]core.ClaudeVersion)) }))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Observe, func(d any) { h.checked = append(h.checked, d.(core.ClaudeChecked)) }))
	return nil
}

func (h *hearer) last(t *testing.T) []core.ClaudeVersion {
	t.Helper()
	if len(h.lists) == 0 {
		t.Fatal("no list of the versions came")
	}
	return h.lists[len(h.lists)-1]
}

// The versions that are there are told at the start: a bad one is not to be
// used, nor is one below the minimum, and a row alone, without the executable,
// is no version of a bad or held one.
func TestTheVersionsThereAreToldAtTheStart(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	newEnv(t, setup{after: h, before: func(l layout.Layout) {
		for _, v := range []string{"2.1.330", "2.1.346", "2.1.348"} {
			plant(t, l, v, content(v))
		}
	}, world: func(w *world) {
		for v, state := range map[string]string{"2.1.330": "verified", "2.1.345": "bad", "2.1.346": "bad", "2.1.347": "held", "2.1.348": "held", "2.1.349": "downloading"} {
			w.rows = append(w.rows, `('`+v+`', '`+state+`', '', '', 0, 0)`)
		}
	}})
	want := []core.ClaudeVersion{{Version: "2.1.330"}, {Version: "2.1.346"}, {Version: "2.1.348", Usable: true}, {Version: oldV, Usable: true}}
	if got := h.last(t); len(h.lists) != 1 || !slices.Equal(got, want) {
		t.Errorf("told %d times, %+v", len(h.lists), got)
	}
}

// What a verified version can do is told once, before any service is switched
// to it, and a version that lacks everything that is not required is used as
// any other.
func TestWhatAVersionCanDoIsToldAndDecidesNothing(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h})
	e.publish(newV)
	e.updateNow()
	if len(h.checked) != 1 || h.checked[0].Version != newV || len(h.checked[0].Found) != len(claudecheck.Capabilities) {
		t.Fatalf("told %+v", h.checked)
	}
	for _, f := range h.checked[0].Found {
		if f.Capability == "keep_environment" && f.Result != claudecheck.No {
			t.Errorf("the program file without the text: %+v", f)
		}
	}
	e.Advance(2 * api.OnlineWait)
	if s := e.versionState(newV); s != "active" || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("the version is %s, and a runs %s", s, e.exeOf("a"))
	}
}

func TestNothingIsToldOfAVersionThatWasNotTaken(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h, claude: func(_ core.Core, exe string) (claudecli.Claude, error) {
		return coretest.NewFakeClaude("2.1.300"), nil // another version than the one asked for
	}})
	e.publish(newV)
	e.updateNow()
	if len(h.checked) != 0 || e.versionState(newV) != "bad" {
		t.Errorf("told %+v of a version that is %s", h.checked, e.versionState(newV))
	}
}

// A version that the sweep deleted is told of as gone.
func TestAVersionDeletedByTheSweepIsToldOf(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h, before: func(l layout.Layout) { plant(t, l, "2.1.340", content("2.1.340")) },
		world: func(w *world) { w.rows = append(w.rows, `('2.1.340', 'held', 'limited', '', 0, 0)`) }})
	if !slices.Contains(h.last(t), core.ClaudeVersion{Version: "2.1.340", Usable: true}) {
		t.Fatalf("before: %+v", h.last(t))
	}
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe("2.1.340")); err == nil {
		t.Fatal("the sweep left the version")
	}
	if got := h.last(t); !slices.Equal(got, []core.ClaudeVersion{{Version: oldV, Usable: true}}) {
		t.Errorf("after: %+v", got)
	}
}
