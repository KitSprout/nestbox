package keeper

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/channel"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// A conversion up to the hand-over: the warden ends, the other versions save
// and convert the data in turn while the services run on, then the services
// stop, and this process becomes the other version's keeper.
func TestASwitchConvertsWhileTheServicesRun(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	placeWarden(t, l, "0.5.1")
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	tellStandIn(t, l, switchTo, "convert hang")
	st := readState(t, l)
	old := st.Warden
	if old.Run == "" || st.Services[ipc.Folder("a")].Run == "" {
		t.Errorf("the state names no start: %+v, %+v", old, st.Services)
	}

	h.mustSwitch(aSwitch(func(j *switchlog.Journal) { j.ByWay = []string{"0.5.1"} }))
	if st := h.waitSwitchState(switchlog.StageBackup, false); st.To != switchTo || st.Since.IsZero() {
		t.Errorf("the warden was told %+v", st)
	}
	eventually(t, "the last conversion", func() bool { _, err := os.Stat(filepath.Join(l.Home, "hangs")); return err == nil })
	if proc.Alive(sysProcs, old.PID, old.Start) {
		t.Error("the warden still runs while the data is converted")
	}
	h.noWarden("during the conversion")
	mustAlive(t, "during the conversion", a)
	if j := readJournal(t, l); j.Stage != switchlog.StageConvert || !reflect.DeepEqual(j.Driver, ownDriver()) || j.Since[switchlog.StageBackup].IsZero() {
		t.Errorf("the journal during the conversion: %+v", j)
	}
	calls := standInCalls(t, l)
	var got []string
	for _, c := range calls {
		got = append(got, c.Version+" "+strings.Join(c.Args, " "))
		if c.Dir != resolved(t, l.Data) {
			t.Errorf("%v ran in %s", c.Args, c.Dir)
		}
		if c.Env != driverEnvValue || c.PGID != c.PID || !c.StdinIsPipe || c.WardenInTheState {
			t.Errorf("a command ran as %+v", c)
		}
	}
	at := " --journal " + l.SwitchJournal()
	if want := []string{switchTo + " switch backup" + at, "0.5.1 switch convert" + at, switchTo + " switch convert" + at}; !slices.Equal(got, want) {
		t.Fatalf("the commands run:\n%q\nwant\n%q", got, want)
	}

	// The last one does not end: it is killed at its limit, and the data goes
	// back. Then the same again, and this time it is done.
	h.clk.Advance(switchlog.ConvertLimit - time.Second)
	h.noWarden("before the limit")
	if _, err := sysProcs.Get(calls[len(calls)-1].PID); err != nil {
		t.Errorf("the command ended before its limit: %v", err)
	}
	h.clk.Advance(time.Second)
	h.hello()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeConvertFailed)
	if _, err := sysProcs.Get(calls[len(calls)-1].PID); err == nil {
		t.Error("the command still runs")
	}
	wantData(t, l, dataBefore)
	mustAlive(t, "after the conversion failed", a)

	tellStandIn(t, l, switchTo, "")
	h.mustSwitch(aSwitch(nil))
	c := h.waitExec(execs, l.NestboxExe(switchTo))
	if alive(a) {
		t.Error("the service still runs when the process is handed on")
	}
	if c.journal.Stage != switchlog.StageKeeper || c.journal.Result != nil || !reflect.DeepEqual(c.journal.Driver, ownDriver()) {
		t.Errorf("the journal at the hand-over: %+v", c.journal)
	}
	if len(c.state.Services) != 0 || c.state.Warden != nil || len(c.state.Desired.Specs) != 1 {
		t.Errorf("the state at the hand-over: %+v", c.state)
	}
	wantData(t, l, map[string]string{"state/nestbox.db": "old db, " + switchTo, "config/host.toml": "host of " + switchTo, "config/rules.toml": "rules of " + switchTo})
	setThere(t, l, setName, true)
	if got := resolved(t, l.Bin()); got != ownExe(t) {
		t.Errorf("an update moved bin/nestbox to %s before its end", got)
	}
}

