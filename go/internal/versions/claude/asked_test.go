package claude

import (
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// Who asked for a version stays with its rollout, over a restart of the warden, and
// then with the switch that came of it; one that came by itself names nobody.
func TestTheRolloutAndTheLastSwitchNameWhoAsked(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ask     func(*env)
		works   bool
		by      string
		outcome string
	}{
		"at a terminal":  {func(e *env) { e.updateNow() }, true, switchlog.AskedByTerminal, switchlog.OutcomeDone},
		"by itself":      {func(e *env) { e.m.check(false); e.Settle() }, true, "", switchlog.OutcomeDone},
		"and it fails":   {func(e *env) { e.updateNow() }, false, switchlog.AskedByTerminal, switchlog.OutcomeReturned},
		"while it is on": {func(e *env) { e.m.check(false); e.Settle(); e.updateNow() }, true, switchlog.AskedByTerminal, switchlog.OutcomeDone},
	} {
		e := newEnv(t, setup{world: func(w *world) {
			w.busy["b"] = true
			if !c.works {
				w.bad[newV] = "down"
			}
		}})
		e.publish(newV)
		c.ask(e)
		who := func(by *switchlog.Asker) string {
			if by == nil {
				return ""
			}
			return by.Type
		}
		if e.m.ro.Over() || who(e.m.ro.By) != c.by {
			t.Fatalf("%s: the rollout is %+v, asked for by %q", name, e.m.ro, who(e.m.ro.By))
		}
		e.Restart()
		if e.m.ro.Over() || who(e.m.ro.By) != c.by {
			t.Fatalf("%s, after a restart: the rollout is %+v, asked for by %q", name, e.m.ro, who(e.m.ro.By))
		}
		e.w.setBusy("b", false)
		for range 4 {
			for _, f := range []string{"a", "b"} {
				e.Signal(f, "c-"+f, decl.HookSessionStart, nil)
			}
			e.Advance(3 * time.Minute)
		}
		e.Restart()
		if l := e.m.last; !e.m.ro.Over() || l == nil || l.From != oldV || l.To != newV || l.Outcome != c.outcome || who(l.By) != c.by || (l.Code != "") == c.works || l.At.IsZero() {
			t.Errorf("%s: the last switch is %+v, asked for by %q", name, l, who(e.m.last.By))
		}
		last, told := e.m.Ended()
		if last == nil || last.To != newV {
			t.Fatalf("%s: to be told: %+v", name, last)
		}
		told()
		e.Restart()
		if last, _ := e.m.Ended(); last != nil || e.m.Versions().LastSwitch == nil {
			t.Errorf("%s: once more after a restart: %+v", name, last)
		}

	}
}

// A version found while another one is being switched to has a row as one that is
// not here, until it is taken or a newer one is found; nothing takes it for a
// version on the host.
func TestAVersionFoundDuringARolloutWaitsAsAvailable(t *testing.T) {
	t.Parallel()
	const nextV, lastV = "2.1.352", "2.1.353"
	e := newEnv(t, setup{world: func(w *world) { w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true }})
	e.publish(newV)
	e.updateNow()
	if e.m.ro.Version != newV {
		t.Fatalf("the rollout %+v", e.m.ro)
	}
	for _, v := range []string{nextV, lastV} {
		e.publish(v)
		e.updateNow()
	}
	if e.versionState(nextV) != "none" || e.versionState(lastV) != items.Available {
		t.Fatalf("%s is %s, %s is %s", nextV, e.versionState(nextV), lastV, e.versionState(lastV))
	}
	e.Restart()
	if u := e.claudeUpdate(); u["last_outcome"] != api.OutcomeSwitching || e.m.chk.outcome != api.OutcomeNewVersion || e.m.chk.found != lastV {
		t.Errorf("after a restart: %+v, found %q", u, e.m.chk.found)
	}
	for _, v := range e.versionsTold() {
		if v == lastV {
			t.Errorf("%s is told as one that is here", v)
		}
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.setBusy(f, false)
	}
	for range 4 {
		e.Signal("a", "c1", decl.HookSessionStart, nil)
		e.Advance(3 * time.Minute)
	}
	if e.versionState(newV) != items.InUse {
		t.Fatalf("%s is %s", newV, e.versionState(newV))
	}
	e.updateNow()
	if s := e.versionState(lastV); s != items.Trial && s != items.InUse {
		t.Errorf("%s is %s once it was its turn", lastV, s)
	}
}

// versionsTold are the versions that the other modules are told are here.
func (e *env) versionsTold() []string {
	e.T.Helper()
	var out []string
	e.w.c.On(core.OnNotify(core.NotifyClaudeVersions, core.Act, func(d any) {
		out = nil
		for _, v := range d.([]core.ClaudeVersion) {
			out = append(out, v.Version)
		}
	}))
	e.m.tellVersions()
	e.Settle()
	if len(out) == 0 {
		e.T.Fatal("no version was told")
	}
	return out
}

