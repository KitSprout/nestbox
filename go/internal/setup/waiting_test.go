package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
	"nestbox/internal/switchlog"
)

// idleWait stands for the keeper of 1.0.0 that drives an update to 1.0.5, whose warden
// runs, and waits for idle folders. It holds the switch in memory and writes its journal
// when it refuses another, as the real one does.
type idleWait struct {
	m       *host
	j       *switchlog.Journal
	was     string     // its journal, as it stands on the disk
	refuses *api.Error // the answer to each switch, after which it goes on waiting
	asked   []string   // the switches that it was handed
	before  func()     // called at each request, before it is judged
}

func (w *idleWait) path() string { return w.m.lay.SwitchJournal() }

func (w *idleWait) writes() {
	if err := switchlog.Write(w.path(), w.j); err != nil {
		w.m.t.Error(err)
	}
}

// begins is the keeper's part of switch_begin.
func (w *idleWait) begins() *api.Error {
	if w.before != nil {
		w.before()
	}
	j, err := switchlog.Read(w.path())
	switch {
	case err != nil || j == nil:
		w.m.t.Errorf("no journal to read: %v", err)
		return &api.Error{Code: switchlog.CodeNotRecorded}
	case w.refuses == nil && w.j.WaitsIdle() && j.Driver == nil && j.ID != w.j.ID:
		w.asked = append(w.asked, j.From+" to "+j.To+", "+j.Stage)
		if !hostswitch.FileExists(w.m.lay.NestboxExe(j.To)) {
			return &api.Error{Code: switchlog.CodeFileRefused, Message: "its program is not there"}
		}
		w.j.WaitingFor = nil // its place is taken
		return w.m.keeperTakes()
	}
	w.asked = append(w.asked, "refused "+j.To)
	w.writes()
	if w.refuses != nil {
		return w.refuses
	}
	return &api.Error{Code: switchlog.CodeRunning, Message: "a switch to version " + w.j.To + " is under way (" + w.j.Stage + ")"}
}

// waitsIdle is a host whose update to 1.0.5 waits for idle folders, and whose cfg installs
// version.
func waitsIdle(t *testing.T, version string) (*host, *idleWait) {
	t.Helper()
	m := placed(t, layout.Linux)
	if err := fsx.EnsureDir(m.lay.NestboxDir("1.0.5")); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.NestboxExe("1.0.5"), "nestbox program of 1.0.5")
	j := &switchlog.Journal{ID: "sw-20261212T080000Z-1.0.5", Caller: switchlog.CallerAutomatic, Kind: switchlog.KindRolling,
		From: "1.0.0", To: "1.0.5", OnFailure: switchlog.OnFailureReturn, Trial: &switchlog.Trial{Seconds: 120}, Driver: keeperDriver()}
	j.Begin(switchlog.StageServices, m.clk.Now())
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle}
	w := &idleWait{m: m, j: j}
	w.writes()
	w.was = readText(t, w.path())
	m.warden.version, m.warden.begin = "1.0.5", w.begins
	m.keeperWorks()
	m.cfg.Version = version
	switch version {
	case "1.0.0", "1.0.5":
		m.setSelf("nestbox program of " + version)
	}
	return m, w
}

// linked is the version that bin/nestbox names.
func linked(m *host) string {
	link, _ := os.Readlink(m.lay.Bin())
	return filepath.Base(filepath.Dir(link))
}

func (w *idleWait) stands(why string) {
	w.m.t.Helper()
	if got := readText(w.m.t, w.path()); got != w.was {
		w.m.t.Errorf("%s: the journal of the update that waits is\n%s\nwant\n%s", why, got, w.was)
	}
	w.m.noneAside()
}

func (m *host) noneAside() {
	m.t.Helper()
	if hostswitch.FileExists(m.lay.SwitchJournal() + ".waiting") {
		m.t.Error("the journal put aside is still there")
	}
}

