package claude

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/download"
	"nestbox/internal/ipc"
	"nestbox/internal/versions/claude/rollout"
)

// wanted asks for a version of at least minimum and gives what it was told.
func (e *env) wanted(minimum string) *[]string {
	e.T.Helper()
	told := &[]string{}
	e.m.Want(minimum, nil, func() {}, func(why string) { *told = append(*told, why) })
	e.Settle()
	return told
}

// offline has nothing answer where the release site was: a port that nothing
// listens on, since that of a closed site may be given to another test's.
func (e *env) offline() {
	e.T.Helper()
	cfg := e.site.Config(e.T, e.Layout, platform, e.Clock, e.m.c.Log())
	cfg.BaseURL = "http://127.0.0.1:1"
	d, err := download.New(cfg)
	if err != nil {
		e.T.Fatal(err)
	}
	e.m.dist = d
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
	onlyTold(t, "the channel has none so new", told, "2.1.351")

	away := newEnv(t, setup{world: off})
	away.offline()
	onlyTold(t, "the site is not reached", away.wanted(newV), "could not be looked up")

	fails := newEnv(t, setup{world: func(w *world) { off(w); w.bad[newV] = "down" }})
	fails.publish(newV)
	told = fails.wanted(newV)
	fails.Advance(api.OnlineWait * 2)
	onlyTold(t, "it does not run here", told, "did not work")
	if v := fails.w.c.Facts().ClaudeInUse(); v != oldV {
		t.Errorf("in use %q", v)
	}
}

// ask is wanted with every call it makes, in order.
func (e *env) ask(minimum string) *[]string {
	e.T.Helper()
	got := &[]string{}
	e.m.Want(minimum, nil, func() {
		if e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
			e.T.Error("a service was switched before it was told")
		}
		*got = append(*got, "begin")
	}, func(why string) { *got = append(*got, "done "+why) })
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
		e.w.c.Services().Hold(ipc.Folder(f), "login_invalid")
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
	if why := e.m.Stuck(); why != "" {
		t.Errorf("before anything is held: %q", why)
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Services().Hold(ipc.Folder(f), "login_invalid")
	}
	e.Settle()
	e.Advance(2 * api.OnlineWait)
	if len(*got) != 2 || !strings.Contains((*got)[1], "held (login_invalid)") || !strings.Contains(e.m.Stuck(), "held (login_invalid)") {
		t.Errorf("held while it is tried: %q", *got)
	}
}

// Past the first folder a switched one that is held is not judged and not passed
// over until its hold ends, however long that takes: the request ends with the
// reason. The rollout goes on by itself then.
func TestAFolderHeldAfterTheFirstOnePassedEndsTheRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.publish(newV)
	got := e.ask(newV)
	e.w.bad[newV] = "starting" // the next one is not online, and does not come online
	e.w.says("b", facts.Verdict{State: "starting"})
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if len(*got) != 1 || e.m.ro.Moving != "b" {
		t.Fatalf("%q, %+v", *got, e.m.ro)
	}
	e.w.c.Services().Hold(ipc.Folder("b"), "login_invalid")
	e.Settle()
	e.Advance(3 * api.OnlineWait)
	if want := []string{"begin", "done " + newV + " cannot be tried now, since b is held (login_invalid)"}; !slices.Equal(*got, want) {
		t.Fatalf("%q, want %q", *got, want)
	}
	if e.m.ro.Over() || e.m.ro.Moving != "b" {
		t.Errorf("the rollout does not wait for the hold: %+v", e.m.ro)
	}
	delete(e.w.bad, newV)
	e.w.says("b", facts.Verdict{State: "online"})
	e.w.c.Services().Release(ipc.Folder("b"), "login_invalid")
	e.Settle()
	e.Advance(api.OnlineWait)
	if v := e.w.c.Facts().ClaudeInUse(); v != newV || len(*got) != 2 {
		t.Errorf("after the hold: in use %s, %q, %+v", v, *got, e.m.ro)
	}
}

