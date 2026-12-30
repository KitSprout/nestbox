package keeper

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// trialOfUpdate is the trial's time of the automatic updates here.
const trialOfUpdate = 2 * time.Minute

// byItself is an automatic update without a conversion, handed on with its
// target placed and checked.
func byItself(j *switchlog.Journal) {
	j.Caller, j.Kind, j.Stage = switchlog.CallerAutomatic, switchlog.KindRolling, switchlog.StageWarden
	j.From, j.Trial = harnessVersion, &switchlog.Trial{Seconds: int(trialOfUpdate / time.Second)}
}

// askedFor is the same by the user.
func askedFor(j *switchlog.Journal) {
	byItself(j)
	j.Caller, j.Trial = switchlog.CallerUpdate, nil
}

// rolling is a keeper of the version before with two services that run.
type rolling struct {
	*harness
	execs chan execCall
	up    []ipc.ServiceProc
}

func startRolling(t *testing.T, l layout.Layout, tweak ...func(*Config)) *rolling {
	t.Helper()
	h, execs := switchKeeper(t, l, harnessVersion, "", tweak...)
	h.hello()
	return &rolling{h, execs, h.startAll("1", shSpec("a", sleepy), shSpec("b", sleepy))}
}

// newWarden waits for attempt n of the new version's warden and says its hello.
func (r *rolling) newWarden(n int) {
	r.t.Helper()
	r.attempt(n)
	r.sayHello("warden", switchTo)
}

// attempt waits until attempt n of the new version's warden runs.
func (r *rolling) attempt(n int) {
	r.t.Helper()
	r.waitRecord("switch.warden", attrs("attempt", itoa(n)))
	r.keeperHello()
	if got := r.wardenExes(); got[len(got)-1] != resolved(r.t, r.layout.NestboxExe(switchTo)) {
		r.t.Fatalf("the wardens started: %q", got)
	}
}

// toServices brings the switch j as far as its stage `services`.
func (r *rolling) toServices(change func(*switchlog.Journal)) *switchlog.Journal {
	r.t.Helper()
	r.mustSwitch(aSwitch(change))
	r.newWarden(1)
	if readJournal(r.t, r.layout).Caller == switchlog.CallerAutomatic {
		r.trialStands()
		r.clk.Advance(trialOfUpdate)
	}
	r.waitSwitchState(switchlog.StageServices, false)
	return readJournal(r.t, r.layout)
}

// trialStands waits until the warden was told when its trial ends.
func (h *harness) trialStands() *ipc.SwitchState {
	h.t.Helper()
	return h.waitFor("the end of the trial", func(m ipc.Message) bool {
		return m.Type == ipc.TypeSwitchState && !m.Switch.EndsAt.IsZero()
	}).Switch
}

func (r *rolling) proceed(id string) ipc.Message {
	r.t.Helper()
	return r.request(ipc.Message{Type: ipc.TypeSwitchProceed, ID: "go", SwitchID: id})
}

// wantReturned checks that the switch has gone back within this keeper: its own
// warden runs, no service was touched, and the link names what it named.
func (r *rolling) wantReturned(stage, code string, bad bool) *switchlog.Journal {
	r.t.Helper()
	j := r.waitResult(switchlog.OutcomeReturned, stage, code)
	if m := r.hello(); m.Version != harnessVersion {
		r.t.Errorf("the keeper that goes on: %+v", m)
	}
	own := ownExe(r.t)
	eventually(r.t, "the record of its own warden", func() bool { // written after the hello, which is there before
		got := r.wardenExes()
		return got[len(got)-1] == own
	})
	mustAlive(r.t, "after the way back", r.up...)
	if resolved(r.t, r.layout.Bin()) != ownExe(r.t) || len(r.execs) != 0 {
		r.t.Error("bin/nestbox or the keeper has changed")
	}
	if j.Result.AgainstVersion() != bad {
		r.t.Errorf("it says that the version does not run here: %v, want %v", !bad, bad)
	}
	return j
}

