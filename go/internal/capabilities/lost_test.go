package capabilities

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
)

func (e *env) use(v string) {
	e.T.Helper()
	e.w.c.Publish(facts.SetClaudeInUse(v))
	e.Settle()
}

func (e *env) see(v, capability string, there bool) {
	e.T.Helper()
	core.SeeCapability(e.w.c, core.CapabilitySeen{Version: v, Capability: capability, Folder: "web", There: there})
	e.Settle()
}

// checked is a verification of the version that finds everything but what lacks names.
func (e *env) checked(v string, lacks ...string) {
	e.T.Helper()
	var found []claudecheck.Finding
	for _, c := range claudecheck.OfExecutable() {
		f := claudecheck.Finding{Capability: c.Name, Result: claudecheck.Yes, By: c.Found}
		if slices.Contains(lacks, c.Name) || c.Awaited {
			f.Result = claudecheck.No
		}
		if c.Name == "start_options" {
			f.Detail = claudecheck.ServiceOptions
		}
		found = append(found, f)
	}
	e.w.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: v, Found: found})
	e.Settle()
}

func (e *env) missing() []string {
	e.T.Helper()
	rows, ok := e.w.c.Status().Host["claude_code.missing"].Value.([]missingRow)
	if !ok {
		e.T.Fatalf("the status has %v", e.w.c.Status().Host["claude_code.missing"])
	}
	out := []string{}
	for _, r := range rows {
		if r.What == "" || r.Instead == "" {
			e.T.Errorf("%+v", r)
		}
		out = append(out, r.Capability)
	}
	return out
}

func (e *env) want(told int, missing ...string) {
	e.T.Helper()
	if got := e.lost(); len(got) != told {
		e.T.Errorf("told %q, want %d", got, told)
	}
	if got := e.missing(); !slices.Equal(got, append([]string{}, missing...)) {
		e.T.Errorf("the status lists %q, want %q", got, missing)
	}
}

const endLost = "Claude Code " + newV + " no longer gives the time by which your login ends, so the day that Claude Code's text gives is used, " +
	"and without that nobody reminds you; claude auth status shows the login."

// An optional thing that the version before had is told once when a version without
// it comes into use, not before, not again after a restart, a way back and a repair;
// the status lists it as long as such a version is in use.
func TestWhatANewVersionNoLongerHasIsToldOnceItIsInUse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.checked(oldV)
	e.use(oldV)
	e.want(0)
	e.checked(newV, "login_end")
	e.want(0)
	e.use(newV)
	e.want(1, "login_end")
	if got := e.lost(); got[0] != endLost {
		t.Errorf("told %q", got)
	}
	e.Restart()
	e.use(newV)
	e.want(1, "login_end")
	e.use(oldV)
	e.want(1)
	e.use(newV)
	e.want(1, "login_end")
	e.w.repaired = func() {}
	e.w.c.Notify(core.NotifyClaudeRepaired, newV)
	e.Settle()
	e.Restart()
	e.checked(newV, "login_end")
	e.use(newV)
	e.want(1, "login_end")
}

// The version before is remembered over a restart of the warden, and where the one
// in between lacked it too the next one is not told as having lost it.
func TestOnlyTheVersionAfterOneThatHadItLostIt(t *testing.T) {
	t.Parallel()
	const third = "2.1.352"
	e := newEnv(t, nil, usable(oldV), usable(newV), usable(third))
	e.checked(oldV)
	e.use(oldV)
	e.Restart()
	e.checked(newV, "trust_query")
	e.checked(third, "trust_query")
	e.use(newV)
	e.want(1, "trust_query")
	e.use(third)
	e.want(1, "trust_query")
}

// A thing that was never there on this host is listed and no event; one that no
// version of Claude Code has yet is not even listed, until one had it.
func TestWhatNoVersionHadIsNotLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.checked(oldV, "account_stop")
	e.use(oldV)
	e.want(0, "account_stop")
	e.see(oldV, "own_service", true)
	e.checked(newV)
	e.use(newV)
	e.want(1, "own_service")
	e.tell(usable(newV)) // the one that had it is gone
	e.Restart()
	e.use(newV)
	e.want(1, "own_service")
}

// What nothing told, or what an answer could not tell, is neither lost nor listed.
func TestWhatIsNotKnownIsNotLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	e.use(oldV)
	var found []claudecheck.Finding
	for i, c := range claudecheck.OfExecutable() {
		f := claudecheck.Finding{Capability: c.Name, Result: claudecheck.Unknown}
		if i%2 == 0 {
			f.By = c.Found
		}
		found = append(found, f)
	}
	e.w.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: newV, Found: found})
	e.Settle()
	e.use(newV)
	e.want(0)
	e.use("2.1.399") // a version nobody checked
	e.want(0)
	e.see("2.1.399", "status_lines", false)
	e.see("", "status_lines", false)
	e.want(0)
}

