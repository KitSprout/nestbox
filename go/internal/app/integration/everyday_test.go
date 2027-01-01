package integration

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// everydayDir holds the expected output of the everyday commands, one
// command line and its output per file, as a person sees them at a terminal.
const everydayDir = "../testdata/everyday"

// everyday compares what a command printed at a terminal with its expected
// file, after putting back the values the test cannot fix: the temporary
// home is written ~.
func everyday(t *testing.T, m *host, file, line, out string) {
	t.Helper()
	want, err := os.ReadFile(filepath.Join(everydayDir, file))
	if err != nil {
		t.Fatal(err)
	}
	got := "$ nestbox " + line + "\n" + strings.ReplaceAll(stripEscapes(out), m.home, "~")
	// The host is named from its hostname until the staged name is read;
	// the files are written as on a host named studio.
	if hostname := plantHost(); hostname != stagedHost {
		got = regexp.MustCompile(`\b`+regexp.QuoteMeta(hostname)+`\b`).ReplaceAllString(got, stagedHost)
	}
	if got != string(want) {
		t.Errorf("%s: the program prints\n%s\nthe expected file is\n%s", file, got, want)
	}
}

// The everyday commands whose output has no time print, at a terminal, what
// their expected files hold word for word: a folder added, declined, disabled,
// enabled, restarted and removed, a wrong name, no open event, no change
// waiting and a setting set.
func TestEveryDeclaredEverydayCommandPrintsItsExpectedText(t *testing.T) {
	scenario(t)
	// A host named studio whose services start no session, so a
	// folder is idle and restarts at once, and whose disk limit is off, so
	// the test host's own disk raises no event.
	m, _, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	f := m.data("config", "host.toml")
	b, _ := os.ReadFile(f)
	if err := os.WriteFile(f, append([]byte("host_name = \"studio\"\nlimits.disk_free_pct = \"off\"\n"), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	m.termDelay = "0.1"
	m.termEnv = []string{"COLUMNS=120"}
	dir := filepath.Join(m.home, "git", "journal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(file, answer string, args ...string) {
		t.Helper()
		m.termAnswer = answer
		out, _ := m.onTerminal(args...)
		// A service that has not ended yet when the command looks is told as stopping.
		out = strings.Replace(out, " is disabled; its service is stopping.", " is disabled.", 1)
		everyday(t, m, file, strings.ReplaceAll(strings.Join(args, " "), m.home, "~"), out)
	}
	run("events-none.txt", "", "events")
	run("changes-none.txt", "", "changes")
	run("add-declined.txt", "n", "add", dir)
	run("add.txt", "y", "add", dir)
	m.waitFolderOnline("journal")
	run("disable.txt", "y", "disable", "journal")
	run("enable.txt", "y", "enable", "journal")
	m.waitFolderOnline("journal")
	run("restart.txt", "", "restart", "journal")
	run("no-folder.txt", "", "restart", "lantsk")
	run("remove.txt", "y", "remove", "journal")
	if err := os.MkdirAll(filepath.Join(m.home, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	run("settings-set.txt", "y", "settings", "set", "backup.destination", filepath.Join(m.home, "backups"))
	run("settings-set-schedule.txt", "", "settings", "set", "backup.schedule", "03:00")
	// The disk limit and the backup time go back to their defaults by a
	// hand edit, so the settings that are set are the two the expected file
	// shows.
	b, _ = os.ReadFile(f)
	kept := regexp.MustCompile(`(?m)^(limits\.disk_free_pct = .*|\s*schedule = "03:00".*)\n`).ReplaceAllString(string(b), "")
	if err := os.WriteFile(f, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	if !eventually(func() bool {
		s := m.command("settings").stdout
		return !strings.Contains(s, "limits.disk_free_pct") && !strings.Contains(s, "backup.schedule")
	}) {
		t.Fatalf("the hand edit was not read:\n%s", m.command("settings"))
	}
	// The settings screens' expected texts are held by the app's own test,
	// whose folders set values at every level; here the overview shows the
	// value set above.
	if s := m.command("settings").stdout; !strings.Contains(s, "backup.destination  = ~/backups\n") {
		t.Errorf("the overview does not show the destination set:\n%s", s)
	}
}