// noted are the lines of the log of the switches, as "stage", "fail stage code"
// and "end outcome".
func noted(t *testing.T, l layout.Layout) []string {
	t.Helper()
	b, err := os.ReadFile(l.SwitchLog())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		r, err := logx.Decode([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		switch r.Op {
		case "switch.stage":
			out = append(out, r.Attr("stage"))
		case "switch.fail":
			out = append(out, "fail "+r.Attr("stage")+" "+r.Code)
		case "switch.end":
			out = append(out, "end "+r.Attr("outcome"))
		}
	}
	return out
}

// An automatic update from its hand-over to its end: the new warden is on trial
// while the services run on, the services are waited for however long that takes,
// and the new version's keeper is on trial once more before the link moves.
//
//gate:slow runs two keepers with real wardens and services one after another
func TestAnAutomaticUpdateGoesThroughItsStages(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l)
	r.mustSwitch(aSwitch(byItself))
	r.attempt(1)
	if a := r.request(ipc.Message{Type: ipc.TypeSetState, ID: "early"}); a.OK {
		t.Error("a new warden was obeyed before its hello")
	}
	r.sayHello("warden", harnessVersion)
	r.waitRecord("switch.hello", func(r record) bool { return r.Code == "hello_not_counted" })
	r.sayHello("warden", switchTo)
	st := r.trialStands()
	j := readJournal(t, l)
	if st.Stage != switchlog.StageWarden || st.Attempts != 1 || !j.Trial.EndsAt.Equal(st.EndsAt) || !reflect.DeepEqual(j.Driver, ownDriver()) {
		t.Errorf("the warden was told %+v, the journal says %+v", st, j.Trial)
	}
	r.clk.Advance(trialOfUpdate - time.Second)
	if s := readJournal(t, l).Stage; s != switchlog.StageWarden {
		t.Errorf("a second before the end of the trial: %s", s)
	}
	r.clk.Advance(time.Second)
	r.waitSwitchState(switchlog.StageServices, false)
	j = readJournal(t, l)
	if !j.WaitsIdle() || j.WaitingFor.Folders != nil || j.Trial.Attempts != 0 || j.Trial.EndsAt != nil || j.Trial.Seconds == 0 {
		t.Errorf("the journal while the services are waited for: %+v, %+v", j.WaitingFor, j.Trial)
	}

	r.clk.Advance(5 * 24 * time.Hour)
	for _, id := range []string{"", "another"} {
		if a := r.proceed(id); a.OK || a.Code != ipc.CodeNoProceed {
			t.Errorf("the word for the switch %q: %+v", id, a)
		}
	}
	// A warden that ends here starts again, as the new version's.
	r.endWarden()
	if m := r.keeperHello(); m.KnownGoodWarden != harnessVersion {
		t.Errorf("the hello names the known-good warden %s", m.KnownGoodWarden)
	}
	r.sayHello("warden", switchTo)
	r.waitSwitchState(switchlog.StageServices, false)
	if got := r.wardenExes(); !slices.Equal(got[1:], []string{resolved(t, l.NestboxExe(switchTo)), resolved(t, l.NestboxExe(switchTo))}) {
		t.Errorf("the wardens started: %q", got)
	}
	if a := r.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", OK: true}}); !a.OK {
		t.Errorf("the first service: %+v", a)
	}
	if j := readJournal(t, l); j.Stage != switchlog.StageServices || j.Canary == nil || !j.Canary.OK || !j.WaitsIdle() {
		t.Errorf("after the first service: %+v", j)
	}
	mustAlive(t, "before the keepers change", r.up...)
	if a := r.proceed(j.ID); !a.OK {
		t.Fatalf("the word that all are idle: %+v", a)
	}
	c := r.waitExec(r.execs, l.NestboxExe(switchTo))
	if j := c.journal; j.Stage != switchlog.StageKeeper || j.WaitingFor != nil || j.Trial.Attempts != 1 || len(c.state.Services) != 0 {
		t.Errorf("at the hand-over: %+v, %+v", j, j.Trial)
	}

	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h1"})
	if a := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", OK: true}}); !a.OK {
		t.Fatalf("the first service: %+v", a)
	}
	h.clk.Advance(trialOfUpdate - time.Second)
	h.healthKnownGood("h2", harnessVersion)
	if j := readJournal(t, l); j.Stage != switchlog.StageStart || j.Trial.EndsAt == nil || resolved(t, l.Bin()) != ownExe(t) {
		t.Errorf("a second before the end of the second trial: %+v, %+v", j, j.Trial)
	}
	h.clk.Advance(time.Second)
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h3"})
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
	want := []string{"warden", "services", "keeper", "start", "done", "end done"}
	eventually(t, "the last line", func() bool { return len(noted(t, l)) >= len(want) })
	if got := noted(t, l); !slices.Equal(got, want) {
		t.Errorf("the log of the switches: %q", got)
	}
}

// An update asked for has no trial: the services are on their way once the new
// warden has said its hello, and the start ends with the first service.
func TestAnUpdateAskedForWaitsForNoTrial(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l)
	j := r.toServices(func(j *switchlog.Journal) {
		askedFor(j)
		j.AskedBy = &switchlog.Asker{Type: switchlog.AskedBySession, Folder: "a"} // nothing of it ends here
		j.Trial = &switchlog.Trial{Seconds: 3600}
	})
	if j.WaitingFor != nil || j.Trial.EndsAt != nil {
		t.Errorf("the journal: %+v, %+v", j.WaitingFor, j.Trial)
	}
	if a := r.proceed(j.ID); !a.OK {
		t.Fatal(a.Error)
	}
	r.waitExec(r.execs, l.NestboxExe(switchTo))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{OK: true}})
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
}

// untried is an automatic update whose trial is turned off.
func untried(j *switchlog.Journal) {
	byItself(j)
	j.Trial = nil
}

// With the trial turned off an automatic update waits for no time either, but for the idle
// services as always: the link moves with the first health that the new keeper answers.
func TestAnAutomaticUpdateWithoutATrialGoesOnAtTheFirstWord(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l)
	r.mustSwitch(aSwitch(untried))
	r.newWarden(1)
	r.waitSwitchState(switchlog.StageServices, false)
	j := readJournal(t, l)
	if !j.WaitsIdle() || j.Trial.EndsAt != nil {
		t.Errorf("the journal: %+v, %+v", j.WaitingFor, j.Trial)
	}
	if a := r.proceed(j.ID); !a.OK {
		t.Fatal(a.Error)
	}
	r.waitExec(r.execs, l.NestboxExe(switchTo))
	h, _ := nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", OK: true}})
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) {
		t.Errorf("bin/nestbox names %s", got)
	}
}

