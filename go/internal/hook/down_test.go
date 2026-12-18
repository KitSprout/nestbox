package hook

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

var (
	testAction = events.Define("test_action", events.Action, events.Doc("An action for the user."))
	testInfo   = events.Define("test_info", events.Record, events.Doc("Something to know."))
	testRecord = events.Define("test_record", events.Record, events.Doc("A record only."))
)

func plantEvents(t *testing.T, lay layout.Layout, reader int) {
	t.Helper()
	db, err := store.Open(lay, store.Options{Reader: reader, Version: "1.0.0", Clock: clocktest.New(t0)})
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
	plantEvents(t, lay, 1)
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

func TestADatabaseForANewerReaderIsTreatedAsUnavailable(t *testing.T) {
	lay := coretest.TempLayout(t)
	plantEvents(t, lay, 1)
	var out strings.Builder
	code := Run(context.Background(), "SessionStart", Options{Layout: lay, Clock: clocktest.New(t0),
		Stdin: strings.NewReader(`{"session_id":"s"}`), Stdout: &out, Reader: 0})
	if code != 0 || strings.Contains(out.String(), "Log in again") {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
	if sp := spooled(t, lay); len(sp) != 1 {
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
	plantEvents(t, lay, 1)
	r := runHook(t, lay, clocktest.New(t0), "UserPromptSubmit", `{"session_id":"s","prompt":"hi"}`)
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
}
