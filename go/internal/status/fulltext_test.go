package status_test

import (
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/status"
	"nestbox/internal/textfmt"
)

// fullDoc is a status as the JSON form gives it back: usage recording off,
// a login whose end is not known, kept blocked content with its caps, and a
// folder with one session and no reason.
func fullDoc(t *testing.T) status.Doc {
	t.Helper()
	raw := `{"host":{"host":"box","summary":"online","observed_at":"2026-12-01T09:00:00Z","nestbox":{"version":"1.4.0"},
	  "inbox":{"entry_sender_only":false,"blocked":{"bytes":192,"count":1,"caps":{"max_entry_kb":64,"retention":"720h","total_mb":100}}},
	  "usage":{"recording":{"interval":"10m","last_record_at":null,"on":false}},
	  "claude_code":{"version":"2.1.350","state":"ok","mode":"off","channel":"latest"},
	  "resources":{"claude_logs_outside":{"bytes":0,"path":"/home/u/.claude"}},
	  "logins":[{"account_changed":false,"expires":{"earlier":"unknown","later":"unknown"},"state":"valid"}]},
	 "folders":[{"folder":"entry","state":"online","reason":null,"claude_version":"2.1.350",
	  "hook_broken":false,"limited":false,"sandbox":{"in_effect":false,"source":""},
	  "sessions":[{"activity":"working","address":"box/entry/1","id":"pid:7","last_signal_at":"2026-12-01T08:58:00Z"}]}],
	 "events":[],"sources":{}}`
	var d status.Doc
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// in is the object of the host of a name, made where there is none.
func in(d status.Doc, object string) map[string]any {
	m, _ := d.Host[object].(map[string]any)
	if m == nil {
		m = map[string]any{}
		d.Host[object] = m
	}
	return m
}

// hasValue says whether the text has the line "label: value", the value
// aligned with its block's and nothing after it.
func hasValue(text, label, value string) bool {
	return regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(label) + `: +` + regexp.QuoteMeta(value) + `$`).MatchString(text)
}

// row is the line of a folder in the table of the full text.
func row(text, short string) string {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(short) + `  .*$`).FindString(text)
}

func full(d status.Doc) string { return status.Text(d, time.UTC) }

func TestAFeatureThatIsOffIsOneWordAndNeverLeftOut(t *testing.T) {
	d := fullDoc(t)
	in(d, "nestbox")["mode"], in(d, "nestbox")["outcome"], in(d, "nestbox")["reason"] = "off", "not_checked", "no_release_key"
	in(d, "backup")["destination"] = nil
	text := full(d)
	for _, label := range []string{"Usage history", "Claude Code updates", "Nestbox updates", "Backup"} {
		if !hasValue(text, label, "off") {
			t.Errorf("the text lacks %s: off:\n%s", label, text)
		}
	}
	if !strings.HasSuffix(row(text, "entry"), "  sandbox off") {
		t.Errorf("the sandbox: %q", row(text, "entry"))
	}
	if strings.Contains(text, "10m") || strings.Contains(text, "latest") || strings.Contains(text, "senders") {
		t.Errorf("a feature that is off shows its other values, or a setting its default:\n%s", text)
	}
	in(d, "usage")["recording"] = map[string]any{"on": true, "interval": "10m"}
	in(d, "inbox")["entry_sender_only"] = true
	if text := full(d); !hasValue(text, "Usage history", "on, every 10m") || !hasValue(text, "Entry sees senders only", "yes") {
		t.Errorf("turned on:\n%s", text)
	}
}

