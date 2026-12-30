package status_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/status"
	"nestbox/internal/textfmt"
)

func host(extra map[string]any) map[string]any {
	m := map[string]any{"host": "box", "summary": "online", "nestbox": map[string]any{"version": "1.4.0"},
		"claude_code": map[string]any{"state": "ok", "version": "2.1.339", "switch": nil},
		"logins":      []any{map[string]any{"state": "valid"}},
		"keeper":      map[string]any{"state": "running"}}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func fol(short, state string, extra map[string]any) map[string]any {
	f := map[string]any{"folder": short, "state": state, "reason": nil, "claude_version": "2.1.339", "sessions": []any{}}
	for k, v := range extra {
		f[k] = v
	}
	if f["claude_version"] == "unknown" { // it could not be read
		f["claude_version"], f["not_read"] = nil, []string{"claude_version"}
	}
	return f
}

// pending are n changes that wait for the user.
func pending(n int) map[string]any {
	return map[string]any{"changes": map[string]any{"pending": n, "not_read": []string{}}}
}

func lines(s string) []string { return strings.Split(strings.TrimSuffix(s, "\n"), "\n") }

var taipei = time.FixedZone("CST", 8*3600)

// at is a time of the day the views are made, in UTC.
func at(clock string) string { return "2026-12-16T" + clock + ":00Z" }

// gone is a session of a folder whose service is not running: its
// activity is "-" and it is not counted.
func gone(address, lastSignal string) map[string]any {
	c := session(address, lastSignal)
	c["activity"] = "-"
	return c
}

func TestEveryFolderOnlineAndNothingOpenGivesDashesAndNoOtherLine(t *testing.T) {
	d := status.Doc{Host: host(map[string]any{"observed_at": at("12:57")}), Folders: []map[string]any{
		fol("entry", "online", map[string]any{"sessions": []any{session("box/entry/1", at("12:57"))}}),
		fol("web", "online", nil)}}
	got := status.DefaultText(d, taipei, "")
	want := "box  online  nestbox 1.4.0  Claude Code 2.1.339  login valid  zone +08:00\n\n" +
		"FOLDER  STATE  SESSIONS  LAST ACTIVE  EVENTS  REASON\n" +
		"entry  online  1  2026-12-16 20:57  -  -\n" +
		"web  online  0  -  -  -\n"
	if got != want {
		t.Errorf("the text is\n%s\nwant\n%s", got, want)
	}
}

// disk is an open event of the host, with its short phrase.
func disk(id int) status.EventItem {
	return status.EventItem{ID: status.EventID(id), Code: "disk_low", Kind: "action", What: "Free disk 9.4% (limit 10%).",
		ToDo: "Free some space.", Brief: "9.4% free (limit 10%)"}
}

func TestAHostEventIsARowOfTheEventTableThenWhatToDoAndThePendingChanges(t *testing.T) {
	d := status.Doc{Host: host(pending(2)), Folders: []map[string]any{fol("web", "online", nil)}, Events: []status.EventItem{disk(1)}}
	got := lines(status.DefaultText(d, taipei, ""))
	tail := strings.Join(got[4:], "\n")
	if tail != "\nCODE  MESSAGE\ndisk_low  9.4% free (limit 10%)\n\nWhat to do: nestbox events\n2 pending changes; run 'nestbox changes' to answer them." {
		t.Errorf("the lines after the folders:\n%s", tail)
	}
	d.Host = host(pending(1))
	if got := status.DefaultText(d, taipei, ""); !strings.HasSuffix(got, "\n1 pending change; run 'nestbox changes' to answer it.\n") {
		t.Errorf("one change:\n%s", got)
	}
}

func TestSeveralHostEventsAreOneRowEachAndARecordIsNone(t *testing.T) {
	d := status.Doc{Host: host(nil), Folders: []map[string]any{fol("web", "online", nil)},
		Events: []status.EventItem{disk(1),
			{ID: 4, Code: "login_expiring", Kind: "action", What: "The login ends in 3 days.", ToDo: "Run nestbox login renew.", Brief: "ends in 3d"},
			{ID: 5, Code: "first_enable_done", Kind: "record", What: "Setup is complete.", Brief: "setup complete"}}}
	got := lines(status.DefaultText(d, taipei, ""))
	want := "\nCODE  MESSAGE\ndisk_low  9.4% free (limit 10%)\nlogin_expiring  ends in 3d\n\nWhat to do: nestbox events"
	if tail := strings.Join(got[4:], "\n"); tail != want {
		t.Errorf("the event table:\n%s\nwant\n%s", tail, want)
	}
}

func TestAnOnlineFolderWithAnEventOfItsOwnShowsItOnItsRowOnly(t *testing.T) {
	d := status.Doc{Host: host(nil), Folders: []map[string]any{fol("docs", "online", map[string]any{
		"sessions": []any{session("box/docs/1", at("12:30")), session("box/docs/2", at("12:10"))}})},
		Events: []status.EventItem{{ID: 4, Code: "session_open_failed", Kind: "action", Folder: "docs",
			What: "A new session cannot open: the service is full.", ToDo: "Run nestbox sessions --folder docs.", Brief: "service full"}}}
	got := status.DefaultText(d, taipei, "")
	want := "box  online  nestbox 1.4.0  Claude Code 2.1.339  login valid  zone +08:00\n\n" +
		"FOLDER  STATE  SESSIONS  LAST ACTIVE  EVENTS  REASON\n" +
		"docs  online  2  2026-12-16 20:30  1  service full\n" +
		"\nWhat to do: nestbox events\n"
	if got != want {
		t.Errorf("the text is\n%s\nwant\n%s", got, want)
	}
}

func TestAFolderWithSeveralEventsShowsHowManyAndTheCauseOfTheOneThatExplainsItsStateElseOfTheOldest(t *testing.T) {
	hook := status.EventItem{ID: 2, Code: "hook_broken", Kind: "action", Folder: "web", Brief: "hook broken"}
	full := status.EventItem{ID: 4, Code: "session_open_failed", Kind: "action", Folder: "web", Brief: "service full"}
	down := status.EventItem{ID: 7, Code: "folder_down", Kind: "action", Folder: "web", Brief: "down: exit 1"}
	row := func(state string, evs ...status.EventItem) string {
		d := status.Doc{Host: host(nil), Folders: []map[string]any{fol("web", state, nil)}, Events: evs}
		return lines(status.DefaultText(d, taipei, ""))[3]
	}
	// A down folder's cause is its state's; with no reason the state reads
	// as it is.
	if got := row("down", hook, down); got != "web  down  0  -  2  down" {
		t.Errorf("the event that explains the state is not the oldest: %q", got)
	}
	if got := row("online", full, hook); got != "web  online  0  -  2  hook broken" {
		t.Errorf("none explains the state: %q", got)
	}
	if got := row("online", hook, full, down); got != "web  online  0  -  3  hook broken" {
		t.Errorf("three: %q", got)
	}
	// An online folder whose explaining event is the newest: the cause
	// read from the events is the explaining one's.
	needs := status.EventItem{ID: 9, Code: "folder_needs_action", Kind: "action", Folder: "web", Brief: "trust refused"}
	if got := row("needs_action", hook, needs); got != "web  needs_action  0  -  2  needs you" {
		t.Errorf("needs action: %q", got)
	}
	for _, e := range []string{"evt-", "+"} {
		if got := row("online", hook, full, down); strings.Contains(got, e) {
			t.Errorf("the row has an event id: %q", got)
		}
	}
}

func TestADownFolderGivesTheCauseOfItsStateWithOrWithoutAnEventOfItsOwn(t *testing.T) {
	d := status.Doc{Host: host(map[string]any{"claude_code": map[string]any{"state": "ok", "version": "2.1.345"}}),
		Folders: []map[string]any{
			fol("entry", "online", map[string]any{"claude_version": "2.1.345"}),
			fol("web", "down", map[string]any{"reason": "exit 1", "claude_version": "2.1.348"})},
		Events: []status.EventItem{disk(1)}}
	got := lines(status.DefaultText(d, taipei, ""))
	if got[4] != "web  down  0  -  -  exit 1 on Claude 2.1.348" {
		t.Errorf("no event of its own: %q", got[4])
	}
	d.Events = append(d.Events, status.EventItem{ID: 3, Code: "folder_down", Kind: "action", Folder: "web",
		What: "web has been down for 20 minutes.", ToDo: "Run nestbox restart web.", Brief: "down 20m"})
	got = lines(status.DefaultText(d, taipei, ""))
	if got[4] != "web  down  0  -  1  exit 1 on Claude 2.1.348" {
		t.Errorf("with its own event: %q", got[4])
	}
	if strings.Join(got[5:], "\n") != "\nCODE  MESSAGE\ndisk_low  9.4% free (limit 10%)\n\nWhat to do: nestbox events" {
		t.Errorf("the folder's event is repeated:\n%s", strings.Join(got, "\n"))
	}
}

// In a service's first seconds, and wherever else it is not known, the version
// is left out of the reason.
func TestAReasonNamesNoVersionThatIsNotKnown(t *testing.T) {
	d := status.Doc{Host: host(nil), Folders: []map[string]any{
		fol("web", "starting", map[string]any{"claude_version": "unknown"}),
		fol("docs", "down", map[string]any{"reason": "exit 1", "claude_version": "unknown"})}}
	got := lines(status.DefaultText(d, taipei, ""))
	for i, want := range []string{"web  starting  0  -  -  starting", "docs  down  0  -  -  exit 1"} {
		if got[3+i] != want {
			t.Errorf("line %q, want %q", got[3+i], want)
		}
	}
}

// atTerminal is the default view as a terminal of width columns shows it,
// escape codes left out, under its command line.
func atTerminal(v status.DefaultView, width int) string {
	var b strings.Builder
	v.Write(textfmt.New(&b, textfmt.Styled, width))
	return "$ nestbox status\n" + regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(b.String(), "")
}

// expected is an expected file of the everyday commands.
func expected(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "app", "testdata", "everyday", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheStatusExampleReadsAsWrittenOnATerminalOf120ColumnsAndOf80(t *testing.T) {
	entry := fol("entry", "online", map[string]any{"claude_version": "2.1.345", "sessions": []any{session("studio/entry/1", at("12:57"))}})
	journal := fol("journal", "online", map[string]any{"claude_version": "2.1.345", "sessions": []any{session("studio/journal/1", at("12:41"))}})
	d := status.Doc{Host: host(map[string]any{"host": "studio", "nestbox": map[string]any{"version": "0.2.0"}, "observed_at": at("12:58"),
		"changes":     map[string]any{"pending": 2},
		"claude_code": map[string]any{"state": "ok", "version": "2.1.345"}}),
		Folders: []map[string]any{entry, journal,
			fol("web", "down", map[string]any{"reason": "exit 1", "claude_version": "2.1.348", "sessions": []any{gone("studio/web/1", "2026-12-15T10:02:00Z")}}),
			fol("docs", "online", map[string]any{"claude_version": "2.1.345", "sessions": []any{session("studio/docs/1", at("12:30")), session("studio/docs/2", at("12:00"))}})},
		Events: []status.EventItem{disk(1),
			{ID: 3, Code: "folder_down", Kind: "action", Folder: "web", Brief: "down 20m"},
			{ID: 5, Code: "hook_broken", Kind: "action", Folder: "web", Brief: "hook broken"},
			{ID: 4, Code: "session_open_failed", Kind: "action", Folder: "docs", Brief: "service full"}}}
	want := expected(t, "status.txt")
	for _, width := range []int{120, 80} {
		if got := atTerminal(status.BuildDefault(d, taipei, ""), width); got != want {
			t.Errorf("at %d columns\n%s\nwant\n%s", width, got, want)
		}
	}
	delete(d.Host, "changes")
	quiet := status.Doc{Host: d.Host, Folders: []map[string]any{entry, journal}}
	if got := atTerminal(status.BuildDefault(quiet, taipei, ""), 120); got != expected(t, "status-quiet.txt") {
		t.Errorf("nothing to handle\n%s", got)
	}
}

// switching is Claude Code on the way to 2.1.340.
func switching(stage string) map[string]any {
	return map[string]any{"claude_code": map[string]any{"state": "ok", "version": "2.1.339", "switch": map[string]any{"to": "2.1.340", "stage": stage}}}
}

func TestARolloutShowsBothVersionsTheStageAndTheProgressAndADifferentVersionIsTheWhy(t *testing.T) {
	d := status.Doc{Host: host(switching("rollout")), Folders: []map[string]any{
		fol("entry", "online", map[string]any{"claude_version": "2.1.340"}),
		fol("web", "online", map[string]any{"claude_version": "2.1.339"}),
		fol("docs", "online", map[string]any{"claude_version": "2.1.300"}),
		fol("old", "disabled", map[string]any{"claude_version": "unknown"})}}
	got := lines(status.DefaultText(d, time.UTC, ""))
	if got[0] != "box  online  nestbox 1.4.0  Claude Code 2.1.339 -> 2.1.340 (restarting the others; 1 of 3 folders on it)  login valid  zone +00:00" {
		t.Errorf("host line %q", got[0])
	}
	if got[5] != "docs  online  0  -  -  Claude Code 2.1.300" || got[4] != "web  online  0  -  -  -" || got[6] != "old  disabled  0  -  -  disabled" {
		t.Errorf("versions:\n%s", strings.Join(got, "\n"))
	}
	d.Host = host(switching("rollback"))
	if got := lines(status.DefaultText(d, time.UTC, "")); got[0] != "box  online  nestbox 1.4.0  Claude Code 2.1.339 (going back from 2.1.340)  login valid  zone +00:00" {
		t.Errorf("rollback host line %q", got[0])
	}
}

func TestTheMarksOfAFolderAreItsWhy(t *testing.T) {
	d := status.Doc{Host: host(nil), Folders: []map[string]any{
		fol("a", "online", map[string]any{"limited": true, "needs_restart": true, "other_account": true}),
		fol("b", "online", map[string]any{"pending_action": map[string]any{"action": "restart", "waiting_for": "hold"}, "settings_rolled_back": true}),
		fol("c", "online", map[string]any{"pending_action": map[string]any{"action": "restart", "waiting_for": "idle"}, "claude_version": "unknown"}),
		fol("d", "online", map[string]any{"limited": false}),
		fol("e", "online", map[string]any{"other_nestbox_version": "1.3.0"})}}
	got := lines(status.DefaultText(d, time.UTC, ""))
	for i, want := range []string{"a  online  0  -  -  restart needed, other account, limited", "b  online  0  -  -  cannot restart now, settings fell back",
		"c  online  0  -  -  Claude Code unknown", "d  online  0  -  -  -", "e  online  0  -  -  nestbox 1.3.0"} {
		if got[3+i] != want {
			t.Errorf("line %q, want %q", got[3+i], want)
		}
	}
}

func TestAFolderThatAnotherServerServesTooSaysSoBesideItsCause(t *testing.T) {
	by := func(who string) map[string]any {
		return map[string]any{"by": who, "pid": 4242, "since": "2026-12-28T10:00:00Z"}
	}
	d := status.Doc{Host: host(nil), Folders: []map[string]any{
		fol("entry", "online", map[string]any{"served_elsewhere": by("hand")}),
		fol("a", "online", map[string]any{"served_elsewhere": by("claude_service"), "limited": true}),
		fol("b", "starting", map[string]any{"served_elsewhere": by("hand"), "reason": "already_served"}),
		fol("c", "down", map[string]any{"served_elsewhere": by("hand"), "reason": "exit 69"}),
		fol("d", "online", map[string]any{"served_elsewhere": nil})}}
	got := lines(status.DefaultText(d, time.UTC, ""))
	for i, want := range []string{"entry  online  0  -  -  also served by hand",
		"a  online  0  -  -  also served by Claude Code, limited",
		"b  starting  0  -  -  also served by hand, waiting for Claude Code to accept it",
		"c  down  0  -  -  exit 69, also served by hand", "d  online  0  -  -  -"} {
		if got[3+i] != want {
			t.Errorf("line %q, want %q", got[3+i], want)
		}
	}
	full := status.Text(d, time.UTC)
	for _, want := range []string{
		"\n  Also served by hand, process 4242 since 2026-12-28 10:00: end that server.\n",
		"\n  Also served by Claude Code, process 4242 since 2026-12-28 10:00: end that server, or run 'nestbox disable a'.\n",
		"\n  Also served by hand, process 4242 since 2026-12-28 10:00: end that server, or run 'nestbox disable b'.\n"} {
		if strings.Count(full, want) != 1 {
			t.Errorf("no %q in\n%s", want, full)
		}
	}
	if n := strings.Count(full, "\n  Also served by "); n != 4 {
		t.Errorf("%d folders say it", n)
	}
}

func TestTheHostLineNamesWhatCannotBeReadAndTheStateOfClaudeCode(t *testing.T) {
	d := status.Doc{Host: host(map[string]any{"claude_code": map[string]any{"state": "repairing", "version": ""},
		"logins": []any{map[string]any{"state": "invalid"}}, "keeper": map[string]any{"state": "unknown"}}),
		Folders: []map[string]any{fol("web", "online", nil)}}
	if got := lines(status.DefaultText(d, time.UTC, ""))[0]; got != "box  online  nestbox 1.4.0  Claude Code repairing  login invalid  keeper unknown  zone +00:00" {
		t.Errorf("host line %q", got)
	}
	d.Host["claude_code"] = map[string]any{"state": "unavailable", "version": ""}
	delete(d.Host, "logins")
	if got := lines(status.DefaultText(d, time.UTC, ""))[0]; !strings.Contains(got, "Claude Code unavailable  login unknown") {
		t.Errorf("host line %q", got)
	}
}

func TestNamingAFolderShowsTheHostLineAndThatFoldersRowOnly(t *testing.T) {
	d := status.Doc{Host: host(nil), Folders: []map[string]any{fol("web", "online", nil), fol("docs", "down", nil)},
		Events: []status.EventItem{
			{ID: 1, Code: "folder_down", Kind: "action", Folder: "docs", Brief: "down 20m"},
			{ID: 2, Code: "disk_low", Kind: "action", Brief: "low disk"}}}
	text := status.DefaultText(d, time.UTC, "web")
	if want := "box  online  nestbox 1.4.0  Claude Code 2.1.339  login valid  zone +00:00\n\n" +
		"FOLDER  STATE  SESSIONS  LAST ACTIVE  EVENTS  REASON\nweb  online  0  -  -  -\n"; text != want {
		t.Errorf("one folder:\n%s", text)
	}
}

func TestTheStatusToolGivesTheDefaultTextOrWithVerboseTheFullOneAndCanNameAFolder(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web", "docs"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	online.c.Publish(facts.SetOnline(ipc.Folder("docs"), facts.Verdict{State: "online"}))
	h.Settle()
	one := toolText(t, h, status.ToolStatus, map[string]any{"folder": "web"})
	if strings.Contains(one, "docs") || !strings.Contains(one, "web") || strings.Contains(one, "more") {
		t.Errorf("one folder:\n%s", one)
	}
	full := toolText(t, h, status.ToolStatus, map[string]any{"folder": "web", "verbose": true})
	if strings.Contains(full, "\ndocs, read") || !strings.Contains(full, "\nweb, read") || !strings.Contains(full, "values at their normal state") || strings.Contains(full, "FOLDER") {
		t.Errorf("one folder, full:\n%s", full)
	}
	r := h.Tool("web", "c1", status.ToolStatus, map[string]any{"folder": "nowhere"})
	if r.OK || r.Error.Code != "folder_not_found" {
		t.Errorf("an unknown folder: %+v", r)
	}
}

func TestTheTerminalGetsTheDocumentAndTheDefaultTextOrWithVerboseTheDocumentAlone(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}})
	var r status.StatusReply
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{}), &r)
	if r.Text == "" || len(r.Doc.Folders) != 2 || r.Doc.Sources["summary"].Source == "" {
		t.Errorf("default reply: %+v", r)
	}
	r = status.StatusReply{}
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{Verbose: true}), &r)
	if r.Text != "" || len(r.Doc.Folders) != 2 {
		t.Errorf("full reply: %+v", r)
	}
	r = status.StatusReply{}
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{Short: "web"}), &r)
	if len(r.Doc.Folders) != 1 || r.Doc.Folders[0]["folder"] != "web" || strings.Contains(r.Text, "entry") {
		t.Errorf("one folder: %+v", r)
	}
	bad := h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{Short: "nowhere"})
	if bad.OK || bad.Error.Exit != api.ExitError {
		t.Errorf("an unknown folder: %+v", bad)
	}
}

