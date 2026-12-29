package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

// standIn is a nestbox that answers as the real one and writes down what it
// was asked.
func standIn(t *testing.T, dir string) string {
	exe := filepath.Join(dir, "nestbox")
	write(t, exe, `#!/bin/sh
echo "$*" >>"`+dir+`/asked"
case "$*" in
"status --json") echo '{"schema":3,"host":"studio","nestbox":{"version":"0.3.0"},"claude_code":{"version":"2.1.353"},"folders":[{"folder":"web","memory_mb":536}]}' ;;
"folders states "*) echo '{"schema":2,"rows":[{"folder":"web","since":"2026-12-21T04:00:00Z","reason":null,"state":"online","until":null}]}' ;;
"folders history "*) echo '{"schema":2,"rows":[{"day":"2026-12-21","folder":"web","restarts":2,"unplanned_restarts":1}]}' ;;
"events "*) echo '{"schema":3,"rows":[{"state":"record","created_at":"2026-12-21T05:00:00Z","closed_at":null}]}' ;;
"diag perf "*) echo 'error: the logs could not be read' >&2; exit 1 ;;
esac
`)
	return exe
}

func TestEverySourceIsReadAndTheOnesMissingAreNamed(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	write(t, filepath.Join(data, "logs", "hooks", "hooks-20261221.jsonl"), `{"t":"2026-12-21T03:00:00Z","event":"Stop","outcome":"sent"}
{"t":"2026-12-21T06:00:00Z","event":"Stop","outcome":"sent"}
{"t":"2026-12-21T06:00:01Z","event":"SelfTest","outcome":"sent"}
{"t":"2026-12-21T06:00:02Z","event":"ChangesConfirm","outcome":"error","code":"no_answer"}
{"t":"2026-12-21T06:00:02Z","event":"SessionEnd","outcome":"spooled","code":"warden_down"}
{"t":"2026-12-21T06:00:02Z","event":"Stop","outcome":"spooled","code":"no_answer"}
{"t":"2026-12-21T06:00:03Z","event":"Stop","outcome":"refused","code":"not_allowed"}
{"t":"2026-12-21T06:00:04Z","event":"Stop","outcome":"refused","code":"plugin_protocol"}
{"t":"2026-12-21T06:00:05Z","event":"Stop","outcome":"error","code":"deadline"}
{"t":"2026-12-21T06:0`)
	// The tool process's trace lies beside the hooks' and is not counted.
	write(t, filepath.Join(data, "logs", "hooks", "tools-20261221.jsonl"), `{"t":"2026-12-21T06:00:00Z","event":"tool","outcome":"error","code":"deadline"}`+"\n")
	sweep := `{"t":"%s","op":"resources.sweep","warden_rss_bytes":%s,"keeper_rss_bytes":2e7,"warden_cpu_ms":5}` + "\n"
	write(t, filepath.Join(data, "logs", "warden.jsonl"), fmt.Sprintf(sweep, "2026-12-22T03:00:00Z", "31000000"))
	write(t, filepath.Join(data, "logs", "warden-20261222T000000.000Z.jsonl"), fmt.Sprintf(sweep, "2026-12-21T03:00:00Z", "30000000")+
		`{"t":"2026-12-21T04:00:00Z","op":"resources.sweep","deleted":0}`+"\n")
	o := options{nestbox: standIn(t, dir), data: data, perf: filepath.Join(dir, "none.json"), tests: filepath.Join(dir, "tests.json")}
	write(t, o.tests, `{"schema":2}`)

	s := collect(context.Background(), o, noon.AddDate(0, 0, -7), noon)
	if s.status == nil || s.status.Host != "studio" || s.status.Nestbox.Version != "0.3.0" || len(s.states) != 1 || len(s.history) != 1 || len(s.events) != 1 {
		t.Errorf("nestbox's answers: %+v", s)
	}
	if want := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC); !s.from.Equal(want) {
		t.Errorf("the report begins %v, want with the folders' record %v", s.from, want)
	}
	if s.hooks == nil || *s.hooks != (hookCounts{Sent: 1, Kept: 2, NoAnswer: 1, Refused: 1, Lost: 2}) {
		t.Errorf("hooks %+v", s.hooks)
	}
	if len(s.own) != 2 || s.own[0].Warden != 30e6 || s.own[1].Warden != 31e6 {
		t.Errorf("own figures %+v", s.own)
	}
	if len(s.missing) != 3 || !strings.Contains(s.missing[0], "the request timings: error: the logs could not be read") ||
		!strings.Contains(s.missing[1], "there is no "+o.perf) || !strings.Contains(s.missing[2], "form 2") {
		t.Errorf("missing %q", s.missing)
	}
	asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
	want := "status --json\nfolders states --since 168h --limit 0 --json\nfolders history --since 168h --limit 0 --json\n" +
		"events --all --limit 0 --json\ndiag perf --since 168h --json\n"
	if string(asked) != want {
		t.Errorf("asked\n%swant\n%s", asked, want)
	}
}