// The full text says whether there is a newer version, when that was looked for last and
// since when it fails, of nestbox as of Claude Code.
func TestTheFullTextSaysWhatTheLastCheckFound(t *testing.T) {
	for want, c := range map[string]map[string]any{
		"auto; up to date; last check 2026-12-01 08:00":                                   {"outcome": "up_to_date", "last_check_at": "2026-12-01T08:00:00Z"},
		"auto; new version 1.5.0; the last try failed: no; last check 2026-12-01 08:00":   {"outcome": "new_version", "available": "1.5.0", "last_try": "the last try failed: no", "last_check_at": "2026-12-01T08:00:00Z"},
		"auto; new version 1.5.0; last check 2026-12-01 08:00":                            {"outcome": "new_version", "available": "1.5.0", "last_check_at": "2026-12-01T08:00:00Z"},
		"auto; 1.5.0 needs 'nestbox update'; last check 2026-12-01 08:00":                 {"outcome": "waiting", "available": "1.5.0", "last_check_at": "2026-12-01T08:00:00Z"},
		"auto, installed by the platform; not checked: the platform installs the updates": {"outcome": "not_checked", "reason": "platform_updates", "updated_by": "platform"},
		"auto; last check failed; last check 2026-12-01 08:00; no check has succeeded since 2026-12-01 07:00": {"outcome": "check_failed", "reason": "check_failed",
			"last_check_at": "2026-12-01T08:00:00Z", "check_failed_since": "2026-12-01T07:00:00Z"},
		"auto; last check failed; last check 2026-12-01 08:00; warning: no check has succeeded since 2026-11-28 07:00": {"outcome": "check_failed", "reason": "check_failed",
			"last_check_at": "2026-12-01T08:00:00Z", "check_failed_since": "2026-11-28T07:00:00Z"},
	} {
		d := fullDoc(t)
		d.CheckFailedAfter = 48 * time.Hour
		c["mode"], c["version"] = "auto", "1.4.0"
		d.Host["nestbox"] = c
		if text := full(d); !hasValue(text, "Nestbox updates", want) {
			t.Errorf("want %q in\n%s", want, text)
		}
	}
	d := fullDoc(t)
	at := "2026-12-01T08:55:00Z"
	in(d, "nestbox")["switch"] = map[string]any{"to": "1.5.0", "stage": "warden", "ends_at": "2026-12-01T09:05:00Z"}
	in(d, "claude_code")["last_switch"] = map[string]any{"from": "2.1.340", "to": "2.1.350", "at": at, "outcome": "done", "notes": []any{"a", "b"}}
	text := full(d)
	if !hasValue(text, "Nestbox switch", "switching to 1.5.0: starting its background process, done about 09:05") ||
		!hasValue(text, "Last Claude Code update", "2.1.340 to 2.1.350, 2026-12-01 08:55, by itself; nestbox version has 2 notes on it") {
		t.Errorf("the switches:\n%s", text)
	}
}

// The files Claude Code keeps outside the data location are at their normal
// state below limits.log_total_mb as the host sets it, which the value
// carries; with the cap off there is nothing they are measured against.
func TestClaudeCodesFilesOutsideAreNormalBelowTheLogTotalCapAsSet(t *testing.T) {
	d := fullDoc(t)
	for _, tc := range []struct {
		limit any
		shown bool
	}{{float64(1000), false}, {float64(100), true}, {nil, false}} {
		in(d, "resources")["claude_logs_outside"] = map[string]any{"bytes": float64(600 << 20), "path": "/home/u/.claude", "limit_mb": tc.limit}
		if text := full(d); hasValue(text, "Claude Code's files", "600 MB of sessions in /home/u/.claude, outside nestbox's log limits") != tc.shown {
			t.Errorf("600 MB against a cap of %v: want it shown %v:\n%s", tc.limit, tc.shown, text)
		}
	}
}

// A value that could not be read keeps where it was to be read from, the
// one value of the full text that names its source.
func TestAnUnknownValueOfTheFullTextNamesItsSource(t *testing.T) {
	d := fullDoc(t)
	block := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f := d.Folders[0]
	f["memory_mb"], f["logs_mb"], f["hook_broken"], f["expires"] = nil, 7, true, nil
	f["not_read"] = []any{"memory_mb", "expires"}
	in(d, "inbox")["blocked"], in(d, "inbox")["not_read"] = nil, []any{"blocked"}
	d.Sources = map[string]status.Source{"folders.entry.memory_mb": {Source: "process table", ReadAt: block}, "folders.entry.hook_broken": {Source: "hook reports", ReadAt: block},
		"folders.entry.expires": {Source: "folders.toml", ReadAt: block}, "inbox.blocked": {Source: "kept blocked content", ReadAt: block.Add(-6 * time.Minute)}}
	text := full(d)
	if got := row(text, "entry"); got != "entry  -  -  unknown  7 MB  1  -  hook broken, sandbox off, expires unknown, from folders.toml" ||
		!strings.Contains(text, "\n  Memory unknown, from process table.\n") {
		t.Errorf("the row: %q", got)
	}
	if !hasValue(text, "Blocked content", "unknown, from kept blocked content, read 2026-12-01 08:54") {
		t.Errorf("the text:\n%s", text)
	}
}

