package sessions_test

import (
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/sessions"
)

// The host sleeps longer than the turn timeout, two minutes in this world, while a turn is under way.
func TestASleepNeitherEndsATurnNorKeepsTheLoopBusy(t *testing.T) {
	t.Parallel()
	w := newWorldOn(t, coretest.Options{HostClock: true}, "2.1.330", "", nil, nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "PreToolUse", map[string]string{"tool_name": "Bash"})
	w.Advance(30 * time.Second)
	w.Clock.Sleep(8 * time.Hour)
	w.Advance(time.Minute)
	if !w.busy("web") {
		t.Fatal("a turn ended because its host slept")
	}
	w.Advance(time.Minute)
	if w.busy("web") {
		t.Fatal("a turn silent for the turn timeout awake still counts")
	}
}

func TestTheHistoryLooksByTheCalendarOnAHostThatSleeps(t *testing.T) {
	t.Parallel()
	w := newWorldOn(t, coretest.Options{HostClock: true}, "2.1.336", "", nil, nil)
	w.historySettings(`sessions.history_interval = "6h"`)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(time.Minute)
	w.Clock.Sleep(8 * time.Hour)
	w.Advance(2 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:0" {
		t.Fatalf("rows two minutes after a sleep longer than the interval: %q", got)
	}
	// The look after that one too.
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]any{"prompt": "x"})
	w.Signal("web", "cse_a", "Stop", nil)
	w.Clock.Sleep(8 * time.Hour)
	w.Advance(2 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:1,cse_a:active:0" {
		t.Fatalf("rows two minutes after the second sleep: %q", got)
	}
}

func TestAClockSetBackHoldsUpNoLookOfTheHistory(t *testing.T) {
	t.Parallel()
	w := newWorldOn(t, coretest.Options{HostClock: true}, "2.1.336", "", nil, nil)
	w.historySettings(`sessions.history_interval = "10m"`)
	w.Advance(5 * time.Minute)
	w.Clock.SetBack(8 * time.Hour)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(11 * time.Minute)
	if got := rowsOf(w.history(sessions.HistoryArgs{}).Records); got != "cse_a:active:0" {
		t.Fatalf("rows eleven minutes after the clock was set back: %q", got)
	}
}
