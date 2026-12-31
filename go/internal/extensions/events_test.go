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
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(alarmHead+alarmCodes+`, "memory_low"], "state": ["open", "closed"]}]}, "settings": [{"key": "tone", "ask": "Tone", "default": "a"}, {"key": "pitch", "ask": "Pitch", "default": "a"}]}`), 0o600); err != nil {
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
	if p, e = w.propose(extform.KindSet, `{"extension":"alarm","choices":{"settings":{"tone":"c","pitch":"c"},"messages":{"events":{"folder_down":true}}}}`); e != nil ||
		!strings.HasPrefix(p.Statement, "Change 3 choices of alarm; it gets more events of nestbox.\n") {
		t.Errorf("turned on beside another choice: %+v\n%s", e, p.Statement)
	}
}

// An update that brings an event says so in its one sentence and has the row; one that brings
// none says nothing of them, and what the user turned off stays off.
func TestAnUpdateNamesTheEventsThatItBrings(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	tag := func(version, codes string) {
		t.Helper()
		r.tag(version, `, "messages": {"subscribe": [{"kind": "event", "code": [`+codes+`], "run": ["./go.sh"]}]}`)
		file := filepath.Join(r.address()[len("file://"):], "v"+version, manifest.File)
		b, err := os.ReadFile(file)
		if err == nil {
			err = os.WriteFile(file, []byte(strings.Replace(string(b), `"interface": 1`, `"interface": 2`, 1)), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	tag("1.0.0", alarmCodes)
	w, _ := newVersions(t, 1<<30, func(lay layout.Layout) {
		installedOne(t, r)(lay)
		if err := coretest.ChangeExtension(lay, "notes", func(r *extform.Row) {
			r.Messages = &extform.Sending{Handling: extform.HandlingData, Events: map[string]bool{"folder_down": false}}
			r.Manifest = alarmHead + alarmCodes + `]}]}}`
		}); err != nil {
			t.Fatal(err)
		}
	})
	tag("1.1.0", alarmCodes+`, "memory_low"`)
	p, e := w.propose(extform.KindUpdate, `{"extension":"notes"}`)
	if e != nil || !strings.HasPrefix(p.Statement, "Update notes from version 1.0.0 to 1.1.0; it gets more events of nestbox.\n") ||
		!strings.Contains(p.Statement, "\nGets these events: disk_low, memory_low\n") {
		t.Fatalf("%+v\n%s", e, p.Statement)
	}
	id := w.must(extform.KindUpdate, `{"extension":"notes","choices":{"messages":{"events":{"memory_low":false}}}}`)
	if s, m := w.state(id), w.row("notes").Messages; s.State != "applied" || m.GivenEvent("folder_down", "open") || m.GivenEvent("memory_low", "open") || !m.GivenEvent("disk_low", "open") {
		t.Errorf("%+v %+v", s, m)
	}
	tag("1.2.0", alarmCodes+`, "memory_low"`)
	if p, e = w.propose(extform.KindUpdate, `{"extension":"notes"}`); e != nil || strings.Contains(p.Statement, "event") {
		t.Errorf("nothing new: %+v\n%s", e, p.Statement)
	}
}