// An install takes the place of an update that waits for idle folders, whichever version
// it brings: the one that the update goes to, which is finished so at once, a later one, or
// the one in place, which brings the services back to it.
func TestAnInstallTakesThePlaceOfAnUpdateThatWaitsForIdleFolders(t *testing.T) {
	t.Parallel()
	for name, version := range map[string]string{"the same": "1.0.5", "a later one": "1.1.0", "the one in place": "1.0.0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, version)
			ended, err := m.change()
			if err != nil || ended {
				t.Fatalf("ended %v: %v\n%s", ended, err, m.warn)
			}
			if len(w.asked) != 1 || w.asked[0] != "1.0.0 to "+version+", keeper" {
				t.Errorf("the keeper was handed %q", w.asked)
			}
			j := m.journal()
			if j.To != version || j.Caller != switchlog.CallerInstall || j.Result == nil || j.Result.Outcome != switchlog.OutcomeDone || linked(m) != version {
				t.Errorf("the journal is %+v, the link names %s", j, linked(m))
			}
			if m.sh.count("systemctl --user stop") != 0 {
				t.Error("install stopped the system service itself")
			}
			m.noneAside()
		})
	}
}

// Whatever keeps the switch of an install from being taken, the update that waits stands as
// it was, byte for byte, and so does every program.
func TestARefusedTakeOverLeavesTheUpdateThatWaitsAsItWas(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		version string
		prepare func(m *host, w *idleWait)
		code    string
	}{
		"the keeper refuses": {"1.1.0", func(_ *host, w *idleWait) { w.refuses = &api.Error{Code: switchlog.CodeFileRefused, Message: "no"} }, switchlog.CodeFileRefused},
		"it refuses another build of the same": {"1.0.5", func(m *host, w *idleWait) {
			m.setSelf("another build")
			w.refuses = &api.Error{Code: switchlog.CodeFileRefused, Message: "no"}
		}, switchlog.CodeFileRefused},
		"it refuses the one in place": {"1.0.0", func(_ *host, w *idleWait) { w.refuses = &api.Error{Code: switchlog.CodeFileRefused, Message: "no"} }, switchlog.CodeFileRefused},
		"the warden refuses": {"1.1.0", func(m *host, _ *idleWait) {
			m.warden.begin = func() *api.Error { return &api.Error{Code: "not_allowed", Message: "no"} }
		}, "not_allowed"},
		"the disk is too full": {"1.1.0", func(m *host, _ *idleWait) {
			m.converts(targetOK)
			m.cfg.SetSize = func(context.Context) (int64, error) { return 100, nil }
			m.cfg.FreeSpace = func(string) (int64, error) { return 1, nil }
		}, switchlog.CodeNoSpace},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, c.version)
			c.prepare(m, w)
			_, err := m.change()
			var e *outcome.SwitchError
			if !errors.As(err, &e) || e.Code != c.code || !e.Runs || e.From != "1.0.0" {
				t.Fatalf("it ended with %+v, %v", e, err)
			}
			w.stands(name)
			for _, v := range []string{"1.0.0", "1.0.5"} {
				if got := readText(t, m.lay.NestboxExe(v)); got != "nestbox program of "+v {
					t.Errorf("the program of %s is %q", v, got)
				}
			}
			if linked(m) != "1.0.0" || m.sh.count("systemctl --user stop") != 0 {
				t.Errorf("the link names %s; %q", linked(m), m.sh.calls)
			}
		})
	}
}

