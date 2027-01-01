package online

import (
	"testing"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

const policyOff = "Error: Remote Control isn't enabled for this account\n"

// Each verdict names the run it is about: the running one, or the last that ended.
func TestAVerdictNamesTheRunItIsAbout(t *testing.T) {
	f := newFixture(t, nil)
	f.online("a")
	first := facts.RunOf(f.service("a"))
	if v := f.verdict("a"); first.PID == 0 || v.Run != first {
		t.Fatalf("online: %+v, runs %+v", v, first)
	}
	stopped := 0
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, ExitCode: &stopped, Asked: true})
	f.h.Settle()
	if v := f.verdict("a"); v.State == StateOnline || v.Run != first {
		t.Fatalf("stopped: %+v, ran %+v", v, first)
	}
	second := ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateRunning, PID: 7001, Start: f.h.Clock.Now().In(time.FixedZone("", 8*3600))}
	f.h.Keeper.Report(second)
	f.h.Settle()
	if v := f.verdict("a"); v.State != StateStarting || v.Run != facts.RunOf(second) || v.Run == first {
		t.Fatalf("started again: %+v", v)
	}
	// A start that is refused is a run of its own, the same one while the keeper
	// waits to try again.
	refused := ipc.ExitStartRefused
	at := f.h.Clock.Now()
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, ExitCode: &stopped, Asked: true, Since: at})
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, ExitCode: &refused, Since: at.Add(time.Second)})
	f.h.Settle()
	v := f.verdict("a")
	if v.Reason != ipc.ReasonStartRefused || v.Run != facts.EndedAt(at.Add(time.Second)) {
		t.Fatalf("refused: %+v", v)
	}
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateBackoff, ExitCode: &refused, Since: at.Add(2 * time.Second)})
	f.h.Settle()
	if again := f.verdict("a"); again.Run != v.Run {
		t.Errorf("waiting to try again: %+v", again)
	}
}

// What the output of a run shows is read once it has ended, when the next one may
// have begun: the hold's verdict names the run that showed it.
func TestAHoldNamesTheRunThatShowedItsCause(t *testing.T) {
	f := newFixture(t, nil)
	f.online("a")
	first := facts.RunOf(f.service("a"))
	f.h.Keeper.Output("a", policyOff, "")
	f.h.Keeper.Exit("a", 1) // and the next one starts at once
	f.h.Settle()
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	if v := f.verdict("a"); v.Run != first {
		t.Errorf("%+v, shown by %+v", v, first)
	}
	// A cause that another reader of the output sees first, and a variable that stops
	// Remote Control, name it too.
	for name, c := range map[string]struct {
		env    []string
		output string
		exit   int
		reason string
	}{
		"the sign-in's policy": {nil, "Error: your organization requires Trusted Devices for Remote Control\n", 1, reasonLoginInvalid},
		"a variable":           {[]string{"CLAUDE_CODE_USE_BEDROCK=1"}, "", claudetext.ExitCannotRegister, reasonRCEnv},
	} {
		f := newFixture(t, &world{env: c.env})
		first := facts.RunOf(f.service("a"))
		f.h.Keeper.Output("a", c.output, "")
		f.h.Keeper.Exit("a", c.exit)
		f.h.Settle()
		if v := f.verdict("a"); v.Reason != c.reason || v.Run != first {
			t.Errorf("%s: %+v, shown by %+v", name, v, first)
		}
	}
	// The same of a run that has just begun.
	g := newFixture(t, nil)
	g.h.Keeper.Output("a", policyOff, "")
	run := facts.RunOf(g.service("a"))
	g.h.Advance(signalInterval)
	g.wantState("a", StateNeedsAction, reasonRCDisabled)
	if v := g.verdict("a"); v.Run != run {
		t.Errorf("%+v, shown by %+v", v, run)
	}
}

// The verdict an earlier warden recorded is about the run that goes on.
func TestARestoredVerdictNamesTheRunThatGoesOn(t *testing.T) {
	f := newFixture(t, nil)
	f.online("a")
	run := facts.RunOf(f.service("a"))
	f.h.Restart()
	f.h.Keeper.Hello()
	f.h.Settle()
	if v := f.verdict("a"); v.State != StateOnline || v.Run != run {
		t.Errorf("%+v, runs %+v", v, run)
	}
}

func TestARunOfLongAgoIsNotNamedAsAnother(t *testing.T) {
	var s folderState
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := func(pid int) { s.noteRun(ipc.ServiceProc{State: ipc.StateRunning, PID: pid, Start: now}, now) }
	run(1)
	run(2)
	refused, one := ipc.ExitStartRefused, 1
	s.noteRun(ipc.ServiceProc{State: ipc.StateExited, ExitCode: &refused}, now)
	if s.run != facts.EndedAt(now) || s.runOf(2).PID != 2 || s.runOf(1) != (facts.Run{}) || s.runOf(0) != (facts.Run{}) {
		t.Errorf("%+v", s)
	}
	// Of a service that ended before the warden saw its process: by itself it is a
	// run, asked for it says nothing.
	for _, asked := range []bool{false, true} {
		var s folderState
		s.noteRun(ipc.ServiceProc{State: ipc.StateBackoff, ExitCode: &one, Asked: asked, Since: now}, now.Add(time.Hour))
		if got := s.run == facts.EndedAt(now); got == asked {
			t.Errorf("asked %v: %+v", asked, s.run)
		}
	}
}