// A version that failed goes back once each folder is idle, which can take days:
// the request ends as soon as it has failed, that of a lower version that stood
// in the way too. The return goes on by itself.
//
//gate:slow several whole wardens, each through a trial of a version, beside the other tests of the package
func TestARequestDoesNotWaitForTheReturnOfAVersionThatFailed(t *testing.T) {
	t.Parallel()
	const later = "2.1.400"
	for name, c := range map[string]struct {
		wanted, want string
		first        bool // the lower version is being tried when the request comes
	}{
		"the version wanted": {newV, newV + " did not work here", false},
		"one in the way":     {later, newV + " did not work here, and " + later + " is not tried before every service is back from it", true},
	} {
		e := newEnv(t, setup{world: func(w *world) { w.update, w.bad[newV] = "claude = \"off\"\n", "down" }})
		e.publish(newV)
		if c.first {
			e.updateNow()
			e.publish(later)
		}
		told := e.wanted(c.wanted)
		e.w.setBusy("a", true)
		e.Advance(48 * time.Hour)
		if !slices.Equal(*told, []string{c.want}) {
			t.Errorf("%s: told %q, want %q; %+v", name, *told, c.want, e.m.ro)
		}
		if e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%s: a was interrupted for the return", name)
		}
		e.w.setBusy("a", false)
		e.Settle()
		if e.exeOf("a") != e.Layout.ClaudeExe(oldV) || !e.m.ro.Over() {
			t.Errorf("%s: a runs %s, %+v", name, e.exeOf("a"), e.m.ro)
		}
	}
}

// While the network is down no version is judged. The request ends once that has
// lasted as long as a service has to come online; the version is taken when the
// network is back.
//
//gate:slow a whole warden runs through two days, beside the other tests of the package
func TestARequestDoesNotWaitForTheNetwork(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.update = "claude = \"off\"\n" }})
	e.publish(newV)
	e.w.bad[newV] = "starting"
	told := e.wanted(newV)
	network := func(v facts.Verdict) {
		for _, f := range []string{"a", "b", core.EntryFolder} {
			e.w.says(f, v)
		}
		e.Settle()
	}
	down, up := facts.Verdict{State: "down", Reason: rollout.ReasonUnreachable}, facts.Verdict{State: "online"}
	network(down)
	e.Advance(api.OnlineWait / 2)
	network(up) // a short one does not count for the next
	network(facts.Verdict{State: "starting"})
	network(down)
	e.Advance(api.OnlineWait - time.Second)
	if len(*told) != 0 {
		t.Fatalf("told %q before its time", *told)
	}
	e.Advance(48 * time.Hour)
	if want := newV + " cannot be tried now, since nothing can be reached from this host"; !slices.Equal(*told, []string{want}) {
		t.Fatalf("told %q, want %q; %+v", *told, want, e.m.ro)
	}
	if e.m.ro.Over() || e.versionState(newV) == "bad" {
		t.Fatalf("the version was judged: %+v", e.m.ro)
	}
	delete(e.w.bad, newV)
	network(up)
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	if v := e.w.c.Facts().ClaudeInUse(); v != newV || len(*told) != 1 {
		t.Errorf("once it is back: in use %s, %+v", v, e.m.ro)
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
	e.w.jobs.Set("backup", true) // so that nothing is switched at once
	got := e.ask(newV)
	e.m.WantNone()
	e.Settle()
	e.w.jobs.Set("backup", false)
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

// Why a version cannot be tried for now is said of one that nobody wants for another
// program too, while it is so and no longer.
func TestWhyAVersionCannotBeTriedForNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if why := e.m.Stuck(); why != "" {
		t.Errorf("with none tried: %q", why)
	}
	e.publish(newV)
	e.w.bad[newV] = "starting"
	e.updateNow()
	if why := e.m.Stuck(); why != "" || e.m.ro.Over() {
		t.Fatalf("while it is tried: %q, %+v", why, e.m.ro)
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "down", Reason: rollout.ReasonUnreachable})
	}
	e.Settle()
	e.Advance(api.OnlineWait + time.Second)
	if want := newV + " cannot be tried now, since nothing can be reached from this host"; e.m.Stuck() != want {
		t.Errorf("with no network: %q", e.m.Stuck())
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "online"})
	}
	e.Settle()
	if why := e.m.Stuck(); why != "" {
		t.Errorf("once it is back: %q", why)
	}
}