// Each way in which the new warden fails: it is tried as often as the switch
// has attempts, then the warden before runs again. No service stops.
//
//gate:slow runs real wardens and services as processes through several starts
func TestANewWardenThatFails(t *testing.T) {
	t.Parallel()
	full := func(r *rolling) (room func()) { // nothing can be written into the folder of the journal
		dir := filepath.Dir(r.layout.SwitchJournal())
		if err := os.Chmod(dir, 0o500); err != nil {
			r.t.Fatal(err)
		}
		return func() { _ = os.Chmod(dir, 0o700) }
	}
	for name, tc := range map[string]struct {
		fail   func(r *rolling, n int)
		detail string
		code   string
		once   bool // however many attempts there are
	}{
		"no hello": {fail: func(r *rolling, n int) {
			r.attempt(n)
			r.clk.Advance(wardenHelloTimeout)
		}, detail: "the warden said no hello within 1m0s"},
		"it ends at once": {fail: func(r *rolling, n int) {
			r.attempt(n)
			r.endWarden()
		}, detail: "the warden ended before its hello: exit status 0"},
		"its file": {fail: func(r *rolling, n int) {
			if n == 1 {
				r.attempt(n)
				if err := os.Rename(r.layout.NestboxExe(switchTo), r.layout.NestboxExe(switchTo)+".gone"); err != nil {
					r.t.Fatal(err)
				}
				r.endWarden()
			}
		}, code: switchlog.CodeFileRefused, detail: "the executable of version " + switchTo + " is refused: missing"},
		"a full disk": {fail: func(r *rolling, n int) {
			r.attempt(n)
			room := full(r)
			r.sayHello("warden", switchTo)
			if readJournal(r.t, r.layout).Caller == switchlog.CallerAutomatic {
				r.trialStands()
				r.clk.Advance(trialOfUpdate)
			}
			r.waitRecord("switch.end", nil)
			room()
			r.untilResult() // written once there is room
		}, code: switchlog.CodeNotRecorded, detail: "the stage services could not be written down", once: true},
	} {
		for caller, change := range map[string]func(*switchlog.Journal){"by itself": byItself, "by itself without a trial": untried, "asked for": askedFor} {
			if caller == "by itself without a trial" && name != "no hello" {
				continue // nothing of the trial is in these
			}
			if name == "its file" && caller == "asked for" {
				continue // its one attempt is refused before anything ends
			}
			t.Run(name+", "+caller, func(t *testing.T) {
				t.Parallel()
				if tc.code == switchlog.CodeNotRecorded && os.Getuid() == 0 {
					t.Skip("the superuser writes everywhere")
				}
				attempts := attemptLimit(aSwitch(change))
				if tc.once {
					attempts = 1
				}
				r := startRolling(t, switchHost(t))
				r.mustSwitch(aSwitch(change))
				for n := 1; n <= attempts; n++ {
					tc.fail(r, n)
					if n < attempts {
						r.waitRecords("switch.retry", n)
						mustAlive(t, "between two attempts", r.up...)
						r.clk.Advance(r.retry(n))
					}
				}
				code := tc.code
				if code == "" {
					code = switchlog.CodeStartFailed
				}
				j := r.wantReturned(switchlog.StageWarden, code, code != switchlog.CodeNotRecorded)
				if !strings.Contains(j.Result.Detail, tc.detail) || !tc.once && (j.Trial.Attempts != attempts || len(j.Trial.Failures) != attempts) {
					t.Errorf("the end: %+v, %+v", j.Result, j.Trial)
				}
				if tc.code == switchlog.CodeFileRefused {
					if m := r.waitMsg(ipc.TypePendingRecords); m.Records[0].Kind != ipc.RecordWardenFileRefused || !strings.HasPrefix(m.Records[0].Detail, "missing") {
						t.Errorf("the records: %+v", m.Records)
					}
				}
			})
		}
	}
}

// A warden that ends within its trial has failed, one that asked for its end has
// not.
func TestTheTrialOfANewWarden(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l)
	r.mustSwitch(aSwitch(byItself))
	r.newWarden(1)
	r.trialStands()
	if a := r.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "end"}); !a.OK {
		t.Fatal(a.Error)
	}
	r.clk.Advance(time.Minute)
	r.endWarden()
	r.keeperHello()
	r.sayHello("warden", switchTo)
	if st := r.trialStands(); st.Attempts != 1 || !st.EndsAt.Equal(switchlog.At(r.clk.Now().Add(trialOfUpdate)).Time) {
		t.Errorf("after an end it asked for: %+v", st)
	}
	r.endWarden()
	r.waitRecords("switch.retry", 1)
	r.clk.Advance(r.retry(1))
	r.attempt(2)
	if j := readJournal(t, l); j.Trial.Attempts != 2 || j.Trial.EndsAt != nil || j.Trial.Failures[0].Detail != "the warden ended before the trial of 2m was over: exit status 0" {
		t.Errorf("after an end within the trial: %+v", j.Trial)
	}
	r.waitWaiters(1, "the hello")
	r.clk.Advance(wardenHelloTimeout)
	r.waitRecords("switch.retry", 2)
	r.clk.Advance(r.retry(2))
	r.newWarden(3)
	r.trialStands()
	r.clk.Advance(trialOfUpdate)
	r.waitSwitchState(switchlog.StageServices, false)
	mustAlive(t, "after three attempts", r.up...)
}

// What fails while the services restart brings the version before back at once.
func TestAFailureWhileTheServicesRestart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fail   func(r *rolling, id string)
		code   string
		detail string
		bad    bool
	}{
		"the first service": {func(r *rolling, _ string) {
			r.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", Reason: "never registered"}})
		}, switchlog.CodeStartFailed, "the service of a did not come online: never registered", true},
		"the file of the warden": {func(r *rolling, _ string) {
			exe := r.layout.NestboxExe(switchTo)
			if err := os.Rename(exe, exe+".gone"); err != nil {
				r.t.Fatal(err)
			}
			r.endWarden()
		}, switchlog.CodeFileRefused, "is refused: missing", true},
		"a full disk": {func(r *rolling, id string) {
			dir := filepath.Dir(r.layout.SwitchJournal())
			if err := os.Chmod(dir, 0o500); err != nil {
				r.t.Fatal(err)
			}
			if a := r.proceed(id); a.OK || a.Code != switchlog.CodeNotRecorded {
				r.t.Errorf("the word that cannot be written down: %+v", a)
			}
			r.waitRecord("switch.end", nil)
			_ = os.Chmod(dir, 0o700)
			r.untilResult()
		}, switchlog.CodeNotRecorded, "the stage keeper could not be written down", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.code == switchlog.CodeNotRecorded && os.Getuid() == 0 {
				t.Skip("the superuser writes everywhere")
			}
			r := startRolling(t, switchHost(t))
			j := r.toServices(byItself)
			tc.fail(r, j.ID)
			if j := r.wantReturned(switchlog.StageServices, tc.code, tc.bad); !strings.Contains(j.Result.Detail, tc.detail) {
				t.Errorf("the end: %+v", j.Result)
			}
		})
	}
}