// The time a value must be read before its block to say when is the
// declared fixed value: five minutes.
func TestAValueReadFiveMinutesBeforeItsBlockSaysWhen(t *testing.T) {
	if status.StaleAfter != 5*time.Minute {
		t.Fatalf("status_stale_after is %v", status.StaleAfter)
	}
	block := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for at, note := range map[time.Duration]string{status.StaleAfter: ", read 2026-12-01 08:55", status.StaleAfter - time.Second: ""} {
		d := fullDoc(t)
		d.Folders[0]["memory_mb"] = 9
		read := status.Source{Source: "x", ReadAt: block.Add(-at)}
		d.Sources = map[string]status.Source{"inbox.blocked": read, "logins": read, "folders.entry.memory_mb": read}
		text := full(d)
		if !hasValue(text, "Blocked content", "1 item, 192 B"+note) || !hasValue(text, "Login", "valid, expiry unknown"+note) {
			t.Errorf("read %v before its block:\n%s", at, text)
		}
		want := "\nFolders, read 2026-12-01 09:00\n"
		if note != "" {
			want = "\nFolders, read 2026-12-01 09:00; memory and logs read 2026-12-01 08:55\n"
		}
		if !strings.Contains(text, want) {
			t.Errorf("the folders' heading, read %v before:\n%s", at, text)
		}
	}
}

// ten is a status of ten folders, all alike but for what differ changes.
func ten(t *testing.T, differ func(i int, f map[string]any)) status.Doc {
	t.Helper()
	d := fullDoc(t)
	d.Folders = nil
	for i := range 10 {
		f := map[string]any{"folder": "entry", "state": "online", "claude_version": "2.1.350", "memory_mb": 100 + i, "logs_mb": i, "limited": false,
			"last_restart": map[string]any{"at": "2026-12-01T08:30:00Z", "reason": "requested"}, "can_bypass_confirmation": true,
			"sandbox": map[string]any{"in_effect": true, "source": "/w/settings.json"}, "sessions": []any{session("box/x/1", at("08:58"))}}
		if i > 0 {
			f["folder"] = "folder" + strconv.Itoa(i)
		}
		differ(i, f)
		d.Folders = append(d.Folders, f)
	}
	in(d, "claude_code")["version"], in(d, "claude_code")["state"] = "2.1.350", "ok"
	return d
}

func TestWhatIsTheSameInEveryFolderIsOneLineOfTheHost(t *testing.T) {
	text := full(ten(t, func(_ int, f map[string]any) { f["other_account"] = true }))
	for label, value := range map[string]string{"Sandbox": "on, from /w/settings.json in every folder", "Commands can edit nestbox's files": "yes in every folder", "Every folder": "other account"} {
		if !hasValue(text, label, value) {
			t.Errorf("the text lacks %s: %s:\n%s", label, value, text)
		}
	}
	if got := row(text, "folder3"); got != "folder3  2026-12-01 08:30  a request  103 MB  3 MB  1  -  -" {
		t.Errorf("a row says it again: %q", got)
	}
	if strings.Count(text, "\nfolder") != 9 || !strings.Contains(text, "\n10 active sessions; run 'nestbox sessions' to list them.\n") {
		t.Errorf("the text:\n%s", text)
	}
	// In one of them it is another: each row says its own.
	text = full(ten(t, func(i int, f map[string]any) {
		if i == 4 {
			f["sandbox"], f["other_account"] = map[string]any{"in_effect": false}, false
		} else {
			f["other_account"] = true
		}
	}))
	if strings.Contains(text, "Sandbox:") || strings.Contains(text, "Every folder:") || !strings.HasSuffix(row(text, "folder3"), "  other account, sandbox on") || !strings.HasSuffix(row(text, "folder4"), "  -  sandbox off") {
		t.Errorf("one differs:\n%s", text)
	}
	// The files that say so can be each folder's own.
	text = full(ten(t, func(i int, f map[string]any) {
		f["sandbox"] = map[string]any{"in_effect": true, "source": "/w/" + strconv.Itoa(i)}
	}))
	if !hasValue(text, "Sandbox", "on in every folder") {
		t.Errorf("other files:\n%s", text)
	}
}

