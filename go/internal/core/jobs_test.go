package core_test

import (
	"slices"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// The restarts for when a service is idle wait for the jobs of the other modules where the
// module asked for that, and only those: neither its own job nor an action asked for at once
// is held back, nor another module's restart.
func TestTheRestartsOfAModuleWaitForTheOthersJobs(t *testing.T) {
	exe := "/c/claude"
	own := false
	versions := &testModule{name: "versions", start: func(c core.Core) error {
		c.Contribute(core.RestartsAfterJobs())
		c.Contribute(core.JobsUnderWay(func() []jobs.Job {
			if own {
				return []jobs.Job{{Name: jobs.Switch}}
			}
			return nil
		}))
		return nil
	}}
	online, others := &testModule{name: "online"}, &coretest.Jobs{}
	var ran []string
	hears := &testModule{name: "hears", start: func(c core.Core) error {
		c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) { ran = append(ran, d.(whenidle.Restarting).Reason) }))
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), hears, versions, online, others)
	order := func(m *testModule, reason string, now bool) {
		m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: reason, Now: now})
		h.Settle()
	}
	want := func(when string, reasons ...string) {
		t.Helper()
		if !slices.Equal(ran, reasons) {
			t.Errorf("%s: %q, want %q", when, ran, reasons)
		}
		ran = nil
	}
	own = true
	core.JobsChanged(versions.c)
	order(versions, "switch", false)
	want("beside its own job", "switch")
	others.Set(jobs.Backup, true)
	others.Set(jobs.LoginRenewal, true)
	order(versions, "switch", false)
	want("during a backup and a renewal")
	others.Set(jobs.Backup, false)
	h.Settle()
	want("during the renewal")
	others.Set(jobs.LoginRenewal, false)
	h.Settle()
	want("after both", "switch")
	others.Set(jobs.UsageRead, true)
	order(online, "asked", false)
	want("another module's", "asked")
	order(versions, "switch", true)
	want("at once", "switch")
	if got := core.Jobs(online.c); len(got) != 2 || got[0].Name != jobs.Switch || got[1].Name != jobs.UsageRead || got[1].Since.IsZero() {
		t.Errorf("the jobs beside a module's own: %+v", got)
	}
	if core.JobRuns(versions.c, jobs.Switch) || !core.JobRuns(online.c, jobs.Switch, jobs.Backup) {
		t.Error("a module's own job is told to it, or not to another")
	}
}