// On the way back nothing that the ending warden still says counts: neither that
// the services are done, nor another switch, nor a second word on the first
// service.
func TestNothingBeginsOnTheWayBackFromTheServices(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	placeWarden(t, l, "0.6.0")
	r := startRolling(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") })
	r.mustSwitch(aSwitch(askedFor))
	r.waitWaiters(1, "the end of the old warden")
	r.clk.Advance(ipc.StopGrace) // it is killed
	r.newWarden(1)
	r.waitSwitchState(switchlog.StageServices, false)
	id := readJournal(t, l).ID
	canary := ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", Reason: "never registered"}}
	r.request(canary)
	if a := r.proceed(id); a.OK {
		t.Error("the keepers would change on the way back")
	}
	if a := r.request(canary); a.OK {
		t.Error("the first service is judged once more")
	}
	if a := r.sendSwitch(aSwitch(func(j *switchlog.Journal) { askedFor(j); j.ID, j.To = "sw-other", "0.6.0" })); a.OK || a.Code != switchlog.CodeRunning {
		t.Errorf("another switch on the way back: %+v", a)
	}
	r.clk.Advance(ipc.StopGrace)
	if j := r.wantReturned(switchlog.StageServices, switchlog.CodeStartFailed, true); j.ID != id {
		t.Errorf("the switch that ended: %+v", j)
	}
}

// Another switch takes the place of one that waits for idle folders, and of no
// other; what fails then leads to the version bin/nestbox names. A refused one
// leaves the switch that waits as it was.
//
//gate:slow runs several keepers with real wardens and services
func TestAnotherSwitchTakesThePlaceOfOneThatWaits(t *testing.T) {
	t.Parallel()
	const newer = "0.6.0"
	next := func(change func(*switchlog.Journal)) *switchlog.Journal {
		j := aSwitch(change)
		j.ID, j.To, j.From = "sw-20261119T080000Z-"+newer, newer, switchTo // as the warden of the version on trial would write it
		return j
	}
	t.Run("an install", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		placeWarden(t, l, newer)
		r := startRolling(t, l)
		r.toServices(byItself)
		r.mustSwitch(next(func(j *switchlog.Journal) {
			byInstall(j)
			j.Kind, j.Stage = switchlog.KindRolling, switchlog.StageKeeper
		}))
		if j := r.waitExec(r.execs, l.NestboxExe(newer)).journal; j.To != newer || j.From != harnessVersion {
			t.Errorf("the switch that goes on: %+v", j)
		}
	})
	t.Run("the same version", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		r := startRolling(t, l)
		r.toServices(byItself)
		r.mustSwitch(aSwitch(func(j *switchlog.Journal) {
			byInstall(j)
			j.ID, j.Kind, j.Stage = "sw-20261119T080000Z-"+switchTo, switchlog.KindRolling, switchlog.StageKeeper
		}))
		r.waitExec(r.execs, l.NestboxExe(switchTo))
	})
	t.Run("an update whose warden fails", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		fw := placeWarden(t, l, newer)
		fw.setMode(t, "exit")
		r := startRolling(t, l)
		r.toServices(byItself)
		r.mustSwitch(next(askedFor))
		j := r.wantReturned(switchlog.StageWarden, switchlog.CodeStartFailed, true)
		if j.To != newer || j.From != harnessVersion || fw.starts(t) != 1 {
			t.Errorf("the switch that failed: %+v", j)
		}
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		r := startRolling(t, l)
		waits := r.toServices(byItself)
		for name, tc := range map[string]struct {
			j    *switchlog.Journal
			code string
		}{
			"a version that is not there": {next(askedFor), switchlog.CodeFileRefused},
			"another by itself":           {aSwitch(func(j *switchlog.Journal) { byItself(j); j.ID = "sw-other" }), switchlog.CodeRunning},
			"one that has ended":          {next(func(j *switchlog.Journal) { j.End(switchlog.OutcomeDone, "", "", time.Unix(0, 0)) }), switchlog.CodeNotRecorded},
		} {
			if a := r.sendSwitch(tc.j); a.OK || a.Code != tc.code {
				t.Errorf("%s: %+v", name, a)
			}
			if got := readJournal(t, l); !reflect.DeepEqual(got, waits) {
				t.Errorf("%s: the switch that waits is now %+v, was %+v", name, got, waits)
			}
		}
		mustAlive(t, "after the refusals", r.up...)
		if a := r.proceed(waits.ID); !a.OK {
			t.Errorf("the switch that waited does not go on: %+v", a)
		}
		r.waitExec(r.execs, l.NestboxExe(switchTo))
	})
	t.Run("on trial", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		placeWarden(t, l, newer)
		r := startRolling(t, l)
		r.mustSwitch(aSwitch(byItself))
		r.newWarden(1)
		r.trialStands()
		if a := r.sendSwitch(next(askedFor)); a.OK || a.Code != switchlog.CodeRunning {
			t.Errorf("a switch beside a trial: %+v", a)
		}
		if j := readJournal(t, l); j.To != switchTo || j.Stage != switchlog.StageWarden {
			t.Errorf("the journal: %+v", j)
		}
	})
}