// While a job that may not be cut short keeps the switch back, the update that waits has its
// journal: its keeper may go on with it, and then the install begins anew with what it finds.
func TestTheUpdateThatWaitsKeepsItsJournalWhileAJobRuns(t *testing.T) {
	t.Parallel()
	for name, goesOn := range map[string]bool{"it waits on": false, "it goes on meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, "1.1.0")
			asks := 0
			begins := m.cfg.Warden
			m.cfg.Warden = answering{begins, func(req api.Request) (api.Response, bool) {
				if req.Op != hostswitch.OpSwitchBegin {
					return api.Response{}, false
				}
				if asks++; asks > 2 {
					return api.Response{}, false
				}
				return api.Response{OK: true, WaitingFor: "backup"}, true
			}}
			looks, err := 0, error(nil)
			m.goesOn(func() { _, err = m.change() }, func(time.Duration) {
				if looks++; looks <= 2 {
					w.stands("while the job runs")
				}
				_ = os.RemoveAll(m.lay.NestboxDir("1.1.0")) // a sweep: nothing names it meanwhile
				if looks == 2 && goesOn {
					w.j.Begin(switchlog.StageKeeper, m.clk.Now())
					w.writes()
				}
			})
			if goesOn {
				var e *outcome.SwitchError
				if !errors.As(err, &e) || e.Code != switchlog.CodeRunning || !strings.Contains(err.Error(), "a switch to nestbox 1.0.5 is under way (keeper)") {
					t.Errorf("it ended with %v", err)
				}
				if j := m.journal(); j.To != "1.0.5" || j.Stage != switchlog.StageKeeper || j.Result != nil {
					t.Errorf("the journal is %+v", j)
				}
				return
			}
			if err != nil || linked(m) != "1.1.0" {
				t.Errorf("the link names %s: %v", linked(m), err)
			}
			if n := strings.Count(m.warn.String(), "Waiting for "); n != 1 {
				t.Errorf("it says %d times what it waits for:\n%s", n, m.warn)
			}
		})
	}
}

// The update goes on in the moment the keeper is asked: the install looks anew. Where that
// has ended by then it goes from there, else it is refused as beside any switch.
func TestAnUpdateThatWaitsNoLongerIsLookedAtAnew(t *testing.T) {
	t.Parallel()
	for name, ends := range map[string]bool{"it is at the keeper": false, "it has ended": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, "1.1.0")
			w.before = func() {
				w.before = nil
				w.j.Begin(switchlog.StageKeeper, m.clk.Now())
				if ends {
					w.j.Begin(switchlog.StageDone, m.clk.Now())
					m.point("1.0.5")
					w.j.End(switchlog.OutcomeDone, "", "", m.clk.Now())
				}
			}
			begins := m.warden.begin
			m.warden.begin = func() *api.Error {
				if ends && len(w.asked) == 1 {
					w.asked = append(w.asked, "as usual")
					return m.keeperTakes()
				}
				return begins()
			}
			_, err := m.change()
			if ends {
				if j := m.journal(); err != nil || j.From != "1.0.5" || j.To != "1.1.0" || linked(m) != "1.1.0" {
					t.Errorf("%v, the journal is %+v", err, j)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "a switch to nestbox 1.0.5 is under way (keeper)") || m.journal().To != "1.0.5" {
				t.Errorf("%v, the journal is %+v", err, m.journal())
			}
		})
	}
}

// Without an answer of the warden install sees to it itself: the journal of the update that
// waits stands until its keeper has ended, and is that of the install before anything else is
// done. A stop that fails leaves the update to wait on, or starts nestbox again.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestWithoutTheWardenTheUpdateGivesWayOnceItsKeeperHasEnded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ refused, hangs, converts bool }{"it stops": {}, "a conversion": {converts: true},
		"the stop is refused": {refused: true}, "it does not end": {hangs: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, "1.1.0")
			m.cfg.Warden = &failingWarden{err: errors.New("no answer")}
			if c.converts {
				m.converts(targetOK)
			}
			stops := m.sh.onStop
			m.sh.onStop = func() {
				w.stands("before the keeper ended")
				if !c.hangs {
					stops()
				}
			}
			m.cfg.StopWait = 50 * time.Millisecond
			if c.refused {
				m.sh.fail["systemctl --user stop"] = errors.New("the bus is gone")
			}
			_, err := m.change()
			if !c.refused && !c.hangs {
				if j := m.journal(); err != nil || linked(m) != "1.1.0" || j.To != "1.1.0" || j.From != "1.0.0" {
					t.Errorf("%v, the journal is %+v\n%s", err, j, m.warn)
				}
				return
			}
			var e *outcome.SwitchError
			if !errors.As(err, &e) || !e.Runs || linked(m) != "1.0.0" || !m.sh.loaded {
				t.Errorf("it ended with %v, the link names %s, nestbox runs: %v", err, linked(m), m.sh.loaded)
			}
			w.stands("after the stop had failed")
		})
	}
}