func TestAHostWithoutFoldersHasNoTable(t *testing.T) {
	d := fullDoc(t)
	d.Folders = nil
	if text := full(d); strings.Contains(text, "FOLDER") || strings.Contains(text, "sessions'") {
		t.Errorf("the text:\n%s", text)
	}
}

// marked is a folder of which there is much to say.
func marked(f map[string]any) {
	f["state"], f["reason"] = "down", "exit 1"
	f["pending_version"], f["new_computer"], f["expiry_blocked"] = "2.1.360", true, "the disk is full"
	f["expires"] = map[string]any{"at": "2027-01-31T08:00:00Z", "action": "disable"}
	f["served_elsewhere"] = map[string]any{"by": "hand", "pid": 4242, "since": "2026-12-01T07:00:00Z"}
	f["pending_action"] = map[string]any{"action": "restart", "reason": "renewal", "waiting_for": "idle", "since": "2026-12-01T08:00:00Z"}
	f["sandbox"], f["can_bypass_confirmation"] = map[string]any{"in_effect": false}, false
}

// At a narrow terminal nothing of a folder's marks is cut: they go below its row, and what
// needs a sentence stands below them.
func TestTheFullTextFitsATerminalOf80And120And200Columns(t *testing.T) {
	d := ten(t, func(i int, f map[string]any) {
		if i == 2 {
			marked(f)
		}
	})
	for _, width := range []int{80, 120, 200} {
		var b strings.Builder
		status.WriteText(textfmt.New(&b, textfmt.Styled, width), d, time.UTC, "")
		text := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(b.String(), "")
		if os.Getenv("NESTBOX_SHOW_STATUS") != "" {
			t.Logf("%d columns\n%s", width, text)
		}
		for l := range strings.Lines(text) {
			if len(strings.TrimRight(l, "\n")) > width {
				t.Errorf("at %d columns a line has %d: %s", width, len(l), l)
			}
		}
		words := strings.Join(strings.Fields(text), " ")
		for _, want := range []string{"down: exit 1, also served by hand, restart when idle, goes to Claude Code 2.1.360, registered as another computer, expires 2027-01-31 08:00 (disable), expiry blocked, sandbox off",
			"Also served by hand, process 4242 since 2026-12-01 07:00: end that server, or run 'nestbox disable folder2'.", "Waiting since 2026-12-01 08:00: a restart for a login renewal, until the folder is idle.", "Its expiry cannot be prepared: the disk is full."} {
			if !strings.Contains(words, want) {
				t.Errorf("at %d columns the text lacks %q:\n%s", width, want, text)
			}
		}
	}
}

func TestOneFolderHasLinesOfItsOwnInPlaceOfTheTable(t *testing.T) {
	d := ten(t, func(i int, f map[string]any) {
		if i == 2 {
			marked(f)
		}
	})
	d.Folders = d.Folders[2:3]
	d.Events = []status.EventItem{{ID: 3, Code: "folder_down", Kind: "action", Folder: "folder2"}}
	var b strings.Builder
	status.WriteText(textfmt.New(&b, textfmt.Plain, 0), d, time.UTC, "folder2")
	text := b.String()
	for label, value := range map[string]string{"State": "down: exit 1", "Last restart": "2026-12-01 08:30, after a request", "Memory": "102 MB", "Logs": "2 MB",
		"Sessions": "1, last active 2026-12-16 08:58", "Open events": "1", "Waiting": "since 2026-12-01 08:00, a restart for a login renewal, until the folder is idle",
		"Served elsewhere": "by hand, process 4242 since 2026-12-01 07:00: end that server, or run 'nestbox disable folder2'.", "Expiry blocked": "the disk is full", "Sandbox": "off"} {
		if !hasValue(text, label, value) {
			t.Errorf("the text lacks %s: %s:\n%s", label, value, text)
		}
	}
	if strings.Contains(text, "FOLDER") || !strings.Contains(text, "\nfolder2, read 2026-12-01 09:00\n") || strings.Contains(text, "Mark:") {
		t.Errorf("the text:\n%s", text)
	}
}