// A keeper that is asked to stop, or was cut off, while a new warden is on trial
// goes on from there when it starts again; while the
// services restarted it is none, and the process is handed on at once, since no
// service runs.
//
//gate:slow runs several keepers with real wardens and services
func TestAStopWhileAnUpdateIsUnderWay(t *testing.T) {
	t.Parallel()
	t.Run("the trial of the warden", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		r := startRolling(t, l)
		r.mustSwitch(aSwitch(byItself))
		r.newWarden(1)
		r.trialStands()
		r.stop()
		if j := readJournal(t, l); j.Result != nil || j.Stage != switchlog.StageWarden || j.Trial.Attempts != 1 {
			t.Fatalf("the journal left: %+v, %+v", j, j.Trial)
		}
		h, execs := switchKeeper(t, l, harnessVersion, "")
		r = &rolling{h, execs, nil}
		r.newWarden(2)
		if st := r.trialStands(); st.Attempts != 2 {
			t.Errorf("the warden was told %+v", st)
		}
		if f := readJournal(t, l).Trial.Failures; len(f) != 1 || f[0].Code != switchlog.CodeCutOff || f[0].Stage != switchlog.StageWarden {
			t.Errorf("the failures: %+v", f)
		}
		r.clk.Advance(trialOfUpdate)
		r.waitSwitchState(switchlog.StageServices, false)
		r.waitRecord("service.start", nil) // they do not wait for a warden that asks for nothing
	})
	// One that the user asked for has one attempt, and a cut takes none of it: the host goes
	// down, and the update goes on. That it goes back at the second cut another test has.
	t.Run("of one asked for", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		r := startRolling(t, l)
		r.mustSwitch(aSwitch(askedFor))
		r.attempt(1) // it has not said its hello
		r.stop()
		h, execs := switchKeeper(t, l, harnessVersion, "")
		r = &rolling{h, execs, nil}
		r.newWarden(2)
		r.waitSwitchState(switchlog.StageServices, false)
		if j := readJournal(t, l); j.Result != nil || j.Trial.Attempts != 0 || len(j.Trial.Failures) != 0 {
			t.Errorf("the journal: %+v, %+v", j, j.Trial)
		}
	})
	t.Run("the services", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		r := startRolling(t, l)
		r.toServices(byItself)
		r.stop()
		for range trialFailLimit { // shut down each evening
			j := readJournal(t, l)
			if j.Result != nil || j.Stage != switchlog.StageServices || j.Trial.Attempts != 0 {
				t.Fatalf("the journal left: %+v, %+v", j, j.Trial)
			}
		}
		found := findSwitch(t, l, harnessVersion)
		if found.exec == nil || found.exec.argv[0] != l.NestboxExe(switchTo) || found.exec.journal.Trial.Attempts != 1 {
			t.Errorf("the keeper that starts next: %+v", found)
		}
	})
	t.Run("handed on, not begun", func(t *testing.T) {
		t.Parallel()
		l := switchHost(t)
		writeJournal(t, l, aSwitch(byItself))
		h, execs := switchKeeper(t, l, harnessVersion, "")
		r := &rolling{h, execs, nil}
		r.newWarden(1)
		r.trialStands()
	})
}

// Services that a keeper has started because it could not read the journal are
// not stopped once it can: they are waited for as before.
func TestServicesThatRunAreWaitedForWhenTheJournalCanBeRead(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser reads everything")
	}
	for _, stage := range []string{switchlog.StageServices, switchlog.StageKeeper} {
		t.Run(stage, func(t *testing.T) { t.Parallel(); servicesAreWaitedFor(t, stage) })
	}
}

func servicesAreWaitedFor(t *testing.T, stage string) {
	l := switchHost(t)
	writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { byItself(j); j.Stage, j.Driver, j.Trial.Attempts = stage, goneDriver(), 1 }))
	if err := os.Chmod(l.SwitchJournal(), 0); err != nil {
		t.Fatal(err)
	}
	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.waitRecord("switch.journal", nil)
	h.clk.Advance(keeperWardenWait)
	h.waitRecord("service.start", nil)
	if err := os.Chmod(l.SwitchJournal(), 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the switch found", func() bool {
		h.clk.Advance(h.retry(3))
		return len(h.findRecords("switch.found", nil)) > 0
	})
	h.keeperHello()
	h.sayHello("warden", switchTo)
	h.waitSwitchState(switchlog.StageServices, false)
	j := readJournal(t, l)
	if !j.WaitsIdle() || len(execs) != 0 || len(h.findRecords("service.exit", nil)) != 0 {
		t.Errorf("the journal: %+v, handed on: %d", j, len(execs))
	}
	if a := h.request(ipc.Message{Type: ipc.TypeSwitchProceed, ID: "go", SwitchID: j.ID}); !a.OK {
		t.Error(a.Error)
	}
	if c := h.waitExec(execs, l.NestboxExe(switchTo)); c.journal.Trial.Attempts != 2 {
		t.Errorf("the attempts at the hand-over: %+v", c.journal.Trial)
	}
}

// The second trial, that of the new version's keeper: what ends it, and what
// does not.
func TestTheTrialOfANewKeeperInItsStart(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*harness, chan execCall) {
		l := switchHost(t)
		writeJournal(t, l, aSwitch(func(j *switchlog.Journal) {
			byItself(j)
			handedOver(j)
			j.Trial.Attempts = 1
		}))
		h, execs := nextKeeper(t, l)
		h.keeperHello()
		h.helloTo()
		return h, execs
	}
	canary := func(h *harness) {
		h.t.Helper()
		if a := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{OK: true}}); !a.OK {
			h.t.Fatal(a.Error)
		}
	}
	health := func(h *harness) { h.t.Helper(); h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}) }
	failed := func(t *testing.T, h *harness, execs chan execCall, detail string) {
		t.Helper()
		c := h.waitExec(execs, ownExe(t)) // this keeper once more
		if j := c.journal; j.Result != nil || j.Trial.Attempts != 2 || j.Trial.Failures[0].Detail != detail {
			t.Errorf("the attempt that failed: %+v", j.Trial)
		}
	}
	t.Run("the first service comes late", func(t *testing.T) {
		t.Parallel()
		h, _ := start(t)
		health(h)
		h.clk.Advance(trialOfUpdate)
		health(h)
		canary(h)
		h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	})
	t.Run("no health", func(t *testing.T) {
		t.Parallel()
		h, execs := start(t)
		health(h)
		canary(h)
		if a := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c2", Canary: &ipc.SwitchCanary{}}); a.OK {
			t.Error("a second word on the first service counts")
		}
		h.waitWaiters(3, "the health, its watch, the warden's desired state")
		h.clk.Advance(trialOfUpdate + newKeeperHealthWithin)
		failed(t, h, execs, "the warden asked for no health within 5m of the end of the trial")
	})
	t.Run("the warden ends", func(t *testing.T) {
		t.Parallel()
		h, execs := start(t)
		canary(h)
		health(h)
		h.endWarden()
		failed(t, h, execs, "the warden ended before the trial of 2m was over: exit status 0")
	})
	t.Run("the warden asks for its end", func(t *testing.T) {
		t.Parallel()
		h, _ := start(t)
		health(h)
		canary(h)
		h.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "end"})
		h.endWarden()
		h.keeperHello()
		h.sayHello("warden", switchTo)
		h.waitRecords("switch.hello", 2)
		h.waitWaiters(3, "the health, its watch, the warden's desired state")
		h.clk.Advance(trialOfUpdate)
		health(h)
		h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	})
}

