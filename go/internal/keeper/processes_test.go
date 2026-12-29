package keeper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// The file as the keeper writes it with the entry, a folder, an extension's
// service and the warden up. Other versions read `processes` of it and nothing
// else, so what it holds of each never changes.
func TestTheStateFileIsAsOtherVersionsReadIt(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(sec, n string) string{
		"keeper.json":       func(sec, _ string) string { return sec + ".104233" },
		"keeper-linux.json": func(_, n string) string { return "0b7e6c1e-52a4-4f0a-9a53-6c1f7c1c9a44:" + n },
	} {
		at := func(pid, pgid int, second int, ticks string) statefile.ProcRef {
			start := time.Date(2027, 3, 2, 14, 10, second, 0, time.UTC)
			return statefile.ProcRef{PID: pid, PGID: pgid, Start: start, Run: run(itoa(int(start.Unix())), ticks)}
		}
		// The ids are any texts: what is written here is the form.
		spec := func(svc ipc.Service, id, exe, dir string, args ...string) ipc.LaunchSpec {
			return ipc.LaunchSpec{Service: svc, Exe: exe, Args: args, Cwd: dir, Env: []string{"HOME=/home/you"},
				Restart: ipc.DefaultRestart(), StopGrace: ipc.Duration(ipc.StopGrace), SpecID: id}
		}
		warden := at(813, 812, 7, "2291")
		st := statefile.State{Warden: &warden, Services: map[ipc.Service]statefile.ProcRef{
			ipc.Folder("entry"): at(821, 821, 9, "2513"), ipc.Folder("web"): at(822, 822, 11, "2714"), ipc.Extension("notes"): at(823, 823, 13, "2915")},
			Desired: statefile.Desired{Specs: []ipc.LaunchSpec{
				spec(ipc.Folder("entry"), "16b5af4412d8bd499ce65a15cb8f442a158bd9a8561dd8966e434b9e32940e68", "/home/you/.local/share/nestbox/versions/claude/2.1.340/claude", "/home/you/nestbox-entry", "remote-control"),
				spec(ipc.Folder("web"), "127de200308378084eecdd08c587ed45b610fb648be36d519ffd598867771182", "/home/you/.local/share/nestbox/versions/claude/2.1.340/claude", "/home/you/web", "remote-control"),
				spec(ipc.Extension("notes"), "284bddf8980101157a0aaae3d4a1f73be4ee49faefe1c7b2616fe797197341d9", "/home/you/notes/run", "/home/you/notes")},
				Disabled: []ipc.Service{ipc.Folder("api")}, Holds: []ipc.Hold{{Service: ipc.Folder("docs"), Module: "online", Reason: "login_invalid"}}},
			WardenVersions: &statefile.WardenVersions{KnownGood: &statefile.KnownGoodWarden{Exe: "/home/you/.local/share/nestbox/versions/nestbox/0.5.0/nestbox", Version: "0.5.0", Keeper: "0.5.0"}}}
		path := filepath.Join(t.TempDir(), "keeper.json")
		if err := statefile.Save(path, st); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		sample := filepath.Join("testdata", name)
		if os.Getenv("NESTBOX_WRITE_SAMPLES") == "1" {
			if err := os.WriteFile(sample, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(sample)
		if err != nil || string(got) != string(want) {
			t.Errorf("%s: %v; the file is written as\n%s", name, err, got)
		}
		ps := statefile.ReadProcesses(sample)
		if len(ps) != 4 || ps[0] != (statefile.Process{PID: 813, Run: warden.Run, PGID: 812}) {
			t.Errorf("%s names the processes %+v", name, ps)
		}
	}
}

// A keeper of the version before ends what the new one left running, by the list
// that its file names and nothing else, before it takes the data back; a new one
// that takes the older file over does so with its own from before. An entry
// without the name of its start, or with another, is left alone.
func TestWhatAnotherVersionLeftIsEnded(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		version string
		stage   string
	}{
		"by the version before":        {harnessVersion, switchlog.StageStart},
		"by a version that takes over": {switchTo, switchlog.StageKeeper},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			converted(t, l)
			left, other, unnamed := detached(t), detached(t), detached(t)
			ref := func(i proc.Info, run string) string {
				return `{"pid": ` + itoa(i.PID) + `, "run": "` + run + `", "pgid": ` + itoa(i.PGID) + `}`
			}
			// Of a later form, but for the list.
			file := `{"schema": 7, "services": {"all": "changed"}, "processes": [` + strings.Join([]string{ref(left, left.Run), ref(other, "another start"), ref(unnamed, "")}, ", ") + `]}`
			if err := putFile(l.KeeperFile(), file); err != nil {
				t.Fatal(err)
			}
			if err := putFile(l.KeeperState(), olderState); err != nil {
				t.Fatal(err)
			}
			writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.From, j.Stage, j.Driver = "0.4.9", tc.stage, goneDriver() }))
			findSwitch(t, l, tc.version)
			if alive(ipc.ServiceProc{PID: left.PID, Start: left.Start}) {
				t.Error("what the other version left still runs")
			}
			for _, i := range []proc.Info{other, unnamed} {
				if !alive(ipc.ServiceProc{PID: i.PID, Start: i.Start}) {
					t.Error("a process that is not known to be the one named was ended")
				}
			}
		})
	}
}

// The list is right whenever the file is written: with a service up, after its
// end, and at the hand-over.
func TestTheListOfProcessesFollowsThem(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	names := func(pid int) bool {
		for _, p := range statefile.ReadProcesses(l.KeeperFile()) {
			if p.PID == pid && p.Run != "" && p.PGID > 0 { // in a container the group can be 1
				return true
			}
		}
		return false
	}
	eventually(t, "the service and the warden in the list", func() bool { return names(a.PID) && names(readState(t, l).Warden.PID) })
	h.request(ipc.Message{Type: ipc.TypeStop, ID: "s", Service: ipc.Folder("a"), Mode: ipc.StopNow})
	h.waitState("a", ipc.StateStopped)
	eventually(t, "the service out of the list", func() bool { return !names(a.PID) })
	h.stop()
	if ps := statefile.ReadProcesses(l.KeeperFile()); len(ps) != 0 {
		t.Errorf("after the keeper's stop the list names %+v", ps)
	}
}

// A new keeper that its own watch ends takes its services along: launchd ends no
// groups, and the keeper that starts next may be of a version that does not know
// them. No service starts meanwhile.
func TestAKeeperEndedByItsWatchEndsItsServices(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(handedOver))
	exits := make(chan int, 1)
	left := make(chan bool, 1)
	var service ipc.ServiceProc
	h, _ := nextKeeper(t, l, func(c *Config) {
		c.Exit = func(code int) { left <- alive(service); exits <- code }
	})
	h.keeperHello()
	h.helloTo()
	h.setState("s", []ipc.LaunchSpec{shSpec("a", sleepy)}, nil)
	service = h.waitState("a", ipc.StateRunning)
	h.waitWaiters(2, "the canary and the watch")
	h.clk.Advance(keeperTrialHealthWithin)
	select {
	case <-exits:
	case <-within(patience):
		t.Fatal("the keeper did not exit")
	}
	if <-left {
		t.Error("the service outlived the keeper")
	}
	if n := h.countStates("a", ipc.StateRunning, 30*time.Millisecond); n != 0 {
		t.Error("the service was started again")
	}
}