// In a session whose warden does not answer the keeper that starts anew takes the install's
// switch; where the restart is not taken, the update waits on.
func TestInASessionTheRestartTakesThePlaceOfTheUpdate(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]bool{"taken": false, "not taken": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, "1.1.0")
			m.cfg.Warden = &failingWarden{err: errors.New("no answer")}
			m.cfg.Environ = append(m.cfg.Environ, "NESTBOX_ROLE=service")
			if fails {
				m.sh.fail["systemctl --user restart"] = errors.New("refused")
			}
			ended, err := m.change()
			if fails {
				if err == nil {
					t.Error("it is not told")
				}
				w.stands("after a refused restart")
				return
			}
			if j := m.journal(); err != nil || !ended || j.To != "1.1.0" || j.Driver != nil || j.Result != nil {
				t.Errorf("ended %v: %v; the journal is %+v", ended, err, j)
			}
		})
	}
}

// Ctrl+C before the keeper has the switch leaves the update to wait on, with its program
// where the install brought another build of that.
func TestAnInstallThatIsCancelledLeavesTheUpdateThatWaits(t *testing.T) {
	t.Parallel()
	m, w := waitsIdle(t, "1.0.5")
	m.setSelf("another build")
	ctx, cancel := context.WithCancel(context.Background())
	m.cfg.Warden = answering{m.cfg.Warden, func(req api.Request) (api.Response, bool) {
		if req.Op == hostswitch.OpSwitchBegin {
			cancel()
			return api.Fail(&api.Error{Code: api.CodeStarting, Message: "not yet"}), true
		}
		return api.Response{}, false
	}}
	if _, _, err := m.changing(ctx); err == nil {
		t.Fatal("it went on")
	}
	w.stands("after Ctrl+C")
	if got := readText(t, m.lay.NestboxExe("1.0.5")); got != "nestbox program of 1.0.5" || linked(m) != "1.0.0" {
		t.Errorf("the program is %q, the link names %s", got, linked(m))
	}
}

// Every other switch that another process drives keeps an install out as before.
func TestAnInstallIsRefusedBesideASwitchAtWork(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageWarden, switchlog.StageServices, switchlog.StageKeeper, switchlog.StageStart} {
		m, w := waitsIdle(t, "1.1.0")
		w.j.Begin(stage, m.clk.Now()) // an update now does not wait in its services
		w.writes()
		w.was = readText(t, w.path())
		_, err := m.change()
		if err == nil || !strings.Contains(err.Error(), "a switch to nestbox 1.0.5 is under way ("+stage+")") || len(w.asked) != 0 {
			t.Errorf("%s: %v, asked %q", stage, err, w.asked)
		}
		w.stands(stage)
	}
}

// answering is a warden of which does may answer a request in its place.
type answering struct {
	reach.Warden
	does func(req api.Request) (api.Response, bool)
}

func (w answering) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if r, ok := w.does(req); ok {
		return r, nil
	}
	return w.Warden.Call(ctx, req)
}

