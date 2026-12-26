package claudever

import (
	"strings"
	"testing"

	"nestbox/internal/core"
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