// Nothing that the lists have is repeated: their numbers stand below, with the command.
func TestTheFullTextGivesSessionsAndEventsAsNumbers(t *testing.T) {
	d := fullDoc(t)
	d.Host["limits"] = []any{map[string]any{"name": "a", "text": "b"}}
	d.Events = []status.EventItem{disk(1), {ID: 2, Code: "hook_broken", Kind: "action", Folder: "entry", What: "No hook."}, {ID: 3, Code: "x", Kind: "record"}}
	text := full(d)
	tail := text[strings.Index(text, "2 open events"):]
	// Of the entry: hook_broken, limited, reason and its state online and its
	// version, the one in use; of the host the senders, Claude Code's files and its state.
	if want := "2 open events; run 'nestbox events' to list them.\n1 active session; run 'nestbox sessions' to list it.\n" +
		"8 values at their normal state are not shown, and 1 limit applies; run 'nestbox status --json --verbose' to list them.\n"; tail != want {
		t.Errorf("the lines below are\n%s\nwant\n%s", tail, want)
	}
	for _, banned := range []string{"box/entry/1", "disk_low", "No hook", "pid:7", "=", "schema", "source "} {
		if strings.Contains(text, banned) {
			t.Errorf("the text holds %q:\n%s", banned, text)
		}
	}
	if !strings.HasSuffix(row(text, "entry"), "  1  1  sandbox off") {
		t.Errorf("the row: %q", row(text, "entry"))
	}
}

func TestTheFullTextNamesTheSystemServiceOnTheStartAtBootLine(t *testing.T) {
	d := fullDoc(t)
	in(d, "install")["start_at_boot"] = map[string]any{"state": "ok", "checked_at": "2026-12-01T08:00:00Z", "when": "none", "todo": "nestbox autostart on"}
	in(d, "install")["system_service"] = map[string]any{"name": "nestbox.keeper.1a2b3c4d", "definition": "/home/u/Library/LaunchAgents/nestbox.keeper.1a2b3c4d.plist"}
	if text := full(d); !hasValue(text, "Start at boot", "ok, not at boot (nestbox autostart on), checked 2026-12-01 08:00, system service nestbox.keeper.1a2b3c4d") || strings.Contains(text, "LaunchAgents") {
		t.Errorf("the start-at-boot line:\n%s", text)
	}
	in(d, "install")["start_at_boot"], in(d, "install")["system_service"] = map[string]any{"state": "ok", "checked_at": "2026-12-01T08:00:00Z", "when": "boot", "by": "Claude Code"}, nil
	if text := full(d); !hasValue(text, "Start at boot", "ok at boot, started by Claude Code, checked 2026-12-01 08:00") {
		t.Errorf("who starts nestbox with the host is not said:\n%s", text)
	}
}

func TestEachReasonOfARestartHasItsWords(t *testing.T) {
	d := fullDoc(t)
	for reason, words := range map[string]string{"exited": "its exit", "system_service": "a nestbox restart", "requested": "a request", "a_new_one": "a new one"} {
		d.Folders[0]["last_restart"] = map[string]any{"at": "2026-12-01T08:30:00Z", "reason": reason}
		if got := row(full(d), "entry"); !strings.HasPrefix(got, "entry  2026-12-01 08:30  "+words+"  -  -  1") {
			t.Errorf("last restart by %s: %q", reason, got)
		}
	}
}

// A field that a module gives and the answer's form does not have is in the full text.
func TestAFieldThatTheFormDoesNotHaveIsInTheFullText(t *testing.T) {
	d := fullDoc(t)
	d.Host["tea"], in(d, "inbox")["pots"], d.Folders[0]["cups"] = map[string]any{"warm": true, "for": "two"}, 3, 4
	text := full(d)
	if !hasValue(text, "tea.for", "two") || !hasValue(text, "tea.warm", "true") || !hasValue(text, "inbox.pots", "3") || !strings.HasSuffix(row(text, "entry"), "cups 4") {
		t.Errorf("the text:\n%s", text)
	}
}

