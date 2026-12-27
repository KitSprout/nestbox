package claudever

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudever/rollout"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
)

// wanted asks for a version of at least minimum and gives what it was told.
func (e *env) wanted(minimum string) *[]string {
	e.T.Helper()
	told := &[]string{}
	e.w.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{Minimum: minimum, Done: func(why string) { *told = append(*told, why) }})
	e.Settle()
	return told
}

func onlyTold(t *testing.T, what string, told *[]string, want string) {
	t.Helper()
	if len(*told) != 1 || !strings.Contains((*told)[0], want) || want == "" && (*told)[0] != "" {
		t.Errorf("%s: told %q, want one with %q", what, *told, want)
	}
}

func TestAWantedVersionIsTakenAtOnceAndToldOnceServicesStartWithIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	if v := e.w.c.Facts().ClaudeInUse(); v != oldV {
		t.Fatalf("in use %q", v)
	}
	onlyTold(t, "the version in use will do", e.wanted(oldV), "")

	e.publish(newV)
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.setBusy(f, true)
	}
	told := e.wanted(newV)
	if len(*told) != 0 {
		t.Fatalf("told %q before the version ran", *told)
	}
	e.Signal("a", "c1", "SessionStart", nil) // the first folder's session shows that it runs well
	onlyTold(t, "with every folder at work", told, "")
	if v := e.w.c.Facts().ClaudeInUse(); v != newV {
		t.Errorf("in use %q", v)
	}
}

func TestAWantedVersionThatCannotBeTakenIsToldWithTheReason(t *testing.T) {
	t.Parallel()
	off := func(w *world) { w.update = "claude = \"off\"\n" }
	none := newEnv(t, setup{world: off})
	none.publish(newV)
	told := none.wanted("2.1.400")
	none.Signal("a", "c1", "SessionStart", nil)
	onlyTold(t, "the channel has none so new", told, "2.1.331")

	away := newEnv(t, setup{world: off})
	away.site.Close()
	onlyTold(t, "the site is not reached", away.wanted(newV), "could not be looked up")

	fails := newEnv(t, setup{world: func(w *world) { off(w); w.bad[newV] = "down" }})
	fails.publish(newV)
	told = fails.wanted(newV)
	fails.Advance(onlineWait * 2)
	onlyTold(t, "it does not run here", told, "did not work")
	if v := fails.w.c.Facts().ClaudeInUse(); v != oldV {
		t.Errorf("in use %q", v)
	}
}

// ask is wanted with every call it makes, in order.
func (e *env) ask(minimum string) *[]string {
	e.T.Helper()
	got := &[]string{}
	e.w.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{Minimum: minimum, Begin: func() {
		if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
			e.T.Error("a service was switched before it was told")
		}
		*got = append(*got, "begin")
	}, Done: func(why string) { *got = append(*got, "done "+why) }})
	e.Settle()
	return got
}

func TestTheOneWhoWantsAVersionIsToldBeforeTheFirstServiceIsSwitched(t *testing.T) {
	t.Parallel()
	off := func(w *world) { w.update = "claude = \"off\"\n" }
	e := newEnv(t, setup{world: off})
	e.publish(newV)
	got := e.ask(newV)
	e.Signal("a", "c1", "SessionStart", nil)
	e.Signal("b", "c2", "SessionStart", nil)
	if !slices.Equal(*got, []string{"begin", "done "}) {
		t.Errorf("%q", *got)
	}

	none := newEnv(t, setup{world: off})
	none.publish(oldV)
	if got := none.ask("2.1.400"); len(*got) != 1 || !strings.HasPrefix((*got)[0], "done the newest") {
		t.Errorf("with none to switch to: %q", *got)
	}
}

func TestAVersionNoFolderCanTryIsToldAsThat(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.publish(newV)
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Services().Hold(f, "login_invalid")
	}
	e.Settle()
	got := e.ask(newV)
	if !slices.Equal(*got, []string{"done no folder can try " + newV + " now, since every one is held (login_invalid)"}) {
		t.Fatalf("%q", *got)
	}

	// Held while it is tried.
	e = newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.publish(newV)
	got = e.ask(newV)
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Services().Hold(f, "login_invalid")
	}
	e.Settle()
	e.Advance(2 * onlineWait)
	if len(*got) != 2 || !strings.Contains((*got)[1], "held (login_invalid)") {
		t.Errorf("held while it is tried: %q", *got)
	}

	// Held after the first folder has passed: the rest would wait for the end
	// of the hold, however long that takes.
	e = newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.publish(newV)
	got = e.ask(newV)
	e.w.bad[newV] = "down" // the next folder does not come online by itself
	for _, f := range []string{"b", core.EntryFolder} {
		e.w.c.Publish(facts.SetOnline(f, facts.Verdict{State: "down", Reason: "stopped"}))
	}
	e.Signal("a", "c1", "SessionStart", nil)
	moving := e.m.ro.Moving
	if len(*got) != 1 || e.m.ro.Stage != rollout.Rolling || moving == "" {
		t.Fatalf("%q, %+v", *got, e.m.ro)
	}
	e.w.c.Services().Hold(moving, "login_invalid")
	e.Settle()
	e.Advance(2 * onlineWait)
	if want := "done " + newV + " cannot be tried now, since " + moving + " is held (login_invalid)"; len(*got) != 2 || (*got)[1] != want {
		t.Errorf("held after the first has passed: %q, want %q", *got, want)
	}
}

func TestAVersionNoLongerWantedHurriesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) {
		w.update, w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = "claude = \"off\"\n", true, true, true
	}})
	e.publish(newV)
	e.updateNow() // the user's own: it waits for idle
	if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatal("a busy folder was switched")
	}
	e.w.c.Publish(facts.SetRestartBlock("backup", true)) // so that nothing is switched at once
	got := e.ask(newV)
	e.w.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{})
	e.Settle()
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if len(*got) != 0 || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Errorf("%q, a runs %s", *got, e.exeOf("a"))
	}
}

// The rollout of an earlier version, waiting for idle, is not waited for
// either.
func TestARolloutInTheWayOfAWantedVersionIsHurriedToo(t *testing.T) {
	t.Parallel()
	const later = "2.1.400"
	e := newEnv(t, setup{world: func(w *world) {
		w.update, w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = "claude = \"off\"\n", true, true, true
	}})
	e.publish(newV)
	e.updateNow()
	e.publish(later)
	got := e.ask(later)
	for i := range 8 {
		for _, f := range []string{"a", "b", core.EntryFolder} {
			e.Signal(f, fmt.Sprintf("c%d-%s", i, f), "SessionStart", nil)
			e.Settle()
		}
	}
	if v := e.w.c.Facts().ClaudeInUse(); v != later || !slices.Equal(*got, []string{"begin", "done "}) {
		t.Errorf("in use %s, %q", v, *got)
	}

	// None so new on the channel: the earlier one is left to wait.
	e = newEnv(t, setup{world: func(w *world) {
		w.update, w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = "claude = \"off\"\n", true, true, true
	}})
	e.publish(newV)
	e.updateNow()
	if got := e.ask(later); len(*got) != 1 || !strings.Contains((*got)[0], "is "+newV) || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Errorf("%q, a runs %s", *got, e.exeOf("a"))
	}
}
