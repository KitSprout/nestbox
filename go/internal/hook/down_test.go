package hook

import (
	"context"
	"encoding/json"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

var (
	testAction = events.Define("test_action", events.Action, events.Doc("An action for the user."))
	testInfo   = events.Define("test_info", events.Record, events.Doc("Something to know."))
	testRecord = events.Define("test_record", events.Record, events.Doc("A record only."))
)

func plantEvents(t *testing.T, lay layout.Layout) {
	t.Helper()
	db, err := store.Open(lay, store.Options{Reader: 1, Version: "1.0.0", Clock: clocktest.New(t0)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := decl.New(events.Module)
	events.Declare(d)
	if err := db.Migrate(store.Module{Name: d.Module(), Migrations: d.Migrations()}); err != nil {
		t.Fatal(err)
	}
	s, err := events.New(db, events.Options{Host: "box", Clock: clocktest.New(t0),
		Codes: []decl.Code{testAction, testInfo, testRecord}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, e := range []struct {
		c    *events.Code
		what string
	}{{testAction, "Log in again on box."}, {testInfo, "Claude Code 2.1.340 is in use."}, {testRecord, "A record."}} {
		if _, err := s.Emit(ctx, e.c, events.Occurrence{What: e.what}); err != nil {
			t.Fatal(err)
		}
	}
}

func sessionContext(t *testing.T, stdout string) string {
	t.Helper()
	if stdout == "" {
		return ""
	}
	var out struct {
		Specific struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	return out.Specific.Context
}

func TestWithTheWardenDownSessionStartBringsNoEventIntoTheSession(t *testing.T) {
	lay := coretest.TempLayout(t)
	plantEvents(t, lay)
	r := runHook(t, lay, clocktest.New(t0), "SessionStart", `{"session_id":"s"}`)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	if ctx := sessionContext(t, r.stdout); ctx != "" {
		t.Fatalf("context %q: no subscription can be read while the warden is down, so no event is brought in", ctx)
	}
	if sp := spooled(t, lay); len(sp) != 1 {
		t.Fatalf("spooled %+v", sp)
	}
}

// While the stored data is converted no warden answers: the signal waits in the
// spool, outside of what goes back when the conversion fails.
func TestDuringASwitchOfVersionsTheSignalWaitsInTheSpool(t *testing.T) {
	lay := coretest.TempLayout(t)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
	j.Begin(switchlog.StageStart, t0)
	coretest.PlantJournal(t, lay, j)
	if r := runHook(t, lay, clocktest.New(t0), "Stop", stopInput); r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	if sp := spooled(t, lay); len(sp) != 1 || sp[0].Event != "Stop" {
		t.Fatalf("spooled %+v", sp)
	}
}

func TestWithNoDatabaseSessionStartGivesNoText(t *testing.T) {
	lay := coretest.TempLayout(t)
	r := runHook(t, lay, clocktest.New(t0), "SessionStart", `{"session_id":"s"}`)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestWithTheWardenDownUserPromptSubmitBringsNoInboxContent(t *testing.T) {
	lay := coretest.TempLayout(t)
	plantEvents(t, lay)
	r := runHook(t, lay, clocktest.New(t0), "UserPromptSubmit", `{"session_id":"s","prompt":"hi"}`)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
}
