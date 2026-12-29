package events_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/events"
)

var codeSays = events.Define("disk_low", events.Action, events.Brief("{free_pct}% free"),
	events.Says("", "Free disk {free_pct}% (limit {limit_pct}%).", "Free some space."),
	events.Says("since", "Low since {since:time}.", ""))

func TestAnOccurrenceWithoutItsOwnTextTakesItsFormFilledFromItsFields(t *testing.T) {
	e := newEnvWith(t, codeSays)
	id := e.emit(t, codeSays, events.Occurrence{Fields: map[string]string{"free_pct": "9.4", "limit_pct": "10"}})
	ev := find(t, e.list(t, false), id)
	if ev.What != "Free disk 9.4% (limit 10%)." || ev.ToDo != "Free some space." {
		t.Errorf("what %q, to do %q", ev.What, ev.ToDo)
	}
	if got := ev.Text(); got != "Free disk 9.4% (limit 10%): free some space." {
		t.Errorf("text %q", got)
	}
}

func TestATimePartOfAFormIsWrittenAsTextWritesATime(t *testing.T) {
	what, todo, err := codeSays.Compose("since", map[string]string{"since": "2026-12-16T12:57:00Z"}, "")
	want := "Low since " + time.Date(2026, 12, 16, 12, 57, 0, 0, time.UTC).Local().Format("2006-01-02 15:04") + "."
	if err != nil || what != want || todo != "" {
		t.Errorf("got %q %q %v, want %q", what, todo, err, want)
	}
}

func TestAPathPartUnderTheHomeFolderIsWrittenInItsTildeFormAndItsFieldKeepsItWhole(t *testing.T) {
	c := events.Define("file_bad", events.Action, events.Says("", "{file:path} cannot be read.", "Fix {file:path}."))
	what, todo, err := c.Compose("", map[string]string{"file": "/home/u/.claude/settings.json"}, "/home/u")
	if err != nil || what != "~/.claude/settings.json cannot be read." || todo != "Fix ~/.claude/settings.json." {
		t.Errorf("got %q %q %v", what, todo, err)
	}
	if what, _, _ := c.Compose("", map[string]string{"file": "/etc/x.json"}, "/home/u"); what != "/etc/x.json cannot be read." {
		t.Errorf("a path elsewhere: %q", what)
	}
	e := newEnvWith(t, c)
	id := e.emit(t, c, events.Occurrence{Fields: map[string]string{"file": "/etc/x.json"}})
	if ev := find(t, e.list(t, false), id); ev.Fields["file"] != "/etc/x.json" {
		t.Errorf("fields %v", ev.Fields)
	}
}

func TestAFormWhoseFieldIsMissingOrAnUnknownFormIsAnError(t *testing.T) {
	if _, _, err := codeSays.Compose("", map[string]string{"free_pct": "9.4"}, ""); err == nil || !strings.Contains(err.Error(), "limit_pct") {
		t.Errorf("a missing field: %v", err)
	}
	if _, _, err := codeSays.Compose("nosuch", nil, ""); err == nil {
		t.Error("an unknown form composed")
	}
	e := newEnvWith(t, codeSays)
	if _, err := e.s.Emit(ctx, codeSays, events.Occurrence{Fields: map[string]string{}}); err == nil {
		t.Error("an occurrence whose form misses a field was stored")
	}
}

func TestACodeListsItsFormsAndThePartsEachNames(t *testing.T) {
	forms := codeSays.Forms()
	if len(forms) != 2 || forms[0].Name != "" || forms[1].Name != "since" {
		t.Fatalf("forms %+v", forms)
	}
	if got := forms[0].Parts(); strings.Join(got, ",") != "free_pct,limit_pct" {
		t.Errorf("parts %v", got)
	}
}

func TestTheTextJoinsWhatHappenedAndWhatToDoWithAColon(t *testing.T) {
	for _, tc := range []struct{ what, todo, want string }{
		{"Free disk 9.4% (limit 10%).", "Free some space.", "Free disk 9.4% (limit 10%): free some space."},
		{"Online again.", "", "Online again."},
		{"Login ends soon", "Run 'nestbox login renew'.", "Login ends soon: run 'nestbox login renew'."},
		// A name keeps its capital.
		{"Busy.", "Claude Code waits.", "Busy: Claude Code waits."},
	} {
		if got := events.Compose(tc.what, tc.todo); got != tc.want {
			t.Errorf("Compose(%q, %q) = %q, want %q", tc.what, tc.todo, got, tc.want)
		}
	}
}

func TestALineGivesTheFolderBesideTheTextNotInsideIt(t *testing.T) {
	e := newEnvWith(t, codeSays)
	id := e.emit(t, codeSays, events.Occurrence{Folder: "web", Fields: map[string]string{"free_pct": "9.4", "limit_pct": "10"}})
	line := find(t, e.list(t, false), id).Line()
	if !strings.Contains(line, "(disk_low, mini/web, since 2026-12-12 08:00 UTC): Free disk 9.4% (limit 10%): free some space.") {
		t.Errorf("line %q", line)
	}
}

var _ decl.Code = codeSays

func TestAnAddressPartIsWrittenWithoutTheHostsNamesAndItsFieldKeepsItWhole(t *testing.T) {
	c := events.Define("sent_nowhere", events.Record, events.Says("", "From {from:address} to {to:address}.", ""))
	fields := map[string]string{"from": "studio/web/1", "to": "attic/docs/2 (The index), shed/web/1"}
	what, _, err := c.Compose("", fields, "", "studio", "attic")
	if want := "From web/1 to docs/2 (The index), shed/web/1."; err != nil || what != want {
		t.Errorf("got %q %v, want %q", what, err, want)
	}
	e := newEnvWith(t, c)
	id := e.emit(t, c, events.Occurrence{Fields: map[string]string{"from": "mini/web/1", "to": "shed/web/1"}})
	if ev := find(t, e.list(t, true), id); ev.What != "From web/1 to shed/web/1." || ev.Fields["from"] != "mini/web/1" {
		t.Errorf("%q, fields %v", ev.What, ev.Fields)
	}
}
