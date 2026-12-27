package cli

import (
	"encoding/json"
	"nestbox/internal/core"
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/textfmt"
)

func TestChangesListsAsTextAndAsJSON(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(false, nil, "changes")
	if res.code != 0 || res.out != "" || res.err != "No pending changes.\n" {
		t.Errorf("an empty list: %+v", res)
	}
	id := w.pendingChange("web", "1")
	res = w.run(false, nil, "changes")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	want := "ID  STATE  FOLDER  DESCRIPTION  FROM\n" + id + "  pending  -  value 1  terminal\n"
	if res.out != want || res.err != "\nTo answer one: nestbox changes confirm "+id+"\n" {
		t.Errorf("list %q, want %q", res.out, want)
	}
	if res = w.run(false, nil, "changes", "-q"); res.out != id+"\n" {
		t.Errorf("changes -q: %q", res.out)
	}
	res = w.run(false, nil, "changes", "--json")
	var l struct {
		Changes []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(res.out), &l); err != nil || len(l.Changes) != 1 || l.Changes[0].ID != id {
		t.Errorf("--json list: %q %v", res.out, err)
	}
}

func TestChangesShowPrintsTheChangeAsLabelValueLines(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	id := w.pendingChange("web", "1")
	res := w.run(false, nil, "changes", "show", id)
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	hasField(t, res.out, "ID", id)
	hasField(t, res.out, "State", "pending")
	hasField(t, res.out, "Created", "2026-12-01 09:00")
	res = w.run(false, nil, "changes", "show")
	if res.code != api.ExitUsage {
		t.Errorf("show without an id exits %d", res.code)
	}
	res = w.run(false, nil, "changes", "show", "chg-NONE")
	if res.code != api.ExitError {
		t.Errorf("show of an unknown change exits %d", res.code)
	}
	contains(t, "message", res.err, "error: no change chg-NONE; run 'nestbox changes --all' to list changes\n")
}

func TestChangesShowPrintsTheRecordedStateAndNothingMore(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	id := w.pendingChange("web", "1")
	res := w.run(false, nil, "changes", "show", id)
	hasField(t, res.out, "State", "pending")
	contains(t, "pending", res.out)
	if w.callsOf("changes_statement") != 0 {
		t.Error("show asked for a display")
	}
	res = w.run(true, nil, "changes", "reject", id)
	if res.code != 0 || res.out != "Rejected; nothing is changed.\n" {
		t.Errorf("reject: %+v", res)
	}
	res = w.run(false, nil, "changes", "show", id)
	hasField(t, res.out, "State", "rejected")
	contains(t, "rejected", res.out)
	old := w.pendingChange("api", "1")
	w.h.Advance(25 * time.Hour)
	res = w.run(false, nil, "changes", "show", old)
	hasField(t, res.out, "State", "expired")
	contains(t, "expired", res.out)
	first := w.pendingChange("db", "1")
	second := w.pendingChange("db", "2")
	res = w.run(false, nil, "changes", "show", first)
	hasField(t, res.out, "State", "superseded")
	contains(t, "superseded", res.out, second)
}

func TestTheRemovedChangeStateFormsAreNotCommands(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	for _, args := range [][]string{{"changes", "list"}, {"changes", "status", "chg-1"}} {
		if res := w.run(false, nil, args...); res.code != api.ExitUsage || len(w.calls) != 0 {
			t.Errorf("%v: %+v, %d calls", args, res, len(w.calls))
		}
	}
}

func TestStateLinesNameEveryRecordedState(t *testing.T) {
	t.Parallel()
	cases := map[string]stateReply{
		"chg-1: applied.":                                            {ID: "chg-1", State: "applied"},
		"chg-1: failed: the file is locked":                          {ID: "chg-1", State: "failed", Reason: "the file is locked"},
		"chg-1: confirmed, applying. It failed once and is retried.": {ID: "chg-1", State: "applying", Failures: 1},
		"chg-1: confirmed, applying. It failed 3 times and is retried.: it is slow": {ID: "chg-1", State: "applying",
			Failures: 3, Reason: "it\nis slow"},
		"chg-1: a_new_state": {ID: "chg-1", State: "a_new_state"},
		"chg-1: pending, does not expire. To confirm: nestbox changes confirm chg-1; to reject: nestbox changes reject chg-1.": {ID: "chg-1", State: "pending"},
	}
	for want, s := range cases {
		if got := stateLine(s, time.UTC); got != want {
			t.Errorf("stateLine(%+v)\n got %q\nwant %q", s, got, want)
		}
	}
}

func TestARejectionThatEndsAStalledChangeNamesTheStepsAlreadyMade(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	data := []byte(`{"id":"chg-1","state":"rejected","stopped":true,"steps":"written"}`)
	if err := renderRejected(data, textfmt.New(&out, textfmt.Plain, 0), time.UTC); err != nil {
		t.Fatal(err)
	}
	if want := "Stopped: change chg-1; steps already made: written.\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	out.Reset()
	if err := renderRejected([]byte(`{"id":"chg-2","state":"rejected","stopped":true}`), textfmt.New(&out, textfmt.Plain, 0), time.UTC); err != nil ||
		out.String() != "Stopped: change chg-2; steps already made: none.\n" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
}