// A stage that fails before the services stop: the data is as before, the
// result is written before the warden before starts, the services never stop.
func TestAFailureBeforeTheServicesStop(t *testing.T) {
	t.Parallel()
	const via = "0.5.1"
	for name, tc := range map[string]struct {
		mode, stage, code, detail string
		change                    func(*switchlog.Journal)
		of                        string // whose stand-in the mode is for, the target's when empty
	}{
		"the copy": {mode: "backup fail write x: no space left on device", stage: switchlog.StageBackup, code: switchlog.CodeNoSpace,
			detail: "write x: no space left on device"},
		"the conversion":              {mode: "convert fail row 7 of events", stage: switchlog.StageConvert, code: switchlog.CodeConvertFailed, detail: "row 7 of events", change: byInstall},
		"the conversion of an update": {mode: "convert fail row 7 of events", stage: switchlog.StageConvert, code: switchlog.CodeConvertFailed, detail: "row 7 of events"},
		"a signal, as from a host that shuts down": {mode: "convert kill", stage: switchlog.StageConvert, code: switchlog.CodeCutOff,
			detail: "nestbox switch convert was ended by a signal: signal: killed"},
		"the conversion by a release on the way": {mode: "convert fail no such\ttable", stage: switchlog.StageConvert, code: switchlog.CodeConvertFailed,
			detail: "no such table", of: via},
		"a target that is gone before it converts": {mode: "backup gone", stage: switchlog.StageConvert, code: switchlog.CodeFileRefused,
			detail: "the executable of version " + switchTo + " is refused: missing: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := switchHost(t)
			change := tc.change
			if tc.of != "" {
				placeWarden(t, l, tc.of)
				tellStandIn(t, l, tc.of, tc.mode)
				change = func(j *switchlog.Journal) { j.ByWay = []string{tc.of} }
			} else {
				tellStandIn(t, l, switchTo, tc.mode)
			}
			h, _ := switchKeeper(t, l, harnessVersion, "")
			h.hello()
			a := h.startAll("1", shSpec("a", sleepy))[0]
			j := aSwitch(change)
			h.mustSwitch(j)
			h.keeperHello()
			// The switch has ended by the time the warden of before starts.
			got := readJournal(t, l)
			if got.Result == nil || got.Result.Detail != tc.detail && (tc.code != switchlog.CodeFileRefused || !strings.HasPrefix(got.Result.Detail, tc.detail)) {
				t.Fatalf("the result when the warden starts: %+v", got.Result)
			}
			h.waitResult(switchlog.OutcomeReturned, tc.stage, tc.code)
			wantData(t, l, dataBefore)
			setThere(t, l, setName, false)
			h.sayHello("warden", harnessVersion)
			if st := h.waitSwitchState(tc.stage, true); st.Result.Code != tc.code || st.Result.Detail != got.Result.Detail {
				t.Errorf("the warden was told %+v", st.Result)
			}
			mustAlive(t, "after the failure", a)
			bad := []string{switchTo}
			if j.Caller == switchlog.CallerInstall || !got.Result.AgainstVersion() {
				bad = nil
			}
			if got := badOf(readState(t, l)); !slices.Equal(got, bad) {
				t.Errorf("listed bad: %v, want %v", got, bad)
			}

			if tc.stage != switchlog.StageBackup {
				return
			}
			// Told once: the next hello brings no word of it.
			h.endWarden()
			h.hello()
			h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
			for _, m := range append(h.pending, drained(h)...) {
				if m.Type == ipc.TypeSwitchState && m.Switch.Result != nil {
					t.Errorf("told again: %+v", m.Switch)
				}
			}
		})
	}
}

func drained(h *harness) (out []ipc.Message) {
	for {
		select {
		case m := <-h.events:
			out = append(out, m)
		default:
			return out
		}
	}
}

// A stage that cannot be written down is not begun: the data goes back although
// nothing can be recorded, the warden starts, and the result is written once
// that is possible again.
func TestAStageThatCannotBeWrittenDown(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	tellStandIn(t, l, switchTo, "convert block")
	h, _ := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	h.mustSwitch(aSwitch(nil))
	h.hello()
	h.waitSwitchState(switchlog.StageConvert, true)
	wantData(t, l, dataBefore)
	h.waitRecord("switch.fail", func(r record) bool { return r.Code == switchlog.CodeNotRecorded })
	if err := os.RemoveAll(l.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	h.waitWaiters(2, "the keeper's waits") // the wait for the desired state, and the next try
	h.clk.Advance(h.retry(1))
	j := h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeNotRecorded)
	if j.Set != setName {
		t.Errorf("the journal written afterwards: %+v", j)
	}
	h.waitSwitchState(switchlog.StageConvert, true) // the warden finds it in the journal now
}

