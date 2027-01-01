package claude

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/items"
)

// hearer records what the module tells of the versions.
type hearer struct {
	lists   [][]core.ClaudeVersion
	checked []core.ClaudeChecked
	// asked says, when what was found is told, whether a folder has the version
	// already; late, that it once did.
	asked    func() bool
	late     bool
	repaired []string
	// open says that another version could be taken when m told of one.
	m    *Part
	open bool
}

func (*hearer) Name() string       { return "hearer" }
func (*hearer) Declare(*decl.Decl) {}
func (h *hearer) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifyClaudeVersions, core.Observe, func(d any) { h.lists = append(h.lists, d.([]core.ClaudeVersion)) }))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Observe, func(d any) {
		h.checked = append(h.checked, d.(core.ClaudeChecked))
		h.late = h.late || h.asked != nil && h.asked()
		if h.m != nil && !h.m.taking.Load() {
			h.open = true
		}
	}))
	c.On(core.OnNotify(core.NotifyClaudeRepaired, core.Observe, func(d any) { h.repaired = append(h.repaired, d.(string)) }))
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
		for v, state := range map[string]string{"2.1.330": items.Verified, "2.1.345": "bad", "2.1.346": "bad", "2.1.347": "held", "2.1.348": "held", "2.1.349": "downloading"} {
			w.rows = append(w.rows, `('`+v+`', '`+state+`', '', '', 0, 0)`)
		}
	}})
	want := []core.ClaudeVersion{{Version: "2.1.330"}, {Version: "2.1.346"}, {Version: "2.1.348", Usable: true}, {Version: oldV, Usable: true}}
	if got := h.last(t); len(h.lists) != 1 || !slices.Equal(got, want) {
		t.Errorf("told %d times, %+v", len(h.lists), got)
	}
}

// What the verification found of what a service needs is told once, before any
// folder is given the version, and that its program file lacks a text decides
// nothing: it is used as any other.
func TestWhatAVersionCanDoIsToldAndDecidesNothing(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h})
	h.m = e.m
	h.asked = func() bool {
		return e.exeOf("a") == e.Layout.ClaudeExe(newV) || e.exeOf("b") == e.Layout.ClaudeExe(newV)
	}
	e.publish(newV)
	e.updateNow()
	if len(h.checked) != 1 || h.checked[0].Version != newV || len(h.checked[0].Found) != len(claudecheck.Needed()) || h.late || h.open {
		t.Fatalf("told %+v, after a switch: %v, with the way open for another: %v", h.checked, h.late, h.open)
	}
	for _, f := range h.checked[0].Found {
		if f.Capability == "keep_environment" && f.Result != claudecheck.No {
			t.Errorf("the program file without the text: %+v", f)
		}
	}
	if !slices.Contains(h.last(t), core.ClaudeVersion{Version: newV, Usable: true}) {
		t.Errorf("the new version is not among those there: %+v", h.last(t))
	}
	e.Advance(2 * api.OnlineWait)
	if s := e.versionState(newV); s != items.InUse || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
		t.Errorf("the version is %s, and a runs %s", s, e.exeOf("a"))
	}
}

// A held version that was tried again and not taken is no longer there, whether
// its content was wrong, for which it is refused, or its download failed, which leaves
// it held.
func TestAVersionThatIsNotTakenIsToldOfAsGone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		release func(*env)
		state   string
	}{
		"wrong content":     {func(e *env) { e.site.Set("/"+newV+"/"+platform+"/claude", []byte("something else")) }, items.Refused},
		"no such a release": {func(e *env) { e.site.Set("/"+newV+"/manifest.json", nil) }, items.Held},
	} {
		h := &hearer{}
		e := newEnv(t, setup{after: h, before: func(l layout.Layout) { plant(t, l, newV, content(newV)) },
			world: func(w *world) { w.rows = append(w.rows, `('`+newV+`', 'held', 'limited', '', 0, 0)`) }})
		if !slices.Contains(h.last(t), core.ClaudeVersion{Version: newV, Usable: true}) {
			t.Fatalf("%s: before: %+v", name, h.last(t))
		}
		e.publish(newV)
		c.release(e)
		if err := os.RemoveAll(filepath.Dir(e.Layout.ClaudeExe(newV))); err != nil {
			t.Fatal(err)
		}
		e.updateNow()
		if got := h.last(t); e.versionState(newV) != c.state || !slices.Equal(got, []core.ClaudeVersion{{Version: oldV, Usable: true}}) {
			t.Errorf("%s: the version is %q, told %+v", name, e.versionState(newV), got)
		}
	}
}

func TestTheVersionInstallVerifiedIsToldOf(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h, world: func(w *world) { w.noInst = true }})
	if got := h.last(t); len(got) != 0 {
		t.Fatalf("before: %+v", got)
	}
	e.w.noInst = false
	if err := e.w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow, `{"version":"`+oldV+`","channel":"latest"}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.Advance(installLookInterval)
	if got := h.last(t); !slices.Equal(got, []core.ClaudeVersion{{Version: oldV, Usable: true}}) {
		t.Errorf("after: %+v", got)
	}
}

// What was found out of a damaged program file does not count once it is put
// right, so the repair is told.
func TestARepairIsToldOf(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h})
	if err := os.Chmod(e.Layout.ClaudeExe(oldV), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Advance(executableCheckInterval)
	if !slices.Equal(h.repaired, []string{oldV}) {
		t.Errorf("told of the repair of %q", h.repaired)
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
	if len(h.checked) != 0 || e.versionState(newV) != items.Refused {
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

// One that no step repaired and that other hands put right is told of too.
func TestAVersionPutRightByOtherHandsIsToldOf(t *testing.T) {
	t.Parallel()
	h := &hearer{}
	e := newEnv(t, setup{after: h})
	for _, p := range []string{e.Layout.ClaudeExe(oldV), e.Layout.ClaudeLink(oldV)} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	e.Advance(executableCheckInterval)
	if len(h.repaired) != 0 || len(e.EventsOf("claude_unavailable")) != 1 {
		t.Fatalf("told of %q, %+v", h.repaired, e.EventsOf("claude_unavailable"))
	}
	plant(t, e.Layout, oldV, content(oldV))
	e.Advance(executableCheckInterval)
	if !slices.Equal(h.repaired, []string{oldV}) {
		t.Errorf("told of the repair of %q", h.repaired)
	}
}