func TestUpdateShowsTheStateAndUpdateRunNeedsATerminal(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(false, nil, "update")
	if res.code != 0 || res.out != "Nothing to report.\n" || w.callsOf("update_run") != 0 {
		t.Errorf("update: %+v", res)
	}
	res = w.run(true, nil, "update", "run")
	if res.code != 0 || w.callsOf("update_run") != 1 {
		t.Errorf("update run with a terminal: %+v; update_run %d", res, w.callsOf("update_run"))
	}
	res = w.run(false, nil, "update", "run")
	if res.code != api.ExitNotAllowed {
		t.Errorf("update run without a terminal exits %d, want 3", res.code)
	}
	contains(t, "message", res.err, "error: not from a terminal of your own; run it in your own terminal on the host, or turn on actions.unattended to let programs on this host do it\n")
	w.asSession()
	if res = w.run(false, nil, "update"); res.code != 0 {
		t.Errorf("a query run by a session exits %d: %s", res.code, res.err)
	}
}

func TestSampleModuleCommandsRenderThroughTheirOwnRenderers(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.sample.Values() // the module starts empty
	res := w.run(true, []func(string) string{right}, "sample", "set", "web", "one")
	if res.code != 0 {
		t.Fatalf("exit %d: %s%s", res.code, res.out, res.err)
	}
	res = w.run(false, nil, "sample", "show")
	if res.out != "web = one\n" {
		t.Errorf("show: %q", res.out)
	}
	if res = w.run(false, nil, "sample", "show", "none"); res.out != "" || res.code != 0 {
		t.Errorf("show of an absent target: %+v", res)
	}
	if res = w.run(false, nil, "sample", "show", "--json"); strings.TrimSpace(res.out) != `{"schema":1,"web":"one"}` {
		t.Errorf("show --json: %q", res.out)
	}
}

func TestAChangeThatNeedsNoConfirmationIsAppliedAtOnce(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, nil, "sample", "set", "web", "two", "--now")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	// One line: what is true now; no source or id.
	contains(t, "output", res.out, "The change is applied.")
	lacks(t, "output", res.out, "chg-")
	lacks(t, "output", res.out, "Type ", "Target: ", "Source: ")
	if n := strings.Count(strings.TrimSpace(res.out), "\n"); n != 0 {
		t.Errorf("%d lines:\n%s", n+1, res.out)
	}
	if w.sample.Values()["web"] != "two" {
		t.Error("the value was not applied")
	}
	res = w.run(true, nil, "sample", "set", "web", "three", "--now", "--json")
	var p struct {
		State         string `json:"state"`
		AppliedAtOnce bool   `json:"applied_at_once"`
	}
	if err := json.Unmarshal([]byte(res.out), &p); err != nil || p.State != "applied" || !p.AppliedAtOnce {
		t.Errorf("--json: %q %v", res.out, err)
	}
}

func TestACallerRefusedForItsCallerExitsThreeAndRecordsIt(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(false, nil, "sample", "set", "web", "one")
	if res.code != api.ExitNotAllowed {
		t.Errorf("no real terminal: exit %d, want 3 (%s)", res.code, res.err)
	}
	w.asSession()
	res = w.run(true, nil, "sample", "set", "web", "one")
	if res.code != api.ExitNotAllowed {
		t.Errorf("run by a session: exit %d, want 3 (%s)", res.code, res.err)
	}
	if n := len(w.h.EventsOf("change_refused")); n != 2 {
		t.Errorf("%d change_refused events, want 2", n)
	}
	if len(w.sample.Values()) != 0 {
		t.Error("a refused change applied")
	}
}

func TestAContentRefusalAtATerminalExitsOneAndIsNotRecorded(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res := w.run(true, nil, "sample", "set", "web", "forbidden")
	if res.code != api.ExitError {
		t.Errorf("exit %d, want 1", res.code)
	}
	contains(t, "message", res.err, "error: the sample module does not take that value\n")
	if n := len(w.h.EventsOf("change_refused")); n != 0 {
		t.Errorf("%d change_refused events, want none", n)
	}
}

func TestTheClockOfTheHarnessIsTheOneTimesAreShownIn(t *testing.T) {
	t.Parallel()
	if got := textfmt.Time(coretest.Start, time.UTC); got != "2026-12-01 09:00" {
		t.Errorf("stamp %q", got)
	}
	if textfmt.Time(time.Time{}, time.UTC) != "" {
		t.Error("a zero time is printed")
	}
}