// With real processes: the keeper is killed while the new warden is on trial,
// while the services restart and in the new version's start, and the system
// service manager starts the one that bin/nestbox names each time. The update
// goes on from where it was, and what the killed one left running is ended.
//
//gate:slow runs real keeper processes one after another
func TestAnUpdateWhoseKeeperIsKilledInEachStage(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	if err := os.Remove(l.Bin()); err != nil { // the harness makes it
		t.Fatal(err)
	}
	h, svc := startChildHarness(t, l)
	h.hello()
	specs := []ipc.LaunchSpec{shSpec("a", sleepy)}
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "1", Specs: specs})
	first := h.waitState("a", ipc.StateRunning)
	h.mustSwitch(aSwitch(byItself))
	cut := func(left ipc.ServiceProc, version string) {
		t.Helper()
		if err := svc.kill(); err != nil {
			t.Fatal(err)
		}
		_ = svc.waitExit()
		svc.start()
		if m := h.keeperHello(); m.Version != version {
			t.Fatalf("hello from the keeper %s, want %s", m.Version, version)
		}
		if alive(left) {
			t.Error("what the killed keeper left still runs")
		}
	}
	h.keeperHello() // the new version's warden, which says nothing yet
	mustAlive(t, "while the new warden is on trial", first)
	cut(first, harnessVersion)
	h.sayHello("warden", switchTo)
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: "2", Specs: specs})
	second := h.waitState("a", ipc.StateRunning)
	h.trialStands()
	h.pass(trialOfUpdate)
	h.waitSwitchState(switchlog.StageServices, false)
	cut(second, switchTo) // no service runs, so nothing is waited for
	if j := readJournal(t, l); j.Stage != switchlog.StageStart || j.Trial.Attempts != 1 || len(j.Trial.Failures) != 0 {
		t.Errorf("the journal in the first start: %+v, %+v", j, j.Trial)
	}
	cut(ipc.ServiceProc{}, switchTo)
	if j := readJournal(t, l); j.Trial.Attempts != 2 || len(j.Trial.Failures) != 1 || j.Trial.Failures[0].Code != switchlog.CodeCutOff {
		t.Errorf("the journal in the second start: %+v", j.Trial)
	}
	h.sayHello("warden", switchTo)
	if a := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{OK: true}}); !a.OK {
		t.Fatal(a.Error)
	}
	h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"}) // from the first on the trial counts
	h.pass(trialOfUpdate)
	eventually(t, "the end of the second trial", func() bool {
		h.request(ipc.Message{Type: ipc.TypeHealth, ID: "h"})
		return readJournal(t, l).Result != nil
	})
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	var versions []string
	for _, s := range keeperStarts(t, l) {
		_, v, _ := strings.Cut(s, " ")
		versions = append(versions, v)
	}
	if want := []string{harnessVersion, harnessVersion, harnessVersion, switchTo, harnessVersion, switchTo}; !slices.Equal(versions, want) {
		t.Errorf("the keepers started: %q", versions)
	}
	if got, _ := os.Readlink(l.Bin()); got != l.NestboxExe(switchTo) || !svc.running() {
		t.Errorf("bin/nestbox names %s, the keeper runs: %v", got, svc.running())
	}
}

// What the warden said just before its process ended is read after that end. It
// begins what it asks for, and no second warden beside the one that follows.
func TestTheLastWordOfAWardenStartsNoSecondOne(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stage string
		said  ipc.Message
		after string // the stage then
	}{
		"the first service failed": {switchlog.StageServices, ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a"}}, switchlog.StageServices},
		"its hello":                {switchlog.StageWarden, ipc.Message{Type: ipc.TypeHello, Program: "warden", Version: switchTo}, switchlog.StageServices},
	} {
		k, clk := quietKeeper(switchHost(t))
		sink := &logtest.Sink{}
		k.log = logx.New(sink, clk, nil, "keeper")
		k.sw.now = k.newSwitching(aSwitch(func(j *switchlog.Journal) { askedFor(j); j.Stage, j.Trial = tc.stage, &switchlog.Trial{Attempts: 1} }))
		k.sw.now.fresh, k.sw.now.hello = true, tc.stage == switchlog.StageServices
		b, err := ipc.Encode(tc.said)
		if err != nil {
			t.Fatal(err)
		}
		k.wardenMsgs, k.wardenExit = make(chan []byte, 1), make(chan error)
		k.wardenMsgs <- b
		k.wardenEnded(nil)
		tried := 0
		for _, r := range sink.Records() {
			if r.Op == "warden.start" || r.Op == "switch.warden" || r.Op == "warden.file_refused" {
				tried++
			}
		}
		want := 0 // the way back starts one once the data is seen to
		if tc.stage == switchlog.StageWarden {
			want = 1
		}
		if s := k.sw.now; s == nil || s.j.Stage != tc.after || tried != want {
			t.Errorf("%s: %d wardens were to start, want %d; the switch: %+v", name, tried, want, s)
		}
		k.stopSwitch()
	}
}