// What is no switch this keeper can carry out is refused with a code, and
// nothing stops.
func TestASwitchIsRefused(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	fw := placeWarden(t, l, "0.6.0")
	fw.private(t)
	if err := os.Chmod(fw.exe, 0o722); err != nil {
		t.Fatal(err)
	}
	h, _ := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	warden := *readState(t, l).Warden
	for name, tc := range map[string]struct {
		change func(*switchlog.Journal)
		code   string
	}{
		"ended":               {func(j *switchlog.Journal) { j.End(switchlog.OutcomeDone, "", "", h.clk.Now()) }, switchlog.CodeNotRecorded},
		"of Claude Code":      {func(j *switchlog.Journal) { j.Kind = switchlog.KindClaude }, switchlog.CodeNotRecorded},
		"driven by a process": {func(j *switchlog.Journal) { j.Driver = ownDriver() }, switchlog.CodeRunning},
		"before its check":    {func(j *switchlog.Journal) { j.Stage = switchlog.StageCheck }, switchlog.CodeNotRecorded},
		"a start":             {func(j *switchlog.Journal) { j.Stage = switchlog.StageStart }, switchlog.CodeNotRecorded},
		"at a later stage":    {func(j *switchlog.Journal) { j.Stage = "polish" }, switchlog.CodeNotRecorded},
		"of a later kind":     {func(j *switchlog.Journal) { j.Kind = "sideways" }, switchlog.CodeNotRecorded},
		"an install's new warden": {func(j *switchlog.Journal) {
			byInstall(j)
			j.Kind, j.Stage = switchlog.KindRolling, switchlog.StageWarden
		}, switchlog.CodeNotRecorded},
		"without a set": {func(j *switchlog.Journal) { j.Set = "" }, switchlog.CodeNotRecorded},
		"a set that is not there, to be put back": {func(j *switchlog.Journal) { j.Kind = switchlog.KindRestore },
			switchlog.CodeNotRecorded},
		"no such version":                  {func(j *switchlog.Journal) { j.To = "0.7.0" }, switchlog.CodeFileRefused},
		"a version elsewhere":              {func(j *switchlog.Journal) { j.To = "../x" }, switchlog.CodeFileRefused},
		"a file that others may write":     {func(j *switchlog.Journal) { j.To = "0.6.0" }, switchlog.CodeFileRefused},
		"by way of one that others change": {func(j *switchlog.Journal) { j.ByWay = []string{"0.6.0"} }, switchlog.CodeFileRefused},
	} {
		j := aSwitch(tc.change)
		if r := h.sendSwitch(j); r.OK || r.Code != tc.code || r.Error == "" {
			t.Errorf("%s: %+v, want %s", name, r, tc.code)
		}
		if got := readJournal(t, l); !reflect.DeepEqual(got.Driver, j.Driver) || got.Stage != j.Stage {
			t.Errorf("%s: a refused journal was changed to %+v", name, got)
		}
	}
	send := func(path string) ipc.Message {
		return h.request(ipc.Message{Type: ipc.TypeSwitch, ID: "p", Journal: path})
	}
	writeJournal(t, l, aSwitch(nil))
	if r := send("state/switch.json"); r.Code != switchlog.CodeNotRecorded {
		t.Errorf("a path that is not the journal's: %+v", r)
	}
	if err := os.WriteFile(l.SwitchJournal(), []byte(`{"schema": 9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := send(l.SwitchJournal()); r.Code != switchlog.CodeNotRecorded {
		t.Errorf("a newer form: %+v", r)
	}
	if err := os.Remove(l.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	if r := send(l.SwitchJournal()); r.OK || r.Code != switchlog.CodeNotRecorded {
		t.Errorf("without a journal: %+v", r)
	}
	if os.Getuid() != 0 { // a journal that can be read and not written
		writeJournal(t, l, aSwitch(nil))
		if err := os.Chmod(filepath.Dir(l.SwitchJournal()), 0o500); err != nil {
			t.Fatal(err)
		}
		r := send(l.SwitchJournal())
		if err := os.Chmod(filepath.Dir(l.SwitchJournal()), 0o700); err != nil {
			t.Fatal(err)
		}
		if r.OK || r.Code != switchlog.CodeNotRecorded || readJournal(t, l).Driver != nil {
			t.Errorf("a journal that cannot be written: %+v", r)
		}
	}
	// A lock that can never be taken would keep every warden away.
	if err := os.MkdirAll(l.SwitchLock(), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := h.sendSwitch(aSwitch(nil)); r.OK || r.Code != switchlog.CodeNotRecorded || !strings.Contains(r.Error, l.SwitchLock()) {
		t.Errorf("a lock that cannot be opened: %+v", r)
	}
	if err := os.Remove(l.SwitchLock()); err != nil {
		t.Fatal(err)
	}
	if now := readState(t, l).Warden; now == nil || now.PID != warden.PID || !alive(a) {
		t.Errorf("after the refusals: the warden %+v, was %+v; the service runs: %v", now, warden, alive(a))
	}

	// While a new warden is on trial.
	good := placeWarden(t, l, "0.2.0")
	if r := h.upgrade("u", good.exe, "0.2.0"); !r.OK {
		t.Fatal(r.Error)
	}
	h.keeperHello()
	if r := h.sendSwitch(aSwitch(nil)); r.OK || r.Code != switchlog.CodeRunning {
		t.Errorf("from a warden without a hello: %+v", r)
	}
	h.sayHello("warden", "0.2.0")
	h.waitTrialHello("0.2.0", 1)
	if r := h.sendSwitch(aSwitch(nil)); r.OK || r.Code != switchlog.CodeRunning {
		t.Errorf("during a trial: %+v", r)
	}
	if len(standInCalls(t, l)) != 0 {
		t.Error("a refused switch ran something")
	}
}

// While a switch is under way, here in its start check, nothing else begins.
func TestNothingElseBeginsDuringASwitch(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { j.Stage, j.Driver = switchlog.StageKeeper, ownDriver() }))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageStart, false)
	exe := placeWarden(t, l, "0.2.0").exe
	for _, typ := range []string{ipc.TypeUpgradeWarden, ipc.TypeUpgradeKeeper, ipc.TypeSwitch} {
		r := h.request(ipc.Message{Type: typ, ID: typ, Exe: exe, Version: "0.2.0", Journal: l.SwitchJournal()})
		if r.OK || r.Code != switchlog.CodeRunning {
			t.Errorf("%s during a switch: %+v", typ, r)
		}
	}
}

// A service that ends while the warden ends for the switch, or before the new
// version's warden has said its hello, is told to the next one that does: the
// one that is there may never hear of it.
func TestTheEndOfAServiceIsKeptForTheNextWarden(t *testing.T) {
	t.Parallel()
	t.Run("while the warden ends", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		h, execs := switchKeeper(t, l, harnessVersion, "", func(c *Config) {
			c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") // it is still there when the service ends
		})
		h.hello()
		end := filepath.Join(l.Home, "end")
		h.startAll("1", shSpec("a", idleTrap+"while [ ! -e "+end+" ]; do sleep 0.02; done; rm "+end+"; exit 3"))
		h.mustSwitch(aSwitch(nil))
		if err := putFile(end, ""); err != nil {
			t.Fatal(err)
		}
		waitStateFile(t, l, "the end of the service", func(st statefile.State) bool {
			return len(st.PendingRecords) == 1 && st.PendingRecords[0].Detail == "a exit 3"
		})
		h.clk.Advance(ipc.StopGrace) // the warden is killed
		if c := h.waitExec(execs, l.NestboxExe(switchTo)); len(c.state.PendingRecords) != 1 {
			t.Errorf("at the hand-over: %+v", c.state.PendingRecords)
		}
	})
	t.Run("before the new one's hello", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		writeJournal(t, l, aSwitch(handedOver))
		k, _ := quietKeeper(l)
		k.cfg.Version = switchTo
		k.sw.now = k.newSwitching(aSwitch(func(j *switchlog.Journal) { j.Stage = switchlog.StageStart }))
		here, there := net.Pipe()
		defer there.Close()
		defer here.Close()
		k.conn = &channel.Link{}
		if k.wardenListens() {
			t.Error("a warden that has not said its hello is told of the services")
		}
		if k.sw.now.hello = true; !k.wardenListens() {
			t.Error("after its hello it is not")
		}
	})
}

// What follows a failure once the services have stopped. Where a set was put
// back the data of the version before is gone, whatever the journal says.
func TestWhoGoesBackAfterAFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		j    switchlog.Journal
		want bool
	}{
		{switchlog.Journal{Caller: switchlog.CallerUpdate, OnFailure: switchlog.OnFailureReturn}, true},
		{switchlog.Journal{Caller: switchlog.CallerInstall, OnFailure: switchlog.OnFailureReport}, false},
		{switchlog.Journal{Caller: switchlog.CallerUpdate}, true},
		{switchlog.Journal{Caller: switchlog.CallerInstall}, false},
		{switchlog.Journal{Kind: switchlog.KindRestore, OnFailure: switchlog.OnFailureReturn}, false},
	} {
		if got := returns(&tc.j); got != tc.want {
			t.Errorf("%+v goes back: %v", tc.j, got)
		}
	}
}

// A keeper asked to stop during a conversion ends the command and leaves the
// journal as it is, for the keeper that starts next.
func TestAStopDuringAConversion(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	tellStandIn(t, l, switchTo, "convert hang")
	h, _ := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	h.mustSwitch(aSwitch(nil))
	eventually(t, "the conversion", func() bool { _, err := os.Stat(filepath.Join(l.Home, "hangs")); return err == nil })
	calls := standInCalls(t, l)
	last := calls[len(calls)-1]
	h.stop()
	if _, err := sysProcs.Get(last.PID); err == nil {
		t.Error("the command outlived the keeper")
	}
	j := readJournal(t, l)
	if j.Stage != switchlog.StageConvert || j.Result != nil {
		t.Fatalf("the journal after the stop: %+v", j)
	}
}

// An install without a conversion: the services stop while the warden still
// runs, then the warden, the links move, and the process is handed on.
func TestAnInstallThatConvertsNothing(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	// It takes longer to end than the warden does.
	ready := filepath.Join(l.Home, "ready")
	a := h.startAll("1", shSpec("a", "trap 'sleep 0.1; exit 0' INT; echo a >> "+ready+"; while kill -0 $PPID 2>/dev/null; do sleep 0.02; done"))[0]
	waitLaunches(t, ready, 1)
	h.mustSwitch(aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.Kind, j.Stage = switchlog.KindRolling, switchlog.StageKeeper
	}))
	c := h.waitExec(execs, l.NestboxExe(switchTo))
	if c.journal.Stage != switchlog.StageKeeper || c.journal.Result != nil || alive(a) || c.state.Warden != nil {
		t.Errorf("at the hand-over: %+v, %+v", c.journal, c.state)
	}
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
	var ends []string
	for _, r := range h.records() {
		if r.Op == "service.exit" || r.Op == "warden.exit" {
			ends = append(ends, r.Op)
		}
	}
	if want := []string{"service.exit", "warden.exit"}; !slices.Equal(ends, want) {
		t.Errorf("the ends: %q, want %q", ends, want)
	}
	wantData(t, l, dataBefore)
	if len(standInCalls(t, l)) != 0 {
		t.Error("a command of the other version ran")
	}
}

// A command in a session ends with what follows, and its session ends with the
// services: so these are left a moment, whatever else happens meanwhile.
func TestTheServicesOutliveTheCommandOfASessionThatAsked(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	h.mustSwitch(aSwitch(func(j *switchlog.Journal) {
		byInstall(j)
		j.Kind, j.Stage, j.AskedBy = switchlog.KindRolling, switchlog.StageKeeper, &switchlog.Asker{Type: switchlog.AskedBySession, Folder: "a"}
	}))
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h1"}) // the wait has begun: the acknowledgement comes just before
	h.clk.Advance(switchAskerEnds - time.Millisecond)
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h2"}) // the keeper has seen the time pass
	mustAlive(t, "right after the acknowledgement", a)
	if len(h.findRecords("keeper.stop", nil)) != 0 {
		t.Error("the services are stopped already")
	}
	h.clk.Advance(time.Millisecond)
	h.waitExec(execs, l.NestboxExe(switchTo))
	if alive(a) {
		t.Error("the service runs at the hand-over")
	}
}

// An install that puts a set back: only the warden ends, the set is moved to
// its place, the links move, and the older version's keeper takes the process
// over. The moves are tried again when one fails, with no warden in between.
func TestASwitchBackToASet(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	restore := func(j *switchlog.Journal) { byInstall(j); j.Kind = switchlog.KindRestore }
	if err := saveSet(l, aSwitch(nil), true); err != nil {
		t.Fatal(err)
	}
	if err := convertData(l, "0.6.0", true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(l.HostSettings(), "in the way")
	if err := putFile(blocked, ""); err != nil {
		t.Fatal(err)
	}
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	a := h.startAll("1", shSpec("a", sleepy))[0]
	h.mustSwitch(aSwitch(restore))
	h.waitRecords("switch.put_back", 2) // tried again at once, then after a wait
	h.waitWaiters(1, "the keeper's waits")
	h.noWarden("with the set half put back")
	mustAlive(t, "with the set half put back", a)
	if j := readJournal(t, l); j.Stage != switchlog.StageConvert || j.Result != nil {
		t.Errorf("the journal with the set half put back: %+v", j)
	}
	if err := os.RemoveAll(l.HostSettings()); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(h.retry(1))
	h.waitExec(execs, l.NestboxExe(switchTo))
	wantData(t, l, dataBefore)
	setThere(t, l, setName, false)
	if len(standInCalls(t, l)) != 0 {
		t.Error("a command of the other version ran")
	}
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
	if got, _ := os.Readlink(l.PluginMarket()); got != l.NestboxDir(switchTo) {
		t.Errorf("the marketplace's link names %s", got)
	}
}