func showText(t *testing.T, js string) string {
	t.Helper()
	var out strings.Builder
	if err := renderRecord(coretest.AnswerOf(t, core.Decls()[2], "changes show", js), textfmt.New(&out, textfmt.Plain, 0), time.UTC); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestAShownRejectedChangeIsNotSaidToBeConfirmedAndATerminalReadsTerminal(t *testing.T) {
	t.Parallel()
	got := showText(t, `{"id":"chg-1","description":"Change chg-1\nChange: a: 1 -> 2","state":"rejected","confirmed_by":"terminal (pid 7)"}`)
	if strings.Contains(got, "Confirmed by") {
		t.Errorf("rejected: %q", got)
	}
	hasField(t, got, "Rejected by", "terminal")
	got = showText(t, `{"id":"chg-1","description":"Change chg-1","state":"applied","confirmed_by":"terminal (pid 7)"}`)
	hasField(t, got, "Confirmed by", "terminal")
}

func TestAShownChangeNamesTheSessionThatDecidedByItsAddress(t *testing.T) {
	t.Parallel()
	got := showText(t, `{"id":"chg-1","description":"Change chg-1","state":"applied",`+
		`"confirmed_by":"tool of session cse_0198J in entry","confirmed_by_address":"box/entry/1"}`)
	hasField(t, got, "Confirmed by", "box/entry/1")
	// Without a known address the session is named by its id.
	got = showText(t, `{"id":"chg-1","description":"Change chg-1","state":"applied",`+
		`"confirmed_by":"tool of session cse_0198J in entry"}`)
	hasField(t, got, "Confirmed by", "session cse_0198J")
	// An older record without a source names who asked the same way.
	got = showText(t, `{"id":"chg-1","description":"Change chg-1","state":"pending","asked_by":"tool of session cse_0198J in web"}`)
	hasField(t, got, "From", "session cse_0198J")
}

func TestAShownChangeIsItsListsColumnsAndWhatItsConfirmationSaysAsAlignedLines(t *testing.T) {
	t.Parallel()
	got := showText(t, `{"id":"chg-7K3M","state":"pending","expires_at":"2026-12-17T12:59:00Z","created_at":"2026-12-16T12:59:00Z",`+
		`"what":"defaults.messaging.scope: host -> folder","source":"studio/entry/1","asked_by":"tool of session pid:1 in entry",`+
		`"description":"Change chg-7K3M\nTarget: the host\nChange: defaults.messaging.scope: host -> folder\nSource: studio/entry/1\n`+
		`Takes effect: now\nRead other sessions' messages in the turn that asked: no\n"}`)
	want := "ID:                   chg-7K3M\n" +
		"State:                pending\n" +
		"Expires:              2026-12-17 12:59\n" +
		"Folder:               -\n" +
		"Description:          defaults.messaging.scope: host -> folder\n" +
		"Takes effect:         now\n" +
		"From:                 studio/entry/1\n" +
		"Created:              2026-12-16 12:59\n" +
		"Other messages read:  no\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAShownChangeKeepsTheValuesItsDescriptionDoesNotSay(t *testing.T) {
	t.Parallel()
	got := showText(t, `{"id":"chg-1","description":"Change chg-1\nSource: session x\nChange: a: 1 -> 2","state":"pending",`+
		`"asked_by":"tool of x","old":"1","new":"2"}`)
	for _, s := range []string{"Old value", "New value"} {
		if strings.Contains(got, s) {
			t.Errorf("%s is repeated: %q", s, got)
		}
	}
	got = showText(t, `{"id":"chg-1","description":"Change chg-1","state":"failed","reason":"disk full","folder":"web","old":"1","new":"2"}`)
	for label, v := range map[string]string{"Reason": "disk full", "Folder": "web", "Old value": "1", "New value": "2"} {
		hasField(t, got, label, v)
	}
}

func TestTheUpdateJSONGivesEachModulesFieldsNotItsSentences(t *testing.T) {
	t.Parallel()
	data := []byte(`{"parts":[{"module":"claudever","text":"Claude Code 2.1.330 in use.","key":"claude","state":{"mode":"auto","in_use":"2.1.330"}},` +
		`{"module":"selfupdate","text":"nestbox 1.0.0, update mode auto","key":"nestbox","state":{"mode":"auto","version":"1.0.0"}},` +
		`{"module":"other","text":"checking now"}]}`)
	var got map[string]map[string]any
	if err := json.Unmarshal(api.UpdateFields(data), &got); err != nil {
		t.Fatal(err)
	}
	if got["claude"]["in_use"] != "2.1.330" || got["nestbox"]["version"] != "1.0.0" || got["other"]["message"] != "checking now" {
		t.Errorf("%+v", got)
	}
	if strings.Contains(string(api.UpdateFields(data)), "in use.") {
		t.Error("a sentence is in the JSON form")
	}
}

// hasField says whether a view of one item has the line "Label: value", the
// value after the aligning spaces.
func hasField(t *testing.T, text, label, value string) {
	t.Helper()
	if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(label) + `: +` + regexp.QuoteMeta(value) + `$`).MatchString(text) {
		t.Errorf("no line %s: %s in\n%s", label, value, text)
	}
}