// A warden whose connection is gone before its hello is read ends no keeper, and
// what was noted for it stays for the next one.
func TestAHelloWithoutItsConnection(t *testing.T) {
	t.Parallel()
	k, _ := quietKeeper(newLayout(t))
	k.st.PendingRecords = []ipc.Record{{Kind: ipc.RecordRolledBack}}
	b, err := ipc.Encode(ipc.Message{Type: ipc.TypeHello, Program: "warden", Version: harnessVersion})
	if err != nil {
		t.Fatal(err)
	}
	k.onWardenMessage(b)
	if len(k.st.PendingRecords) != 1 {
		t.Error("what was noted is gone")
	}
}

// A new warden is not started when its attempt cannot be written down.
func TestAnAttemptThatCannotBeWrittenDownIsNotMade(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser writes everywhere")
	}
	l := switchHost(t)
	r := startRolling(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") })
	r.mustSwitch(aSwitch(byItself))
	r.waitWaiters(1, "the end of the old warden")
	dir := filepath.Dir(l.SwitchJournal())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(ipc.StopGrace)
	r.waitRecord("switch.end", nil)
	_ = os.Chmod(dir, 0o700)
	r.untilResult()
	r.wantReturned(switchlog.StageWarden, switchlog.CodeNotRecorded, false)
	if len(r.findRecords("switch.warden", nil)) != 0 {
		t.Error("a new warden was started")
	}
}

// A take-over that cannot be written down leaves the switch that waits, whose
// journal is put back as soon as there is room.
func TestATakeOverThatCannotBeWrittenDown(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser writes everywhere")
	}
	l := switchHost(t)
	placeWarden(t, l, "0.6.0")
	r := startRolling(t, l)
	waits := r.toServices(byItself)
	writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { askedFor(j); j.ID, j.To = "sw-other", "0.6.0" }))
	dir := filepath.Dir(l.SwitchJournal())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	a := r.request(ipc.Message{Type: ipc.TypeSwitch, ID: "sw", Journal: l.SwitchJournal()})
	_ = os.Chmod(dir, 0o700)
	if a.OK || a.Code != switchlog.CodeNotRecorded {
		t.Fatalf("the take-over: %+v", a)
	}
	r.waitWaiters(1, "the next try")
	r.clk.Advance(r.retry(1))
	eventually(t, "the journal put back", func() bool { return readJournal(t, l).ID == waits.ID })
	if a := r.proceed(waits.ID); !a.OK {
		t.Errorf("the switch that waited does not go on: %+v", a)
	}
	r.waitExec(r.execs, l.NestboxExe(switchTo))
}

// A new warden that says its hello once its time is over, and one that asks for
// another switch before its hello, change nothing.
func TestWhatANewWardenSaysTooLateOrTooEarly(t *testing.T) {
	t.Parallel()
	l := switchHost(t)
	r := startRolling(t, l, func(c *Config) { c.WardenEnv = append(c.WardenEnv, "NESTBOX_HELPER_IGNORE_TERM=1") })
	r.mustSwitch(aSwitch(byItself))
	r.waitWaiters(1, "the end of the old warden")
	r.clk.Advance(ipc.StopGrace)
	r.attempt(1)
	id := readJournal(t, l).ID
	if a := r.sendSwitch(aSwitch(func(j *switchlog.Journal) { askedFor(j); j.ID = "sw-other" })); a.OK || a.Code != switchlog.CodeRunning {
		t.Errorf("another switch before the hello: %+v", a)
	}
	if j := readJournal(t, l); j.ID != id {
		t.Errorf("the journal is that of %s", j.ID)
	}
	r.clk.Advance(wardenHelloTimeout)
	r.waitRecords("switch.fail", 1)
	r.sayHello("warden", switchTo)
	r.waitRecord("switch.hello", func(r record) bool { return r.Code == "hello_not_counted" })
	r.waitWaiters(1, "the end of the new warden")
	r.clk.Advance(ipc.StopGrace)
	r.waitRecords("switch.retry", 1)
	r.clk.Advance(r.retry(1))
	r.attempt(2)
	mustAlive(t, "in the second attempt", r.up...)
}