// The keeper's answer is lost where it ends the warden, also when it goes on with the
// update in that moment. Whose switch it took its journal says: only the install's own,
// with a driver, is the install's.
func TestALostAnswerIsNotTakenForAYes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		does func(m *host, w *idleWait)
		says string // the refusal; "" where the install goes through
		own  bool   // it stops nestbox itself
	}{
		"the keeper took it": {does: func(m *host, _ *idleWait) { _ = m.keeperTakes() }},
		"the update went on": {does: func(m *host, w *idleWait) {
			w.j.Begin(switchlog.StageKeeper, m.clk.Now())
			w.writes()
		}, says: "a switch to nestbox 1.0.5 is under way (keeper)"},
		"it noted the first service": {does: func(_ *host, w *idleWait) {
			w.j.Canary = &switchlog.Canary{Folder: "web", OK: true}
			w.writes()
		}, own: true},
		"it says nothing": {does: func(*host, *idleWait) {}, own: true},
	} {
		for _, inside := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", in a session"}[inside], func(t *testing.T) {
				t.Parallel()
				m, w := waitsIdle(t, "1.0.5")
				m.setSelf("another build")
				if inside {
					m.cfg.Environ = append(m.cfg.Environ, "NESTBOX_ROLE=service")
				}
				m.cfg.Warden = atCall{lost{m.cfg.Warden}, func(req api.Request) {
					if req.Op == hostswitch.OpSwitchBegin {
						c.does(m, w)
					}
				}}
				var err error
				m.goesOn(func() { _, err = m.change() }, nil)
				program := readText(t, m.lay.NestboxExe("1.0.5"))
				if c.says != "" {
					if err == nil || !strings.Contains(err.Error(), c.says) || program != "nestbox program of 1.0.5" || m.journal().ID != w.j.ID {
						t.Errorf("it ended with %v; the program is %q, the journal %+v", err, program, m.journal())
					}
					return
				}
				j := m.journal()
				if err != nil || j.ID == w.j.ID || program != "another build" || (j.Result == nil) != (inside && c.own) {
					t.Errorf("%v; the program is %q, the journal %+v", err, program, j)
				}
				if stopped := m.sh.count("systemctl --user stop") > 0; stopped != (c.own && !inside) {
					t.Errorf("install stopped nestbox itself: %v", stopped)
				}
				m.noneAside()
			})
		}
	}
}

// lost is a warden whose answer to a switch does not arrive.
type lost struct{ reach.Warden }

func (w lost) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if req.Op == hostswitch.OpSwitchBegin {
		return api.Response{}, errors.New("the connection was closed")
	}
	return w.Warden.Call(ctx, req)
}

// The keeper writes how the first service did in the moment it is asked, reads its own
// journal and refuses: it is asked again.
func TestTheKeeperIsAskedAgainWhereItHadWrittenItsJournal(t *testing.T) {
	t.Parallel()
	m, w := waitsIdle(t, "1.1.0")
	w.before = func() {
		w.before = nil
		w.j.Canary = &switchlog.Canary{Folder: "web", OK: true}
		w.writes()
	}
	if _, err := m.change(); err != nil || linked(m) != "1.1.0" || len(w.asked) != 2 {
		t.Errorf("%v, the link names %s, asked %q", err, linked(m), w.asked)
	}
}

// Of two installs without an answer that stop nestbox, the slower one finds the journal of
// the faster and leaves its switch alone.
func TestAnInstallThatStoppedNestboxFindsAnotherInstallsSwitch(t *testing.T) {
	t.Parallel()
	m, _ := waitsIdle(t, "1.1.0")
	m.cfg.Warden = &failingWarden{err: errors.New("no answer")}
	other := &switchlog.Journal{ID: "sw-20261212T090000Z-1.2.0", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.2.0",
		Set: "set-20261212T090000Z-1.0.0", Driver: &switchlog.Driver{PID: os.Getppid(), Run: "x"}}
	other.Begin(switchlog.StageConvert, m.clk.Now())
	procs := m.cfg.Procs.(*coretest.FakeProc)
	stops := m.sh.onStop
	m.sh.onStop = func() {
		stops()
		procs.Add(proc.Info{PID: os.Getppid(), UID: 1, Run: "x"})
		m.putJournal(other)
	}
	_, err := m.change()
	if err == nil || !strings.Contains(err.Error(), "a switch to nestbox 1.2.0 is under way (convert)") {
		t.Errorf("it ended with %v", err)
	}
	if j := m.journal(); j.ID != other.ID || j.Stage != switchlog.StageConvert || linked(m) != "1.0.0" {
		t.Errorf("the journal is %+v, the link names %s", j, linked(m))
	}
}

