package setup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/reach"
)

// advanceWhileBlocked moves the fake clock forward by step after each look at
// the warden, once install sleeps on the clock, until stop is called. Before
// the warden is asked the waits are the downloads', which the test leaves
// alone. looked receives a value for every request the warden gets.
func advanceWhileBlocked(m *host, looked <-chan struct{}, step time.Duration) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	over := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	go func() {
		defer close(finished)
		for {
			clocktest.Until("install to ask the warden once more", func() bool { return over() || len(looked) > 0 })
			if over() {
				return
			}
			<-looked
			// the wait's own timeout is one timer on the clock, the sleep is the other
			clocktest.Until("install to sleep until its next look", func() bool { return over() || m.clk.Waiters() >= 2 })
			if over() {
				return
			}
			m.clk.Advance(step)
		}
	}()
	return func() { close(done); <-finished }
}

func TestSetupIsCompleteOnceTheEntryIsOnline(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	if m.warden.asked() == 0 {
		t.Fatal("install never asked the warden about the entry")
	}
	if _, ok := m.rows("")[rowSetupComplete]; !ok {
		t.Fatalf("no setup complete row: %v", m.rows(""))
	}
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
}

func TestInstallWaitsForTheEntryToComeOnlineAndSaysOnceWhereItIsStuckAndWhy(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.warden.states = []string{"no warden", "starting", "starting", "online"}
	m.warden.reason = "registering"
	defer advanceWhileBlocked(m, m.warden.looked(), 2*time.Second)()
	m.mustRun()
	out := m.out.String() + m.warn.String()
	// A warden that is not answering yet is the normal start, not said.
	if strings.Count(out, "The entry is starting (registering).\n") != 1 || strings.Contains(out, "no warden") {
		t.Errorf("want one line saying where the entry is stuck and why:\n%s", out)
	}
	contains(t, out, "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
	if _, ok := m.rows("")[rowSetupComplete]; !ok {
		t.Fatal("setup is not recorded as complete")
	}
}

// After its way of starting changed, as an update brings it, Claude Code
// refuses the entry for some minutes, longer than install waits otherwise.
func TestInstallWaitsOnWhileClaudeCodeRefusesTheEntryForNow(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	m.warden.states = append(slices.Repeat([]string{"starting/already_served"}, 20), "no warden", "starting/already_served", "online")
	defer advanceWhileBlocked(m, m.warden.looked(), reach.PollInterval)()
	m.mustRun()
	out := m.out.String() + m.warn.String()
	if strings.Count(out, "The entry is starting (waiting for Claude Code to accept it); this takes about five minutes, once.\n") != 1 ||
		strings.Contains(out, "already_served") {
		t.Errorf("want one line saying what install waits for:\n%s", out)
	}
	contains(t, out, "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
}

func TestAnEntryThatIsNotOnlineAfterClaudeCodesRefusalEndedIsSaidAfterTheWait(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	m.warden.states = append(slices.Repeat([]string{"starting/already_served"}, 20), "starting/registering")
	stop := advanceWhileBlocked(m, m.warden.looked(), reach.PollInterval)
	err := m.run()
	stop()
	if err != nil || m.out.String() != "nestbox is installed. Its own folder, the entry, is not online: registering.\n" {
		t.Fatalf("the install ended with %v\n%s", err, m.out)
	}
	if n := m.warden.asked(); n < 22 || n > 28 {
		t.Errorf("the warden was asked %d times; the wait begins again when the refusal ends, and ends after 10 s", n)
	}
}

// The status ends that reason in time; install does not rest on it.
func TestAnEntryRefusedWithoutEndIsNotWaitedForLongerThanAQuarterOfAnHour(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.warden.states = []string{"starting/already_served"}
	began := m.clk.Now()
	stop := advanceWhileBlocked(m, m.warden.looked(), 30*time.Second)
	err := m.run()
	stop()
	if waited := m.clk.Now().Sub(began); err != nil || waited < 18*time.Minute || waited > 20*time.Minute ||
		m.out.String() != "nestbox is installed. Its own folder, the entry, is not online: waiting for Claude Code to accept it.\n" {
		t.Fatalf("the install ended after %s with %v\n%s", waited, err, m.out)
	}
	// Run again, it says how the entry is in the same words.
	m.warden.states = []string{"online"}
	m.mustRun()
	m.out.Reset()
	m.warden = &fakeWarden{states: []string{"starting/already_served"}}
	m.cfg.Warden = m.warden
	m.mustRun()
	contains(t, m.out.String(), "The entry is starting (waiting for Claude Code to accept it).")
}

func TestAnEntryThatStaysOfflineIsNoFailureAndARerunWaitsAgain(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	m.warden.states = []string{"starting"}
	m.warden.reason = "registering"
	stop := advanceWhileBlocked(m, m.warden.looked(), reach.PollInterval)
	err := m.run()
	stop()
	if err != nil || m.out.String() != "nestbox is installed. Its own folder, the entry, is not online: registering.\n" {
		t.Fatalf("%v\n%s", err, m.out)
	}
	contains(t, m.warn.String(), "Not done yet: waiting for the entry to come online. 'nestbox install' goes on from there.\n")
	if !hostswitch.FileExists(m.lay.Shortcut()) {
		t.Error("the link was not made")
	}
	if _, ok := m.rows("")[rowSetupComplete]; ok {
		t.Error("setup was recorded as complete")
	}
	if m.rows("")[stepEntry] == "done" {
		t.Error("the entry step was recorded as done")
	}
	m.warden.states = []string{"online"}
	m.mustRun()
	if _, ok := m.rows("")[rowSetupComplete]; !ok {
		t.Error("the rerun did not complete setup")
	}
}

func TestAWardenThatCannotBeAskedStopsTheEntryStepWithTheReason(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	w := &failingWarden{err: errors.New("socket trouble")}
	m.cfg.Warden = w
	stop := advanceWhileBlocked(m, w.looked(), 2*time.Second)
	err := m.run()
	stop()
	if err == nil || !strings.Contains(err.Error(), "socket trouble") {
		t.Fatalf("error %v, output:\n%s", err, m.out)
	}
}

func TestTheEntryIsNotAskedAgainOnceSetupIsComplete(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	asked := m.warden.asked()
	m.mustRun()
	// The entry step does not run again; the rerun asks which version runs,
	// and once more for the line that says how the entry is.
	if m.warden.asked() != asked+2 || !strings.Contains(m.out.String(), "nestbox is already installed") {
		t.Fatalf("a rerun asked the warden about the entry %d times:\n%s", m.warden.asked()-asked, m.out)
	}
}

// After a switch of versions the new warden takes a while to answer and the
// entry to come back: install says it is online only once it is, and does not
// offer the first install's next step again.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallThatChangesTheVersionWaitsForTheEntryBeforeItSaysItIsOnline(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.warden = &fakeWarden{states: []string{"no warden", "no warden", "starting", "online"}}
	m.cfg.Warden = m.warden
	defer advanceWhileBlocked(m, m.warden.looked(), reach.PollInterval)()
	m.mustRun()
	if n := m.warden.asked(); n < 4 {
		t.Fatalf("install asked the warden %d times; it did not wait for the entry", n)
	}
	out := m.out.String() + m.warn.String()
	contains(t, out, "Waiting for the services to come online: entry.")
	contains(t, out, "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
	if strings.Contains(out, "Next: nestbox add") {
		t.Errorf("a rerun offers the first install's next step:\n%s", out)
	}
}

// A warden that does not answer after the switch leaves the version in place
// and is an error with the exit code of its own.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallAfterWhichTheWardenDoesNotAnswerSaysSo(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.warden = &fakeWarden{states: []string{"no warden"}}
	m.cfg.Warden = m.warden
	stop := advanceWhileBlocked(m, m.warden.looked(), 10*reach.PollInterval)
	m.out.Reset()
	report, err := Run(context.Background(), m.cfg)
	stop()
	if err == nil || !strings.Contains(err.Error(), "nestbox 1.0.0 is in place but does not run") || report.Exit != api.ExitWardenDown {
		t.Fatalf("install ended with %v, exit %d", err, report.Exit)
	}
	if strings.Contains(m.out.String(), "is online") {
		t.Fatalf("install said the entry is online:\n%s", m.out)
	}
}
