package online

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// refuses has every start of the folder's service refused with the line for as long as d,
// and counts the starts.
func (f *fixture) refuses(folder, line string, d time.Duration) (starts int) {
	last := 0
	for end := f.h.Clock.Now().Add(d); f.h.Clock.Now().Before(end); f.h.Advance(15 * time.Second) {
		if p := f.service(folder); p.State == ipc.StateRunning && p.PID != last {
			last = p.PID
			starts++
			f.h.Keeper.Output(folder, "", line+"\n")
			f.h.Keeper.Exit(folder, 1)
		}
	}
	return starts
}

const noSubscription = "Error: Remote Control requires claude.ai subscription auth"

// A folder that Claude Code refuses for its environment, where no variable is found that does
// it, is tried now and then and not over and over, and one event stands over all the tries. It
// names no variable, until one is found.
func TestARefusalForWhichNoVariableIsFoundIsOneEventAndTriedNowAndThen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := newFixture(t, &world{cwd: dir})
	code := events.CodeFolderNeedsAction.Name()
	if starts := f.refuses("a", noSubscription, time.Hour); starts < 11 || starts > 13 {
		t.Errorf("%d starts in an hour", starts)
	}
	all := f.h.EventsOf(code)
	if len(all) != 1 || all[0].State != events.Open {
		t.Fatalf("%d events: %+v", len(all), all)
	}
	if !strings.Contains(all[0].What, "nestbox finds no variable that does it") || !strings.Contains(all[0].ToDo, "apiKeyHelper") || !strings.Contains(all[0].ToDo, "'nestbox restart a'") ||
		strings.Contains(all[0].What+all[0].ToDo, "  ") {
		t.Errorf("it says %q, %q", all[0].What, all[0].ToDo)
	}
	f.refuses("a", noSubscription, time.Minute) // the last start may just have been one
	f.wantState("a", StateNeedsAction, reasonRCEnv)

	// The warden after it goes on with the same event.
	f.h.Restart()
	f.refuses("a", noSubscription, 20*time.Minute)
	if all := f.h.EventsOf(code); len(all) != 1 || all[0].State != events.Open {
		t.Errorf("after a restart of the warden: %+v", all)
	}

	// A variable that is found names itself in the same event, and its end ends that.
	file := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"env":{"CLAUDE_CODE_OAUTH_TOKEN":"x"}}`)
	f.h.Advance(signalInterval)
	if all := f.h.EventsOf(code); len(all) != 1 || all[0].Fields["variable"] != "CLAUDE_CODE_OAUTH_TOKEN" || !strings.Contains(all[0].What, file) {
		t.Errorf("once a variable is found: %+v", all)
	}
	if starts := f.refuses("a", noSubscription, time.Hour); starts != 0 {
		t.Errorf("%d starts while the variable is there", starts)
	}
	write(`{}`)
	f.h.Advance(signalInterval)
	f.online("a")
	if open := f.open(code, "a"); len(open) != 0 || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Errorf("online again: %+v", open)
	}
}

// A restart asked for tries such a folder at once, and its event ends when it comes online.
func TestARefusalForWhichNoVariableIsFoundEndsOnceItIsOnline(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.refuses("a", noSubscription, 30*time.Second)
	f.h.Advance(trialStartInterval + signalInterval)
	f.online("a")
	if all := f.h.EventsOf(events.CodeFolderNeedsAction.Name()); len(all) != 1 || all[0].State == events.Open {
		t.Errorf("%+v", all)
	}
}

// A folder disabled during a trial start leaves no event behind, also where the run ends with
// the refusal only then.
func TestTheEventOfATrialStartEndsWhenTheFolderIsDisabled(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"Error: Remote Control isn't enabled for this account", noSubscription} {
		f := newFixture(t, nil)
		f.refuses("a", line, 30*time.Second)
		f.h.Advance(trialStartInterval + signalInterval)
		if f.service("a").State != ipc.StateRunning || !f.m.state("a").trial {
			t.Fatalf("%s: no trial start: %+v", line, f.service("a"))
		}
		f.h.Keeper.Output("a", "", line+"\n")
		f.h.SetEnabled("a", false)
		f.h.Settle()
		f.h.Advance(time.Minute)
		if open := f.open(events.CodeFolderNeedsAction.Name(), "a"); len(open) != 0 {
			t.Errorf("%s: open while it is disabled: %+v", line, open)
		}
		f.h.SetEnabled("a", true)
		f.h.Settle()
		f.online("a")
		if open := f.h.EventsOf(events.CodeFolderNeedsAction.Name()); slices.ContainsFunc(open, func(e events.Event) bool { return e.State == events.Open }) {
			t.Errorf("%s: open while it is online: %+v", line, open)
		}
	}
}