// What a service shows at work: that it is missing is told at once of the version in
// use, of a new one once it is in use, and once however many folders show it. What
// a version had once it has.
func TestWhatAServiceShowsAtWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.checked(oldV)
	e.checked(newV)
	e.use(oldV)
	e.see(oldV, "status_lines", true)
	e.see(oldV, "status_lines", false)
	e.want(0)
	e.see(newV, "status_lines", false)
	e.want(0)
	e.use(newV)
	e.want(1, "status_lines")
	e.see(newV, "status_lines", false)
	e.see(newV, "debug_log", false)
	e.want(2, "status_lines", "debug_log")
	if r := e.rows(newV)["debug_log"]; r.result != "no" || r.by != string(decl.FoundByTrial) || r.at != e.Clock.Now().UnixMilli() {
		t.Errorf("the row: %+v", r)
	}
	e.see(newV, "debug_log", true)
	e.want(2, "status_lines")
	e.Restart()
	e.use(newV)
	e.want(2, "status_lines")
	if got := e.lost(); !slices.ContainsFunc(got, func(s string) bool {
		return strings.Contains(s, "whether a folder is online is read from its debug log.")
	}) {
		t.Errorf("told %q", got)
	}
}

// Where the version before was without it too, the next one is not told as having lost
// what its services do not show; the first one is, since until then it counted as there.
func TestWhatEveryVersionIsWithoutIsToldOnce(t *testing.T) {
	t.Parallel()
	const third = "2.1.352"
	e := newEnv(t, nil, usable(oldV), usable(newV), usable(third))
	for _, v := range []string{oldV, newV, third} {
		e.checked(v)
	}
	for _, v := range []string{oldV, newV, third} {
		e.use(v)
		e.see(v, "hook_lines", false)
		e.want(1, "hook_lines")
		e.Restart()
	}
}

// The look that the module makes itself at a version in use tells too.
func TestALookOfItsOwnTells(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	e.use(oldV)
	plant(t, e.Layout, newV, claudetext.KeepEnvironment) // without the consent
	e.use(newV)
	e.tell(usable(oldV), usable(newV))
	if got := e.lost(); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "a way to agree to Remote Control beforehand") }) {
		t.Errorf("told %q", got)
	}
}

// A use that shows what is known already is not even sent.
func TestAUseThatShowsNothingNewCostsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	e.checked(oldV)
	sent := 0
	e.w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(any) { sent++ }))
	for range 3 {
		e.see(oldV, "hook_lines", true)
		e.see(oldV, "login_end", true)
	}
	if sent != 1 {
		t.Errorf("sent %d times", sent)
	}
}

// A capability that the settings need and the version in use lacks is listed too.
func TestARequiredOneIsListed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(newV))
	e.checked(newV)
	e.needs = []claudecheck.Need{option("--gone", "a")}
	e.use(newV)
	e.want(1, "start_options")
}

// One that waits for its first use is not looked for in the executable.
func TestWhatAUseTellsIsNotLookedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV))
	n := e.asked(oldV)
	e.Clock.Advance(2 * lookAgain)
	if r, known := e.capability(oldV, "status_lines"); r != claudecheck.Unknown || !known {
		t.Errorf("%s, known: %v", r, known)
	}
	e.Settle()
	if e.asked(oldV) != n {
		t.Error("the executable was asked")
	}
}

// A way back to a lower version tells of nothing that the later one brought, and
// what it brought still counts once a version after both is without it.
func TestAWayBackToALowerVersionLosesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(oldV), usable(newV))
	e.checked(newV)
	e.use(newV)
	e.checked(oldV, "login_end")
	e.use(oldV)
	e.want(0, "login_end")
	const later = "9.9.9"
	e.checked(later, "login_end")
	e.use(later)
	e.want(1, "login_end")
}

// A version that stays in use without something that the services need, since there is no
// other to go back to, is told as lacking it, and the status lists it.
func TestWhatTheVersionInUseHasToHaveAndLacksIsShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(newV))
	e.checked(newV)
	e.use(newV)
	e.want(0)
	core.SeeCapability(e.w.c, core.CapabilitySeen{Version: newV, Capability: "service_plugin", Folder: "a"})
	e.Settle()
	e.want(1, "service_plugin")
	if got := e.lost(); got[0] != "Claude Code "+newV+" no longer gives nestbox's plugin in its sessions, so nestbox does not see when a session works, and its tools are missing there." {
		t.Errorf("told %q", got)
	}
}

// It counts where it was seen with that version before, as with another nestbox's plugin.
func TestWhatAVersionNoLongerDoesIsShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil, usable(newV))
	e.checked(newV)
	e.use(newV)
	see := func(there, noLonger bool) {
		core.SeeCapability(e.w.c, core.CapabilitySeen{Version: newV, Capability: "service_plugin", Folder: "a", There: there, NoLonger: noLonger})
		e.Settle()
	}
	see(true, false)
	see(false, false)
	e.want(0)
	see(false, true)
	e.want(1, "service_plugin")
	see(true, false)
	e.want(1)
}