// A keeper that finds an update at its start and brings it as far as its stage
// `services` has a warden from then on, as one that has started as usual: an
// install of the very version that this keeper is of stops everything and hands
// the process on, and starts no second warden beside the first.
func TestAnInstallOfThisVersionOverAnUpdateFoundAtTheStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stage string
		later bool // the journal can be read once the services run
	}{
		"in its services, which run": {switchlog.StageServices, true},
		"on trial":                   {switchlog.StageWarden, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.later && os.Getuid() == 0 {
				t.Skip("the superuser reads everything")
			}
			l := switchHost(t)
			placeWarden(t, l, harnessVersion)
			writeState(t, l, statefile.State{Desired: statefile.Desired{Specs: []ipc.LaunchSpec{shSpec("a", sleepy)}}})
			writeJournal(t, l, aSwitch(func(j *switchlog.Journal) { byItself(j); j.Stage, j.Driver = tc.stage, goneDriver() }))
			if tc.later {
				if err := os.Chmod(l.SwitchJournal(), 0); err != nil {
					t.Fatal(err)
				}
			}
			h, execs := switchKeeper(t, l, harnessVersion, "")
			r := &rolling{h, execs, nil}
			if tc.later {
				h.waitRecord("switch.journal", nil)
				h.clk.Advance(keeperWardenWait)
				h.waitRecord("service.start", nil)
				if err := os.Chmod(l.SwitchJournal(), 0o600); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the switch found", func() bool {
					h.clk.Advance(h.retry(3))
					return len(h.findRecords("switch.found", nil)) > 0
				})
				h.keeperHello()
				h.sayHello("warden", switchTo)
			} else {
				r.newWarden(1)
				r.trialStands()
				h.clk.Advance(trialOfUpdate)
			}
			h.waitSwitchState(switchlog.StageServices, false)
			wardens := len(h.wardenExes())
			h.mustSwitch(aSwitch(func(j *switchlog.Journal) {
				byInstall(j)
				j.ID, j.To, j.Kind, j.Stage = "sw-20261119T080000Z-"+harnessVersion, harnessVersion, switchlog.KindRolling, switchlog.StageKeeper
			}))
			eventually(t, "the hand-over, or another warden", func() bool { return len(execs) > 0 || len(h.wardenExes()) > wardens })
			if n := len(h.wardenExes()); n != wardens {
				t.Fatalf("%d wardens started beside the one that runs", n-wardens)
			}
			if c := h.waitExec(execs, l.NestboxExe(harnessVersion)); c.state.Warden != nil || len(c.state.Services) != 0 || c.journal.Stage != switchlog.StageKeeper {
				t.Errorf("at the hand-over: %+v, %+v", c.state, c.journal)
			}
		})
	}
}

// In the stage `services` a new warden that ends again and again, each time before its
// stable running time, does not run here; one that ran for that long in between does.
func TestANewWardenThatKeepsEndingWhileTheServicesComeOver(t *testing.T) {
	t.Parallel()
	for caller, change := range map[string]func(*switchlog.Journal){"by itself": byItself, "asked for": askedFor} {
		t.Run(caller, func(t *testing.T) {
			t.Parallel()
			r := startRolling(t, switchHost(t))
			r.toServices(change)
			restarts := 0
			end := func(n int) { // the nth restart in a row, after its delay
				r.endWarden()
				if d := r.retry(n); d > 0 {
					restarts++
					r.waitRecords("warden.restart", restarts)
					r.clk.Advance(d)
				}
				r.keeperHello()
				r.sayHello("warden", switchTo)
				r.waitRecords("warden.hello", len(r.findRecords("warden.start", nil)))
			}
			for range 3 { // by its own request, which is no failure
				if a := r.request(ipc.Message{Type: ipc.TypeWardenEnding, ID: "end"}); !a.OK {
					t.Fatal(a.Error)
				}
				end(0)
			}
			end(0)
			end(1)
			if caller == "by itself" { // which waits for longer than that
				r.clk.Advance(time.Duration(ipc.DefaultRestart().StableAfter))
				end(0) // it ran long enough: counted from none again
				end(1)
				end(2)
			}
			if j := readJournal(t, r.layout); j.Result != nil {
				t.Fatalf("given up too soon: %+v", j.Result)
			}
			r.endWarden()
			j := r.wantReturned(switchlog.StageServices, switchlog.CodeStartFailed, true)
			if !strings.HasPrefix(j.Result.Detail, "the warden ended 3 times in a row") {
				t.Errorf("the end: %+v", j.Result)
			}
		})
	}
}

// An update that the user asked for does not wait without end for the first service in
// its stage `services`; one by itself waits for days.
func TestAnUpdateWhoseFirstServiceIsNeverJudged(t *testing.T) {
	t.Parallel()
	r := startRolling(t, switchHost(t))
	r.toServices(askedFor)
	r.waitWaiters(1, "the word of the first service")
	r.clk.Advance(switchCanaryWithin - time.Second)
	if j := readJournal(t, r.layout); j.Result != nil {
		t.Fatalf("given up too soon: %+v", j.Result)
	}
	r.clk.Advance(time.Second)
	if j := r.wantReturned(switchlog.StageServices, switchlog.CodeStartFailed, true); !strings.Contains(j.Result.Detail, "did not say within 10m") {
		t.Errorf("the end: %+v", j.Result)
	}

	s := startRolling(t, switchHost(t))
	s.toServices(byItself)
	s.clk.Advance(3 * 24 * time.Hour)
	if j := readJournal(t, s.layout); j.Result != nil || j.Stage != switchlog.StageServices {
		t.Fatalf("by itself: %+v", j)
	}
}

// How the first service did is what the warden goes on by: where it cannot be written down
// the update goes back, and says nothing against the version.
func TestAFirstServiceWhoseVerdictCannotBeWrittenDown(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser writes everywhere")
	}
	r := startRolling(t, switchHost(t))
	r.toServices(askedFor)
	dir := filepath.Dir(r.layout.SwitchJournal())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	r.send(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "a", OK: true}})
	r.waitRecord("switch.end", nil)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.untilResult()
	r.wantReturned(switchlog.StageServices, switchlog.CodeNotRecorded, false)
}

// An update by itself that the user has made at once is one asked for from there on: it
// has no trial, and its journal names who asked.
func TestAnUpdateThatIsMadeAtOnceHasNoTrialAnyMore(t *testing.T) {
	t.Parallel()
	r := startRolling(t, switchHost(t))
	id := r.toServices(byItself).ID
	if a := r.request(ipc.Message{Type: ipc.TypeSwitchProceed, ID: "go", SwitchID: id, Asked: &ipc.Asked{Type: "session", Folder: "web"}}); !a.OK {
		t.Fatal(a.Error)
	}
	j := r.waitExec(r.execs, r.layout.NestboxExe(switchTo)).journal
	if j.Caller != switchlog.CallerUpdate || stabilityWait(j) != 0 || j.AskedBy == nil || j.AskedBy.Folder != "web" || j.WaitingFor != nil {
		t.Errorf("the journal %+v, asked by %+v", j, j.AskedBy)
	}
}
