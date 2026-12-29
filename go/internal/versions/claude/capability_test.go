package claudever

import (
	"os"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// keeper stands in for the module that keeps what was found out of the versions,
// as long as it is told that they are there.
type keeper struct {
	hearer
	found map[string][]claudecheck.Finding
}

func (k *keeper) Start(c core.Core) error {
	if k.found == nil {
		k.found = map[string][]claudecheck.Finding{}
	}
	c.Contribute(core.CapabilityReader(func(version, name string) (claudecheck.Finding, bool) {
		return claudecheck.In(k.found[version])(name), k.found[version] != nil
	}))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Observe, func(d any) {
		r := d.(core.ClaudeChecked)
		k.found[r.Version] = r.Found
	}))
	c.On(core.OnNotify(core.NotifyClaudeVersions, core.Observe, func(d any) {
		there := map[string]bool{}
		for _, v := range d.([]core.ClaudeVersion) {
			there[v.Version] = true
		}
		for v := range k.found {
			if !there[v] {
				delete(k.found, v)
			}
		}
	}))
	return k.hearer.Start(c)
}

// held is a host whose settings need an option that newV lacks, which was tried.
func held(t *testing.T, update string) (e *env, needed *bool) {
	t.Helper()
	needed = new(bool)
	*needed = true
	k := &keeper{}
	e = newEnv(t, setup{after: k, world: func(w *world) { w.update = update }, needs: func(*settings.Set) []claudecheck.Need {
		out := claudecheck.Always()
		if *needed {
			out = append(out, claudecheck.Need{Capability: "start_options", Item: "--gone", Key: "folder.service.extra_flags", Folder: "a"})
		}
		return out
	}})
	e.publish(newV)
	e.updateNow()
	if s := e.versionState(newV); s != "held" || e.m.vers[newV].Reason != "capability" || !e.m.ro.Over() {
		t.Fatalf("the version is %s (%s), rollout %+v", s, e.m.vers[newV].Reason, e.m.ro)
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		if e.exeOf(f) != e.Layout.ClaudeExe(oldV) {
			t.Fatalf("%s runs %s", f, e.exeOf(f))
		}
	}
	return e, needed
}

// hits counts the downloads of newV.
func (e *env) hits() int { return e.site.Hits("/" + newV + "/" + platform + "/claude") }

const lacksGone = "it lacks the start option --gone, which folder.service.extra_flags of a needs"

// A new version that lacks an option of one folder is held and no service touches
// it. The checks pass it over, update now too, which says why, also once its
// executable was swept.
func TestAVersionThatLacksWhatTheSettingsNeedIsHeld(t *testing.T) {
	t.Parallel()
	e, _ := held(t, "")
	pids := e.Keeper.PIDOf
	before := pids(ipc.Folder(core.EntryFolder))
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.Clock.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(newV)); err == nil {
		t.Fatal("the sweep left the version")
	}
	if got := e.m.stateWords(); got != "newest version not used: "+lacksGone {
		t.Errorf("the state: %q", got)
	}
	e.Restart()
	e.w.c.Notify(core.NotifySettings, nil)
	e.Settle()
	e.m.check(false)
	e.Settle()
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil), &u)
	if len(u.Parts) != 1 || !strings.Contains(u.Parts[0].Text, newV+", found before, is not used: "+lacksGone+".") {
		t.Errorf("update now says %+v", u.Parts)
	}
	e.Settle()
	if e.versionState(newV) != "held" || e.hits() != 1 || pids(ipc.Folder(core.EntryFolder)) != before {
		t.Errorf("the version is %s, fetched %d times; the entry's process %d and then %d", e.versionState(newV), e.hits(), before, pids(ipc.Folder(core.EntryFolder)))
	}
}

// Once the settings no longer need it the version is checked again and used; in
// off mode only when the user asks.
func TestAHeldVersionIsTriedAgainOnceTheSettingsDoNotNeedIt(t *testing.T) {
	t.Parallel()
	for update, asks := range map[string]bool{"": false, "claude = \"off\"\n": true} {
		e, needed := held(t, update)
		*needed = false
		e.w.c.Notify(core.NotifySettings, nil)
		e.Settle()
		if asks {
			if e.versionState(newV) != "held" {
				t.Fatalf("off mode took it by itself: %s", e.versionState(newV))
			}
			e.updateNow()
		}
		e.Advance(2 * api.OnlineWait)
		if s := e.versionState(newV); s != "active" || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("%q: the version is %s, a runs %s", update, s, e.exeOf("a"))
		}
	}
}

// Another nestbox checks the version again, and holds it again.
func TestAnotherNestboxChecksAHeldVersionAgain(t *testing.T) {
	t.Parallel()
	e, _ := held(t, "")
	e.m.vers[newV].HeldBy = "0.0.1"
	e.m.check(false)
	e.Settle()
	if v := e.m.vers[newV]; v.State != "held" || v.Reason != "capability" || v.HeldBy == "0.0.1" {
		t.Errorf("%+v", v)
	}
}

// One that waits for a newer version is told what stands against it.
func TestTheOneThatWantsAVersionIsToldWhatItLacks(t *testing.T) {
	t.Parallel()
	e, _ := held(t, "")
	var why string
	e.w.c.Notify(core.NotifyClaudeWanted, core.ClaudeWanted{Minimum: newV, Done: func(s string) { why = s }})
	e.Settle()
	if why != newV+" is not used: "+lacksGone {
		t.Errorf("%q", why)
	}
}

// A rollout that no service was switched for ends when the settings come to need
// what the version lacks: it is held, and told of, and nothing is switched.
func TestARolloutEndsWhenTheSettingsComeToNeedWhatTheVersionLacks(t *testing.T) {
	t.Parallel()
	needed, k := false, &keeper{}
	e := newEnv(t, setup{after: k, world: func(w *world) { w.busy["a"], w.busy["b"], w.busy[core.EntryFolder] = true, true, true },
		needs: func(*settings.Set) []claudecheck.Need {
			if needed {
				return []claudecheck.Need{{Capability: "start_options", Item: "--gone", Key: "folder.service.extra_flags", Folder: "a"}}
			}
			return nil
		}})
	e.publish(newV)
	e.updateNow()
	if e.m.ro.Version != newV || len(k.checked) != 1 {
		t.Fatalf("rollout %+v", e.m.ro)
	}
	needed = true
	e.w.c.Notify(core.NotifySettings, nil)
	e.Settle()
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.setBusy(f, false)
	}
	e.Advance(2 * api.OnlineWait)
	if v := e.m.vers[newV]; v.State != "held" || v.Reason != "capability" || !e.m.ro.Over() || len(k.checked) != 2 || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Errorf("the version %+v, rollout %+v, told %d times, a runs %s", v, e.m.ro, len(k.checked), e.exeOf("a"))
	}
}
