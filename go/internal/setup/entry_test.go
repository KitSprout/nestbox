package setup

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/layout"
)

// advanceWhileBlocked moves the fake clock forward by step after each look at
// the warden, once install sleeps on the clock, until stop is called. Before
// the warden is asked the waits are the downloads', which the test leaves
// alone. looked receives a value for every request the warden gets.
func advanceWhileBlocked(m *host, looked <-chan struct{}, step time.Duration) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case <-looked:
			}
			// the wait's own timeout is one timer on the clock, the sleep is the other
			for m.clk.Waiters() < 2 {
				select {
				case <-done:
					return
				default:
					runtime.Gosched()
				}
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
	contains(t, m.out.String(), "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, ")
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
	contains(t, out, "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, ")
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
	defer advanceWhileBlocked(m, m.warden.looked(), entryPollInterval)()
	m.mustRun()
	out := m.out.String() + m.warn.String()
	if strings.Count(out, "The entry is starting (waiting for Claude Code to accept it); this takes about five minutes, once.\n") != 1 ||
		strings.Contains(out, "already_served") {
		t.Errorf("want one line saying what install waits for:\n%s", out)
	}
	contains(t, out, "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, ")
}

func TestAnEntryThatIsNotOnlineAfterClaudeCodesRefusalEndedFailsTheStepAfterTheWait(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	m.warden.states = append(slices.Repeat([]string{"starting/already_served"}, 20), "starting/registering")
	stop := advanceWhileBlocked(m, m.warden.looked(), entryPollInterval)
	err := m.run()
	stop()
	if err == nil || !strings.Contains(err.Error(), "not online after 50s (it was starting (registering))") {
		t.Fatalf("the install ended with %v", err)
	}
	if n := m.warden.asked(); n < 22 || n > 28 {
		t.Errorf("the warden was asked %d times; the wait begins again when the refusal ends, and ends after 10 s", n)
	}
}

// The status ends that reason in time; install does not rest on it.
func TestAnEntryRefusedWithoutEndFailsTheStepAfterAQuarterOfAnHour(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.warden.states = []string{"starting/already_served"}
	stop := advanceWhileBlocked(m, m.warden.looked(), 30*time.Second)
	err := m.run()
	stop()
	if err == nil || !strings.Contains(err.Error(), "not online after 18m") || !strings.Contains(err.Error(), "waiting for Claude Code to accept it") {
		t.Fatalf("the install ended with %v", err)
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

func TestAnEntryThatStaysOfflineFailsTheStepAfterTheWaitAndARerunTriesAgain(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.AddWait = 10 * time.Second
	m.warden.states = []string{"starting"}
	m.warden.reason = "registering"
	stop := advanceWhileBlocked(m, m.warden.looked(), entryPollInterval)
	err := m.run()
	stop()
	if err == nil {
		t.Fatalf("install finished with the entry never online:\n%s", m.out)
	}
	for _, want := range []string{"bringing the host entry online", "not online within 10s", "starting (registering)", "run nestbox install again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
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

// A rerun that put a new program in place restarts the running system service; the
// new warden takes a while to answer and the entry to come back. Install
// waits for the entry as a first install does, and says it is online only
// once it is; the first install's next step is not offered again.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunThatRestartsTheSystemServiceWaitsForTheEntryBeforeItSaysItIsOnline(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.warden = &fakeWarden{states: []string{"no warden", "no warden", "starting", "online"}}
	m.cfg.Warden = m.warden
	defer advanceWhileBlocked(m, m.warden.looked(), entryPollInterval)()
	m.mustRun()
	if n := m.warden.asked(); n < 4 {
		t.Fatalf("install asked the warden %d times; it did not wait for the restarted entry", n)
	}
	out := m.out.String() + m.warn.String()
	contains(t, out, "Restarting the system service to run the new program")
	contains(t, out, "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, ")
	if strings.Contains(out, "Next: nestbox add") {
		t.Errorf("a rerun offers the first install's next step:\n%s", out)
	}
}

// The same rerun whose entry does not come back within the wait ends as a
// first install's does: with the step's error, and no line saying it is
// online.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunWhoseRestartedEntryStaysOfflineFailsTheEntryStep(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.setSelf("nestbox program, build 2")
	m.cfg.AddWait = 10 * time.Second
	m.warden = &fakeWarden{states: []string{"no warden"}}
	m.cfg.Warden = m.warden
	stop := advanceWhileBlocked(m, m.warden.looked(), entryPollInterval)
	err := m.run()
	stop()
	if err == nil || !strings.Contains(err.Error(), "not online within 10s") {
		t.Fatalf("the rerun ended with %v", err)
	}
	if strings.Contains(m.out.String(), "is online") {
		t.Fatalf("the rerun said the entry is online:\n%s", m.out)
	}
}
