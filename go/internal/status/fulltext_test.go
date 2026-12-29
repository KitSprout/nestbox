package status_test

import (
	"encoding/json"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/status"
)

// fullDoc is a status as the JSON form gives it back: usage recording off,
// a login whose end is not known, kept blocked content with its caps, and a
// folder with one session and no reason.
func fullDoc(t *testing.T) status.Doc {
	t.Helper()
	raw := `{"host":{"host":"box","summary":"online","observed_at":"2026-12-01T09:00:00Z","nestbox":{"version":"1.4.0"},
	  "inbox":{"entry_sender_only":false,"blocked":{"bytes":192,"count":1,"caps":{"max_entry_kb":64,"retention":"720h","total_mb":100}}},
	  "usage":{"recording":{"interval":"10m","last_record_at":null,"on":false}},
	  "claude_code":{"mode":"off","channel":"latest"},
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

func TestTheFullTextNeverLeavesOutAValueThatChangesWhatItsNeighboursMean(t *testing.T) {
	text := status.Text(fullDoc(t), time.UTC)
	for _, label := range []string{"usage_recording", "entry_sender_only", "sandbox", "claude_update"} {
		if !hasValue(text, label, "off") {
			t.Errorf("the text lacks %s: off:\n%s", label, text)
		}
	}
	if strings.Contains(text, "10m") || strings.Contains(text, "latest") {
		t.Errorf("a feature that is off shows its other values:\n%s", text)
	}
}

func TestTheFullTextLeavesOutTheBlockedCapsAndSmallOutsideFilesAndSaysTheBypassMarkOnTheSandboxLine(t *testing.T) {
	d := fullDoc(t)
	d.Folders[0]["can_bypass_confirmation"] = true
	text := status.Text(d, time.UTC)
	for _, banned := range []string{"caps", "max_entry", "claude_logs_outside", "can_bypass_confirmation"} {
		if strings.Contains(text, banned) {
			t.Errorf("the text holds %q:\n%s", banned, text)
		}
	}
	if !hasValue(text, "sandbox", "off: commands can edit nestbox's files") {
		t.Errorf("the sandbox line does not say what the bypass mark means:\n%s", text)
	}
	// Files Claude Code keeps outside the data location need no attention
	// until they take much room; then the line says what they are.
	in(d, "resources")["claude_logs_outside"] = map[string]any{"bytes": float64(2048), "path": "/home/u/.claude"}
	if text := status.Text(d, time.UTC); strings.Contains(text, "claude_logs_outside") {
		t.Errorf("a few KB of Claude Code's files outside are shown:\n%s", text)
	}
	in(d, "resources")["claude_logs_outside"] = map[string]any{"bytes": float64(600 << 20), "path": "/home/u/.claude", "limit_mb": float64(500)}
	if text := status.Text(d, time.UTC); !hasValue(text, "claude_logs_outside",
		"600 MB of Claude Code's session files in /home/u/.claude, outside nestbox's log limits") {
		t.Errorf("Claude Code's files outside that take room are not said in words:\n%s", text)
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
		if text := status.Text(d, time.UTC); strings.Contains(text, "claude_logs_outside") != tc.shown {
			t.Errorf("600 MB against a cap of %v: shown %v, want %v:\n%s", tc.limit, !tc.shown, tc.shown, text)
		}
	}
}

// A value that could not be read keeps where it was to be read from, the
// one value of the full text that names its source; read well before its
// block, it also says when.
func TestAnUnknownValueOfTheFullTextNamesItsSource(t *testing.T) {
	d := fullDoc(t)
	block := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d.Folders[0]["memory_mb"], d.Folders[0]["logs_mb"] = nil, nil
	d.Folders[0]["not_read"] = []any{"memory_mb", "logs_mb"}
	d.Folders[0]["hook_broken"] = true
	d.Sources = map[string]status.Source{
		"folders.entry.memory_mb":   {Source: "process table", ReadAt: block},
		"folders.entry.logs_mb":     {Source: "data location", ReadAt: block.Add(-6 * time.Minute)},
		"folders.entry.hook_broken": {Source: "hook reports", ReadAt: block},
	}
	text := status.Text(d, time.UTC)
	if !hasValue(text, "memory_mb", "unknown, from process table") {
		t.Errorf("an unknown value does not name its source:\n%s", text)
	}
	if !hasValue(text, "logs_mb", "unknown, from data location, read 2026-12-01 08:54") {
		t.Errorf("an unknown value read well before its block:\n%s", text)
	}
	if !hasValue(text, "hook_broken", "yes") {
		t.Errorf("a known value carries its source:\n%s", text)
	}
}

// The time a value must be read before its block to say when is the
// declared fixed value: five minutes.
func TestAValueReadFiveMinutesBeforeItsBlockSaysWhen(t *testing.T) {
	if status.StaleAfter != 5*time.Minute {
		t.Fatalf("status_stale_after is %v", status.StaleAfter)
	}
	d := fullDoc(t)
	block := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for at, note := range map[time.Duration]string{status.StaleAfter: ", read 2026-12-01 08:55", status.StaleAfter - time.Second: ""} {
		d.Sources = map[string]status.Source{"inbox.blocked": {Source: "kept blocked content", ReadAt: block.Add(-at)}}
		if text := status.Text(d, time.UTC); !hasValue(text, "blocked", "1 item, 192 B"+note) {
			t.Errorf("read %v before its block:\n%s", at, text)
		}
	}
}

func TestTheFullTextIsTheHostLineThenLabelValueLinesInWordsAndOneLineASession(t *testing.T) {
	d := fullDoc(t)
	in(d, "claude_code")["state"], in(d, "claude_code")["version"] = "ok", "2.1.350"
	text := status.Text(d, time.UTC)
	if first := strings.SplitN(text, "\n", 2)[0]; first != "box  online  nestbox 1.4.0  Claude Code 2.1.350  login valid  keeper unknown  zone +00:00" {
		t.Errorf("the first line is the default status's host line, not %q", first)
	}
	for label, value := range map[string]string{"logins": "valid, expiry unknown", "blocked": "1 item, 192 B",
		"claude_code": "2.1.350 ok", "session": "box/entry/1  working, last signal 2026-12-01 08:58"} {
		if !hasValue(text, label, value) {
			t.Errorf("the text lacks %s: %s:\n%s", label, value, text)
		}
	}
	for _, want := range []string{"\nHost, read 2026-12-01 09:00\n", "\nentry, read 2026-12-01 09:00\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
	// The folder's version equals the host's: a value at its normal state.
	for _, banned := range []string{"=", "pid:7", "limits", "schema", "nestbox_version", "version:", "sessions:", "source "} {
		if strings.Contains(text, banned) {
			t.Errorf("the text holds %q:\n%s", banned, text)
		}
	}
}

func TestTheFullTextCountsEveryValueItLeavesOutTheReasonIncluded(t *testing.T) {
	text := status.Text(fullDoc(t), time.UTC)
	// entry: hook_broken, limited, reason and its state online; the sandbox
	// is a switch, shown.
	if !strings.Contains(text, "\n  4 values at their normal state are not shown.\n") {
		t.Errorf("the folder's count line is not 4:\n%s", text)
	}
}

func TestAFeatureThatIsOnShowsItsValues(t *testing.T) {
	d := fullDoc(t)
	in(d, "usage")["recording"] = map[string]any{"on": true, "interval": "10m"}
	if text := status.Text(d, time.UTC); !hasValue(text, "usage_recording", "on, every 10m") {
		t.Errorf("the text:\n%s", text)
	}
}

func TestTheFullTextNamesTheSystemServiceOnTheStartAtBootLine(t *testing.T) {
	d := fullDoc(t)
	in(d, "install")["start_at_boot"] = map[string]any{"state": "ok", "checked_at": "2026-12-01T08:00:00Z", "when": "none", "todo": "nestbox autostart on"}
	in(d, "install")["system_service"] = map[string]any{"name": "nestbox.keeper.1a2b3c4d",
		"definition": "/home/u/Library/LaunchAgents/nestbox.keeper.1a2b3c4d.plist"}
	text := status.Text(d, time.UTC)
	taken := in(d, "install")["start_at_boot"]
	in(d, "install")["start_at_boot"] = map[string]any{"state": "ok", "checked_at": "2026-12-01T08:00:00Z", "when": "boot", "todo": "", "by": "Claude Code"}
	if other := status.Text(d, time.UTC); !strings.Contains(other, "ok at boot, started by Claude Code, checked ") {
		t.Errorf("who starts nestbox with the host is not said:\n%s", other)
	}
	in(d, "install")["start_at_boot"] = taken
	if !regexp.MustCompile(`(?m)^  start_at_boot: +ok, not at boot \(nestbox autostart on\), checked .*, system service nestbox\.keeper\.1a2b3c4d$`).MatchString(text) {
		t.Errorf("the start-at-boot line does not name the system service:\n%s", text)
	}
	if strings.Contains(text, "system_service") || strings.Contains(text, "LaunchAgents") {
		t.Errorf("the system service has a line of its own:\n%s", text)
	}
}

func TestTheFullTextGivesNoSourceAndAReadTimeOnlyForAValueReadWellBeforeItsBlock(t *testing.T) {
	d := fullDoc(t)
	block := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d.Sources = map[string]status.Source{
		"logins":                  {Source: "claude auth status", ReadAt: block.Add(-18 * time.Minute)},
		"inbox.blocked":           {Source: "kept blocked content", ReadAt: block.Add(-70 * time.Second)},
		"inbox.entry_sender_only": {Source: "host.toml", ReadAt: block},
	}
	text := status.Text(d, time.UTC)
	if strings.Contains(text, "[") {
		t.Errorf("a value carries its source:\n%s", text)
	}
	if !hasValue(text, "logins", "valid, expiry unknown, read 2026-12-01 08:42") {
		t.Errorf("a value read well before its block does not say when:\n%s", text)
	}
	if !hasValue(text, "blocked", "1 item, 192 B") || !hasValue(text, "entry_sender_only", "off") {
		t.Errorf("a value read about when its block was carries a time:\n%s", text)
	}
}

func TestASessionsTitleIsShownOnlyWhenItSaysMoreThanItsAddress(t *testing.T) {
	d := fullDoc(t)
	d.Folders[0]["sessions"] = []any{
		map[string]any{"activity": "idle", "address": "box/entry/1", "title": "entry/1", "last_signal_at": "2026-12-01T08:58:00Z"},
		map[string]any{"activity": "working", "address": "box/entry/2", "title": "entry/2 fix the build", "last_signal_at": "2026-12-01T08:59:00Z"},
	}
	text := status.Text(d, time.UTC)
	if !hasValue(text, "session", "box/entry/1  idle, last signal 2026-12-01 08:58") {
		t.Errorf("a title that only repeats the address is shown:\n%s", text)
	}
	if !hasValue(text, "session", `box/entry/2 "entry/2 fix the build"  working, last signal 2026-12-01 08:59`) {
		t.Errorf("a title with a topic is not shown:\n%s", text)
	}
}

func TestTheLastRestartIsItsTimeAndItsCauseInWords(t *testing.T) {
	d := fullDoc(t)
	for reason, words := range map[string]string{"exited": "after the service exited",
		"system_service": "when nestbox's system service restarted", "requested": "on request"} {
		d.Folders[0]["last_restart"] = map[string]any{"at": "2026-12-01T08:30:00Z", "reason": reason}
		if text := status.Text(d, time.UTC); !hasValue(text, "last_restart", "2026-12-01 08:30, "+words) {
			t.Errorf("last restart by %s:\n%s", reason, text)
		}
	}
}

func TestTheCountOfValuesNotShownIsWhatTheJSONHoldsAndTheTextDoesNotShow(t *testing.T) {
	for _, tc := range []struct {
		name            string
		sandbox, bypass any
		count           int
	}{
		// entry: hook_broken, limited, reason, its state online, and the
		// bypass mark: false where it is not on the sandbox's line.
		{"a sandbox on", map[string]any{"in_effect": true, "source": "/w/.claude/settings.json"}, false, 5},
		{"a sandbox off, no bypass", map[string]any{"in_effect": false, "source": ""}, false, 5},
		// The bypass mark is said on the sandbox's line.
		{"a sandbox off, the bypass mark", map[string]any{"in_effect": false, "source": ""}, true, 4},
	} {
		d := fullDoc(t)
		d.Folders[0]["sandbox"], d.Folders[0]["can_bypass_confirmation"] = tc.sandbox, tc.bypass
		text := status.Text(d, time.UTC)
		want := "\n  " + strconv.Itoa(tc.count) + " values at their normal state are not shown.\n"
		if !strings.Contains(text, want) {
			t.Errorf("%s: the folder's count line is not %d:\n%s", tc.name, tc.count, text)
		}
	}
}

// A field with the rows of services that has none is a value at its normal state;
// one with a row has a block of its own.
func TestNoServiceOfAnExtensionIsCountedAsAValueNotShown(t *testing.T) {
	count := func(host map[string]any) int {
		d := fullDoc(t)
		maps.Copy(d.Host, host)
		text := status.Text(d, time.UTC)
		m := regexp.MustCompile(`(?s)\nHost, read .*?\n  (\d+) values? at (?:its|their) normal state`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("no count in the host's block:\n%s", text)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	without := count(nil)
	row := map[string]any{"name": "notes", "state": "running", "restarts": 0, "memory_mb": 1, "logs_mb": 0, "log": "/l"}
	if n := count(map[string]any{"extensions": map[string]any{"services": []any{}}}); n != without+1 {
		t.Errorf("%d values not shown with no service, %d without the field", n, without)
	}
	if n := count(map[string]any{"extensions": map[string]any{"services": []any{row}}}); n != without {
		t.Errorf("%d values not shown with a service, %d without the field", n, without)
	}
}

// A build without a release key says so on the nestbox_update line, never
// "off" alone and never auto.
func TestTheNestboxUpdateLineOfABuildWithNoReleaseKeySaysSo(t *testing.T) {
	d := fullDoc(t)
	in(d, "nestbox")["mode"], in(d, "nestbox")["outcome"], in(d, "nestbox")["reason"] = "off", "not_checked", "no_release_key"
	text := status.Text(d, time.UTC)
	if !hasValue(text, "nestbox_update", "off: this build has no release key") {
		t.Errorf("the nestbox_update line:\n%s", text)
	}
}
