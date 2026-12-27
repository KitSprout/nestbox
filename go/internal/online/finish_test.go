package online

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

func TestEnablingAFolderOnAVersionThatForgetsTheComputerSoonWarnsAfterFourHours(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.c.Publish(facts.SetClaudeVersion("a", "2.1.321"))
	f.h.Settle()
	f.m.state("a").seen = f.h.Clock.Now().Add(-newComputerAfterOld + 1)
	if got := f.h.W.Impact("a", core.ImpactEnable); len(got) != 0 {
		t.Fatalf("just under four hours away: %v", got)
	}
	f.m.state("a").seen = f.h.Clock.Now().Add(-newComputerAfterOld)
	got := f.h.W.Impact("a", core.ImpactEnable)
	if len(got) != 1 || !strings.Contains(got[0], "new computer") {
		t.Fatalf("four hours away: %v", got)
	}
}

func TestAServiceRestartedOnRequestRegistersAsTheSameComputer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	log := f.h.Layout.NestDebugLog("a")
	os.MkdirAll(filepath.Dir(log), 0o700)
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", claudetext.PatRegistered+"env_1")), 0o600)
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	pid := f.service("a").PID
	if r := f.h.Tool("a", "c1", ToolRestart, RestartArgs{Now: true}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	if f.service("a").PID == pid {
		t.Fatal("not restarted")
	}
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", claudetext.PatRegistered+"env_1")), 0o600)
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	if ev := f.h.EventsOf(codeFolderNewComputer.Name()); len(ev) != 0 || f.m.state("a").newComputer {
		t.Fatalf("a restart made a new computer: %+v", ev)
	}
	if f.m.state("a").envID != "env_1" {
		t.Fatalf("environment %q", f.m.state("a").envID)
	}
}

func TestAServiceOutsideTheListedFoldersIsNeitherJudgedNorRestarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	before := len(f.h.Keeper.Sent(ipc.TypeRestart)) + len(f.h.Keeper.Sent(ipc.TypeStart))
	evBefore := len(f.h.Events(true))
	f.h.Keeper.Report(ipc.ServiceProc{Folder: "elsewhere", State: ipc.StateExited, ExitCode: new(int)})
	f.h.Settle()
	f.h.Advance(minutes(30))
	if v := f.verdict("elsewhere"); v.State != "" {
		t.Fatalf("a verdict for an unlisted folder: %+v", v)
	}
	if n := len(f.h.Keeper.Sent(ipc.TypeRestart)) + len(f.h.Keeper.Sent(ipc.TypeStart)); n != before {
		t.Fatalf("%d messages to the keeper, %d before", n, before)
	}
	for _, m := range f.h.Keeper.Sent(ipc.TypeStart) {
		if m.Folder == "elsewhere" {
			t.Fatalf("started %+v", m)
		}
	}
	if len(f.h.Events(true)) != evBefore {
		t.Fatalf("events %+v", f.h.Events(true))
	}
}

func TestTheLimitsOfKeepingFoldersOnlineAreDeclared(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	want := map[string][]string{
		"online_slow_retry":                    {"five minutes"},
		"online_unseen_failures":               {"heartbeats", "running turn", "hook program"},
		"online_new_computer_after_long_stop":  {"30 days", "new computer"},
		"online_old_sessions_after_four_hours": {"four hours", "cannot be continued"},
	}
	for name, words := range want {
		i := slices.IndexFunc(d.Limits(), func(l decl.Limit) bool { return l.Name == name })
		if i < 0 {
			t.Fatalf("limit %s is not declared", name)
		}
		for _, w := range words {
			if !strings.Contains(d.Limits()[i].Text, w) {
				t.Errorf("limit %s does not say %q: %s", name, w, d.Limits()[i].Text)
			}
		}
	}
}