// An install that was killed while its journal stood in the other's place: the next one puts
// that back, a refused one too, while the keeper that waits runs on.
func TestTheNextInstallPutsTheJournalBackThatAKilledOnePutAside(t *testing.T) {
	t.Parallel()
	for name, refused := range map[string]bool{"it is taken": false, "it is refused": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, w := waitsIdle(t, "1.1.0")
			if err := os.Rename(w.path(), w.path()+".waiting"); err != nil {
				t.Fatal(err)
			}
			killed := &switchlog.Journal{ID: "sw-20261212T083000Z-1.0.9", Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, From: "1.0.0", To: "1.0.9"}
			killed.Begin(switchlog.StageKeeper, m.clk.Now())
			m.putJournal(killed)
			if refused {
				w.refuses = &api.Error{Code: switchlog.CodeFileRefused, Message: "no"}
			}
			var err error
			waited := m.goesOn(func() { _, err = m.change() }, nil)
			if waited > 30*time.Second || m.sh.count("systemctl --user stop") > 0 {
				t.Errorf("it waited %s; %q", waited, m.sh.calls)
			}
			if refused {
				if err == nil {
					t.Error("it is not told")
				}
				w.stands("after the refusal")
				return
			}
			if err != nil || linked(m) != "1.1.0" || w.asked[0] != "1.0.0 to 1.1.0, keeper" {
				t.Errorf("%v, the link names %s, asked %q", err, linked(m), w.asked)
			}
		})
	}
}

// An install that was killed while it stopped nestbox left the update's journal: the next
// one starts nestbox again, whatever comes of it.
func TestNestboxRunsAgainAfterAnInstallWasKilledWhileItStoppedIt(t *testing.T) {
	t.Parallel()
	m, _ := waitsIdle(t, "1.1.0")
	m.sh.onStop()
	m.sh.loaded, m.sh.onStop = false, nil
	m.cfg.Forms = func(context.Context) (config.DataForms, error) {
		return config.DataForms{State: config.DataTooNew, By: "2.0.0"}, nil
	}
	if _, err := m.change(); err == nil || !m.sh.loaded {
		t.Errorf("%v, nestbox runs: %v", err, m.sh.loaded)
	}
}

// A journal that cannot be written once nestbox has stopped leaves the update's: nestbox
// starts again and goes on with that.
func TestAFullDiskAfterTheStopLeavesTheUpdate(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes where the mode forbids it")
	}
	m, w := waitsIdle(t, "1.1.0")
	m.cfg.Warden = &failingWarden{err: errors.New("no answer")}
	state, stops := filepath.Dir(w.path()), m.sh.onStop
	m.sh.onStop = func() { stops(); _ = os.Chmod(state, 0o500) }
	m.sh.onLoad = func() { _ = os.Chmod(state, 0o700) }
	_, err := m.change()
	_ = os.Chmod(state, 0o700)
	var e *outcome.SwitchError
	if !errors.As(err, &e) || e.Code != switchlog.CodeNotRecorded || !e.Runs || !m.sh.loaded {
		t.Errorf("it ended with %+v, %v", e, err)
	}
	w.stands("after the failure")
}

// Ctrl+C holds over a new look at the host.
func TestCtrlCHoldsWhereTheInstallLooksAnew(t *testing.T) {
	t.Parallel()
	m, w := waitsIdle(t, "1.1.0")
	signals := make(chan os.Signal, 1)
	keys, stop := ctrlc.Watch(signals)
	defer stop()
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: &ctrlc.Writer{W: m.warn}, Keys: keys, Report: outcome.Report{Version: m.cfg.Version}}}
	w.before = func() {
		w.before = nil
		signals <- os.Interrupt
		for !st.HandOver.Pressed() {
			_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
		}
		w.j.Begin(switchlog.StageKeeper, m.clk.Now())
		w.j.End(switchlog.OutcomeDone, "", "", m.clk.Now())
		m.point("1.0.5")
	}
	_, err := st.ChangeVersion(context.Background())
	var e *outcome.SwitchError
	if !errors.As(err, &e) || e.Code != switchlog.CodeCancelled || linked(m) != "1.0.5" {
		t.Errorf("it ended with %v, the link names %s", err, linked(m))
	}
}