// A field with the rows of services that has none is a value at its normal state;
// one with a row has a block of its own.
func TestNoServiceOfAnExtensionIsCountedAsAValueNotShown(t *testing.T) {
	count := func(host map[string]any) int {
		d := fullDoc(t)
		maps.Copy(d.Host, host)
		m := regexp.MustCompile(`\n(\d+) values at their normal state`).FindStringSubmatch(full(d))
		if m == nil {
			t.Fatal("no count")
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	without := count(nil)
	service := map[string]any{"name": "notes", "state": "running", "restarts": 0, "memory_mb": 1, "logs_mb": 0, "log": "/l"}
	if n := count(map[string]any{"extensions": map[string]any{"services": []any{}}}); n != without+1 {
		t.Errorf("%d values not shown with no service, %d without the field", n, without)
	}
	if n := count(map[string]any{"extensions": map[string]any{"services": []any{service}}}); n != without {
		t.Errorf("%d values not shown with a service, %d without the field", n, without)
	}
}

// What could not be read is not told as none, in the table, in one folder's lines and in
// the row of a service.
func TestWhatCouldNotBeReadIsNotToldAsNone(t *testing.T) {
	d := fullDoc(t)
	f := d.Folders[0]
	f["last_restart"], f["sessions"], f["state"], f["reason"] = nil, nil, "unknown", "unreachable"
	f["not_read"] = []any{"last_restart", "sessions"}
	d.EventsUnread = true
	d.Host["logins"] = []any{map[string]any{"state": "unknown"}}
	d.Host["keeper"] = map[string]any{"state": "unknown"}
	in(d, "usage")["recording"] = map[string]any{"on": true, "interval": "10m", "not_read": []any{"last_record_at"}}
	d.Host["extensions"] = map[string]any{"services": []any{map[string]any{"name": "notes", "state": "held", "reason": "not_allowed", "restarts": 0, "not_read": []any{"memory_mb"}}}}
	d.Host["jobs"] = map[string]any{"services": nil, "later": nil, "not_read": []any{"services", "later"}}
	d.Sources = map[string]status.Source{"folders.entry.last_restart": {Source: "online"}, "folders.entry.sessions": {Source: "hook signals"}, "events": {Source: "the events"},
		"logins": {Source: "claude auth status"}, "keeper": {Source: "keeper"}, "extensions.services.notes.memory_mb": {Source: "process table"}, "jobs": {Source: "a"}}
	text := full(d)
	if got := row(text, "entry"); !strings.HasPrefix(got, "entry  unknown  -  -  -  unknown  unknown  state unknown: ") {
		t.Errorf("the row: %q", got)
	}
	for _, want := range []string{"\n  Sessions unknown, from hook signals.\n", "\n  Last restart unknown, from online.\n", "\n  Memory unknown, from process table.\n",
		"\nnotes  held: ", "\nServices of jobs: unknown, from a\n", "\nThe open events could not be read.\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
	for label, value := range map[string]string{"Login": "unknown, from claude auth status", "Keeper": "unknown, from keeper", "Usage history": "on, every 10m, last reading unknown", "jobs.later": "unknown, from a"} {
		if !hasValue(text, label, value) {
			t.Errorf("the text lacks %s: %s:\n%s", label, value, text)
		}
	}
	var b strings.Builder
	status.WriteText(textfmt.New(&b, textfmt.Plain, 0), d, time.UTC, "entry")
	for label, value := range map[string]string{"Open events": "unknown, from the events", "Sessions": "unknown, from hook signals", "Last restart": "unknown, from online"} {
		if !hasValue(b.String(), label, value) {
			t.Errorf("one folder lacks %s: %s:\n%s", label, value, b.String())
		}
	}
}

func TestDuringARolloutAFolderOnTheNewVersionSaysSo(t *testing.T) {
	d := ten(t, func(i int, f map[string]any) {
		if i == 1 {
			f["claude_version"] = "2.1.360"
		}
	})
	in(d, "claude_code")["switch"] = map[string]any{"to": "2.1.360", "stage": "rollout"}
	if got := row(full(d), "folder1"); !strings.HasSuffix(got, "  Claude Code 2.1.360") {
		t.Errorf("the row: %q", got)
	}
	in(d, "claude_code")["switch"], in(d, "claude_code")["state"] = nil, "repairing"
	if text := full(d); !hasValue(text, "Claude Code", "2.1.350, repairing") {
		t.Errorf("being repaired:\n%s", text)
	}
}

func TestWhatWaitsForAnIdleFolderAndIsNoRestartIsNamed(t *testing.T) {
	for reason, want := range map[string]string{"disable": "disabling the folder", "remove": "removing the folder", "expiry": "its expiry"} {
		d := fullDoc(t)
		d.Folders[0]["pending_action"] = map[string]any{"action": "callback", "reason": reason, "waiting_for": "idle", "since": "2026-12-01T08:00:00Z"}
		if text := full(d); !strings.Contains(text, "\n  Waiting since 2026-12-01 08:00: "+want+", until the folder is idle.\n") || !strings.Contains(row(text, "entry"), reason+" when idle") {
			t.Errorf("%s:\n%s", reason, text)
		}
	}
}

func TestWhatWaitsIsSaidWithItsCauseAndTime(t *testing.T) {
	for waiting, until := range map[string]string{"idle": "until the folder is idle", "hold": "until what keeps it from restarting is gone", "other_account_session": "until a session of another account is idle"} {
		d := fullDoc(t)
		d.Folders[0]["pending_action"] = map[string]any{"action": "restart", "reason": "apply", "waiting_for": waiting, "since": "2026-12-01T08:00:00Z"}
		d.Folders[0]["limited"], d.Folders[0]["settings_rolled_back"] = true, true
		d.Sources = map[string]status.Source{"folders.entry.settings_rolled_back": {Source: "x", ReadAt: time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)}}
		text := full(d)
		if !strings.Contains(text, "\n  Waiting since 2026-12-01 08:00: a restart for new start options, "+until+".\n") ||
			!strings.Contains(text, "\n  Its settings fell back at 2026-12-01 06:00.\n") || !strings.Contains(row(text, "entry"), "limited") {
			t.Errorf("waiting for %s:\n%s", waiting, text)
		}
	}
}

func TestAStateIsOnEachFoldersOwnRowAndASentenceIsNotLostToTheHost(t *testing.T) {
	text := full(ten(t, func(_ int, f map[string]any) {
		f["state"], f["reason"] = "down", "exit 1"
		f["served_elsewhere"] = map[string]any{"by": "hand", "pid": 7, "since": "2026-12-01T07:00:00Z"}
	}))
	if strings.Contains(text, "Every folder: ") || !strings.HasSuffix(row(text, "folder3"), "  down: exit 1, also served by hand") || strings.Count(text, "\n  Also served by hand, process 7") != 10 {
		t.Errorf("the text:\n%s", text)
	}
}

func TestALoginSaysWhenItEndsAndWhetherTheAccountIsAnother(t *testing.T) {
	for want, l := range map[string]map[string]any{
		"valid, expires 2027-01-01 10:00, account ab, another account than before": {"account": "ab", "account_changed": true, "expires": map[string]any{"earlier": "2027-01-01T10:00:00Z", "later": "2027-01-01T10:00:00Z"}},
		"valid, expires between 2027-01-01 10:00 and 2027-01-02 10:00":             {"expires": map[string]any{"earlier": "2027-01-01T10:00:00Z", "later": "2027-01-02T10:00:00Z"}},
	} {
		d := fullDoc(t)
		l["state"] = "valid"
		d.Host["logins"] = []any{l}
		if text := full(d); !hasValue(text, "Login", want) {
			t.Errorf("want %q in\n%s", want, text)
		}
	}
}

// Objects that are not there give no line, and nothing that is not known.
func TestADocumentWithoutItsObjectsGivesNoWrongLine(t *testing.T) {
	d := fullDoc(t)
	d.Host = map[string]any{"install": map[string]any{"start_at_boot": nil, "link": map[string]any{"state": "none"}}, "usage": map[string]any{"recording": nil}, "logins": nil, "claude_code": nil}
	for _, folders := range [][]map[string]any{d.Folders, {{}}, nil} {
		d.Folders = folders
		if text := full(d); regexp.MustCompile(`(?m): *$|Usage history|Command link`).MatchString(text) {
			t.Errorf("the text:\n%s", text)
		}
	}
}

// A sentence stands below a row also where the row fits the window, and a command in it is
// not broken.
func TestTheSentencesBelowARowAreWholeAtAnyWidth(t *testing.T) {
	d := fullDoc(t)
	marked(d.Folders[0])
	d.Folders[0]["folder"] = "customer-portal-frontend"
	for _, width := range []int{100, 200, 400} {
		var b strings.Builder
		status.WriteText(textfmt.New(&b, textfmt.Styled, width), d, time.UTC, "")
		if text := b.String(); !strings.Contains(text, "'nestbox disable customer-portal-frontend'.") || !strings.Contains(text, "\n  Waiting since ") {
			t.Errorf("at %d columns:\n%s", width, text)
		}
	}
}