// The version asked for while the warden was replaced was passed over by the
// channel since: what was asked goes on with the one it names now, and the row of the
// other does not stay.
func TestARequestGoesOnWithTheVersionThatTheChannelNamesNow(t *testing.T) {
	t.Parallel()
	const nextV = "2.1.352"
	e := newEnv(t, setup{world: func(w *world) { w.busy["b"], w.update = true, "claude = \"off\"\n" }})
	e.publish(newV)
	e.m.setVersion(newV, items.Downloading, "")
	e.m.taking.Store(true)
	if r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	e.publish(nextV)
	e.m.taking.Store(false)
	e.Restart()
	if e.m.ro.Version != nextV || !e.m.ro.Now || e.m.ro.By == nil || e.versionState(newV) != "none" {
		t.Errorf("the rollout %+v; %s is %s", e.m.ro, newV, e.versionState(newV))
	}
}

// Asked for without waiting for idle while the periodic check reads the channel: the
// version that check finds is taken so, and for the one who asked.
func TestAVersionAskedForDuringACheckIsTakenAsItWasAskedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true }})
	e.publish(newV)
	e.m.taking.Store(true)
	if r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	e.m.taking.Store(false)
	e.m.checkDone(release{Channel: "latest", Version: newV}, nil, false)
	e.Settle()
	if e.m.ro.Version != newV || !e.m.ro.Now || e.m.ro.By == nil {
		t.Errorf("the rollout is %+v", e.m.ro)
	}
}

// A fetch that ended with the warden before, of a version that is no longer newer
// than the one in use: its row goes with the next check that has nothing to take.
func TestTheRowOfAFetchThatNobodyGoesOnWithGoes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.m.setVersion(newV, items.Downloading, "")
	e.site.SetChannel("latest", oldV)
	e.site.Set("/latest", nil) // the channel is not read: what is known of it stays
	e.updateNow()
	if s := e.versionState(newV); s != items.Downloading {
		t.Errorf("after a check that failed: %s", s)
	}
	e.site.SetChannel("latest", oldV)
	e.updateNow()
	if s := e.versionState(newV); s != "none" || e.claudeUpdate()["last_outcome"] != api.OutcomeUpToDate {
		t.Errorf("after one that found nothing newer: %s, %+v", s, e.claudeUpdate())
	}
}

// That a version could not be fetched is still said by the next warden.
func TestThatAVersionCouldNotBeFetchedIsKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.SetChannel("latest", newV) // and nothing else of it is there
	e.updateNow()
	e.Restart()
	if s := e.m.stateWords(); s != "last check failed" || e.versionState(newV) != "none" || e.claudeUpdate()["last_reason"] != api.ReasonFetchFailed {
		t.Errorf("%q, the version is %s, %+v", s, e.versionState(newV), e.claudeUpdate())
	}
	e.publish(newV)
	e.updateNow()
	if s := e.m.stateWords(); s != "switching to "+newV+": trying it in one folder first" {
		t.Errorf("%q once it was fetched", s)
	}
}

// What was asked for one version is not taken for the next, whether that one was
// taken or could not be fetched, or there was none.
func TestARequestEndsWithItsVersion(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*env){
		"nothing newer": func(*env) {},
		"not fetched":   func(e *env) { e.site.SetChannel("latest", newV) },
	} {
		e := newEnv(t, setup{})
		e.site.SetChannel("latest", oldV)
		prepare(e)
		if r := e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{}); !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		e.w.setBusy("a", true)
		e.publish("2.1.352")
		e.m.check(false)
		e.Settle()
		if e.m.ro.Version != "2.1.352" || e.m.ro.Now || e.m.ro.By != nil {
			t.Errorf("%s: the next rollout is %+v", name, e.m.ro)
		}
	}
}

// A version that failed in the last folder is told once, though its other services still go
// back after that; a later attempt that ends so is told anew.
func TestAFailureThatWasToldStaysToldWhileServicesGoBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	r := rollout.State{ID: "sw-1", Version: newV, Previous: oldV, Stage: rollout.Back, Reason: "not_online", StartedAt: e.m.c.Now()}
	e.Advance(time.Minute)
	e.m.setLast(r)
	_, told := e.m.Ended()
	told()
	e.Advance(time.Minute)
	e.m.setLast(r)
	if last, _ := e.m.Ended(); last != nil {
		t.Errorf("told once more: %+v", last)
	}
	e.Advance(time.Minute)
	r.StartedAt = e.m.c.Now()
	e.Advance(time.Minute)
	e.m.setLast(r)
	if last, _ := e.m.Ended(); last == nil {
		t.Error("a later attempt is not told")
	}
}