func TestAValueTheDefaultTextShowsAsUnknownNamesWhereItIsReadFrom(t *testing.T) {
	d := status.Doc{Host: host(map[string]any{"claude_code": map[string]any{"state": "ok", "version": ""},
		"logins": []any{map[string]any{"state": "unknown"}}, "keeper": map[string]any{"state": "unknown"}}),
		Folders: []map[string]any{fol("web", "unknown", nil)},
		Sources: map[string]status.Source{"claude_code": {Source: "Claude Code versions"},
			"logins": {Source: "claude auth status"}, "keeper": {Source: "keeper"},
			"folders.web.state": {Source: "online verdict"}}}
	got := lines(status.DefaultText(d, time.UTC, ""))
	if want := "box  online  nestbox 1.4.0  Claude Code unknown, from Claude Code versions  " +
		"login unknown, from claude auth status  keeper unknown, from keeper  zone +00:00"; got[0] != want {
		t.Errorf("host line\n%q\nwant\n%q", got[0], want)
	}
	if want := "web  unknown, from online verdict  0  -  -  state unknown"; got[3] != want {
		t.Errorf("folder row\n%q\nwant\n%q", got[3], want)
	}
	// Without a recorded source the word stays alone.
	d.Sources = nil
	if got := lines(status.DefaultText(d, time.UTC, "")); !strings.Contains(got[0], "Claude Code unknown  login unknown  keeper unknown") ||
		!strings.HasPrefix(got[3], "web  unknown  0") {
		t.Errorf("without sources:\n%s", strings.Join(got, "\n"))
	}
}