// The report cannot import the program's packages, so what it reads by name
// is compared with the source that writes it.
func TestTheHookOutcomesAreTheOnesTheProgramWrites(t *testing.T) {
	b, err := os.ReadFile("../../go/internal/logx/files.go")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Join(strings.Fields(string(b)), " ")
	if want := fmt.Sprintf("Sent = %q Spooled = %q Refused = %q Failed = %q )", hookSent, hookKept, hookRefused, hookFailed); !strings.Contains(source, want) {
		t.Errorf("logx does not have %s", want)
	}
}

// An answer of a form this tool does not read is an error, not an empty page.
func TestANestboxThatAnswersInAnotherFormIsNamed(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "nestbox")
	write(t, exe, "#!/bin/sh\necho '{\"schema\":1,\"host\":{\"name\":\"studio\"},\"folders\":[]}'\n")
	s := collect(context.Background(), options{nestbox: exe, data: dir, perf: "x", tests: "x"}, ago(time.Hour), noon)
	if s.status != nil || len(s.missing) == 0 || !strings.Contains(s.missing[0], "answers in form 1") {
		t.Errorf("missing %q, status %+v", s.missing, s.status)
	}
}

func TestWithoutNestboxTheReportSaysSoOnceAndHasTheRest(t *testing.T) {
	dir := t.TempDir()
	s := collect(context.Background(), options{nestbox: filepath.Join(dir, "gone"), data: dir, perf: "x", tests: "x"}, ago(time.Hour), noon)
	asks := 0
	for _, m := range s.missing {
		if strings.Contains(m, "gone") {
			asks++
		}
	}
	if s.status != nil || asks != 1 || s.disk == nil {
		t.Errorf("missing %q, disk %+v", s.missing, s.disk)
	}
}

func TestDiskUseIsAddedUpByKindAndAFileWithTwoNamesOnce(t *testing.T) {
	data := t.TempDir()
	million := strings.Repeat("x", 1_000_000)
	for _, f := range []string{"versions/claude/a", "versions/nestbox/b", "logs/hooks/c", "logs/d", "state/nestbox.db", "state/nestbox.db-wal",
		"state/backups/e", "run/f"} {
		write(t, filepath.Join(data, f), million)
	}
	if err := os.MkdirAll(filepath.Join(data, "state", "claude-links"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(data, "versions", "claude", "a"), filepath.Join(data, "state", "claude-links", "a")); err != nil {
		t.Fatal(err)
	}
	got, err := readDisk(data)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"Claude Code versions": 1, "nestbox versions": 1, "Logs": 2, "Database": 2, "Database copies": 1, "Everything else": 1}
	if len(got) != len(want) {
		t.Errorf("%d kinds, want %d: %+v", len(got), len(want), got)
	}
	for _, d := range got {
		if d.MB != want[d.Name] {
			t.Errorf("%s %v MB, want %v", d.Name, d.MB, want[d.Name])
		}
	}
	if _, err := readDisk(filepath.Join(data, "none")); err == nil {
		t.Error("a data location that is not there takes no place")
	}
}

func TestTheDataLocationIsThePlatformsUnlessAVariableMovesIt(t *testing.T) {
	for _, c := range []struct{ goos, env, want string }{
		{"linux", "HOME=/h", "/h/.local/share/nestbox"},
		{"darwin", "HOME=/h", "/h/Library/Application Support/nestbox"},
		{"linux", "HOME=/h XDG_DATA_HOME=/x", "/x/nestbox"},
		{"darwin", "HOME=/h XDG_DATA_HOME=/x", "/h/Library/Application Support/nestbox"},
		{"linux", "HOME=/h XDG_DATA_HOME=/x NESTBOX_DATA_HOME=/n", "/n/nestbox"},
		{"linux", "HOME=/h XDG_DATA_HOME=rel", "/h/.local/share/nestbox"},
	} {
		got, err := dataLocation(c.goos, func(k string) string {
			for _, kv := range strings.Fields(c.env) {
				if v, ok := strings.CutPrefix(kv, k+"="); ok {
					return v
				}
			}
			return ""
		})
		if err != nil || got != c.want {
			t.Errorf("%s %s: %s %v, want %s", c.goos, c.env, got, err, c.want)
		}
	}
}

func TestTheCommandWritesThePageAndPrintsWhereItIs(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "new", "page.html")
	var said, warned strings.Builder
	if code := run([]string{"--nestbox", standIn(t, dir), "--data", dir, "--out", out, "--perf", "x", "--tests", "x"}, &said, &warned); code != 0 {
		t.Fatalf("exit %d: %s", code, &warned)
	}
	b, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(b), `"studio, nestbox 0.3.0`) || said.String() != out+"\n" {
		t.Errorf("%v; printed %q", err, &said)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if !strings.Contains(warned.String(), "not in the report: the request timings") {
		t.Errorf("the missing sources are not told: %q", &warned)
	}
	for _, args := range [][]string{{"--days", "0"}, {"--nonsense"}, {"word"}} {
		if code := run(args, &said, &warned); code != 2 {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}

func TestTheRequestTimingsAreReadInBothForms(t *testing.T) {
	for _, form := range []string{`[{"op":"usage","count":3}]`, `{"schema":1,"host":"studio","rows":[{"op":"usage","count":3}]}`} {
		var got opRows
		if err := json.Unmarshal([]byte(form), &got); err != nil || len(got) != 1 || got[0].Count != 3 {
			t.Errorf("%s: %+v, %v", form, got, err)
		}
	}
}
