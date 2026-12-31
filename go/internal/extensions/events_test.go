package extensions_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

const (
	alarmHead  = `{"interface": 2, "name": "alarm", "version": "1.0.0", "brief": "ring", "messages": {"subscribe": [{"kind": "event", "run": ["sh"], "code": [`
	alarmCodes = `"folder_down", "disk_low"`
)

func eventsOf(w *world) string {
	w.t.Helper()
	b, _ := json.Marshal(listOf(w.Harness, "alarm")[0].Choices.Messages.Events)
	return string(b)
}

// Each event that the manifest names is on until the user turns it off, by a change that says
// which are given from then on and that is undone as any other.
func TestTheEventsOfAnExtensionAreTurnedOffAndOn(t *testing.T) {
	t.Parallel()
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		put(t, lay, "alarm", alarmHead+alarmCodes+`]}]}}`, extform.Record{Messages: &extform.Sending{Handling: extform.HandlingData}})
	}})
	if got := eventsOf(w); got != `{"disk_low":true,"folder_down":true}` {
		t.Errorf("as it was added: %s", got)
	}
	if got := listOf(w.Harness, "chat")[0].Choices.Messages.Events; got != nil {
		t.Errorf("one that takes none: %v", got)
	}
	off, e := w.propose(extform.KindSet, `{"extension":"alarm","choices":{"messages":{"events":{"folder_down":false}}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if want := "Change alarm: Gets these events, from folder_down, disk_low to disk_low.\n"; !strings.HasPrefix(off.Statement, want) {
		t.Errorf("the statement:\n%s", off.Statement)
	}
	w.Confirm("e", off.ID)
	if got := eventsOf(w); got != `{"disk_low":true,"folder_down":false}` {
		t.Errorf("turned off: %s", got)
	}
	back, e := w.revert(off.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(back.Statement, "from disk_low to folder_down, disk_low") {
		t.Errorf("the undoing:\n%s", back.Statement)
	}
	w.yes(back.ID)
	if got := eventsOf(w); got != `{"disk_low":true,"folder_down":true}` {
		t.Errorf("undone: %s", got)
	}
	for choices, want := range map[string]string{
		`{"messages":{"events":{"login_invalid":true}}}`: `Alarm takes no event "login_invalid", which messages.events names; it has folder_down, disk_low.`,
		`{"messages":{"folders":["web"]}}`:               `Alarm sends no messages of its own, so messages has no folders, handling or task.`,
	} {
		if _, e := w.propose(extform.KindSet, `{"extension":"alarm","choices":`+choices+`}`); e == nil || e.Message != want {
			t.Errorf("%s: %+v", choices, e)
		}
	}
	if _, e := w.propose(extform.KindSet, `{"extension":"chat","choices":{"messages":{"events":{"disk_low":true}}}}`); e == nil || !strings.HasPrefix(e.Message, `Chat takes no event "disk_low"`) {
		t.Errorf("one that takes none: %+v", e)
	}
}

// An event that its folder gained is named by the change that takes it up, and what was turned
// off stays so.
func TestAnEventThatAFolderGainedIsNamedByTheChangeThatTakesItUp(t *testing.T) {
	t.Parallel()
	dir := ""
	w := newChanging(t, coretest.Options{Before: func(lay layout.Layout) {
		dir = put(t, lay, "alarm", alarmHead+alarmCodes+`]}]}}`, extform.Record{Messages: &extform.Sending{Handling: extform.HandlingData, Events: map[string]bool{"folder_down": false}}})
	}})
	if got := eventsOf(w); got != `{"disk_low":true,"folder_down":false}` {
		t.Errorf("as it is kept: %s", got)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(alarmHead+alarmCodes+`, "memory_low"], "state": ["open", "closed"]}]}, "settings": [{"key": "tone", "ask": "Tone", "default": "a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, e := w.propose(extform.KindSet, `{"extension":"alarm","choices":{"settings":{"tone":"b"}}}`)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(p.Statement, "\nPermission: Gets these events of nestbox, which it did not before: memory_low\n") {
		t.Errorf("the statement:\n%s", p.Statement)
	}
	w.Confirm("e", p.ID)
	if got := eventsOf(w); got != `{"disk_low":true,"folder_down":false,"memory_low":true}` {
		t.Errorf("taken up: %s", got)
	}
}
