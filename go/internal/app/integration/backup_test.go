package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"

	"nestbox/internal/fakeclaude"
)

// backupState is nestbox backup --json --verbose.
type backupState struct {
	Destination string `json:"destination"`
	Last        *struct {
		Trigger string `json:"trigger"`
		Result  string `json:"result"`
		RunDir  string `json:"run_dir"`
		Files   int    `json:"files"`
	} `json:"last"`
}

func (m *host) backupState() backupState {
	m.t.Helper()
	r := m.command("backup", "--json", "--verbose")
	var s backupState
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &s) != nil {
		m.t.Fatalf("backup --json --verbose: %s", r)
	}
	return s
}

// entryTranscript plants a session's native record in the host
// entry's project folder of Claude Code's config folder, inside the home.
func entryTranscript(t *testing.T, m *host, id, text string) string {
	t.Helper()
	b := m.p
	l := b.layout(m.home)
	p := filepath.Join(l.ClaudeProjectDir(l.Entry), id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// withDestination sets backup.destination, confirmed at the terminal, to a
// folder in the home, made first unless missing is set.
func (m *host) withDestination(missing bool) string {
	m.t.Helper()
	d := filepath.Join(m.home, "backups")
	if !missing {
		if err := os.MkdirAll(d, 0o700); err != nil {
			m.t.Fatal(err)
		}
	}
	m.confirmAtTerminal("settings", "set", "backup.destination", d)
	return d
}

// backupNow runs nestbox backup run on a terminal.
func (m *host) backupNow() {
	m.t.Helper()
	// A terminal's request waits for the run's result; a session's
	// command may not ask for it.
	m.confirmAtTerminal("backup", "run")
}

// scheduleAhead sets backup.schedule to a local time of day at least 20 s
// ahead and returns that time.
func (m *host) scheduleAhead() time.Time {
	m.t.Helper()
	now := realClock.Now()
	at := now.Truncate(time.Minute).Add(time.Minute)
	if at.Sub(now) < 20*time.Second {
		at = at.Add(time.Minute)
	}
	if at.Format("15:04") == "03:30" { // the default, which cannot be set again
		at = at.Add(time.Minute)
	}
	m.confirmAtTerminal("settings", "set", "backup.schedule", `"`+at.Format("15:04")+`"`)
	return at
}

// waitBackup waits until a run with the result is recorded.
func (m *host) waitBackup(result string) backupState {
	m.t.Helper()
	var s backupState
	if !eventually(func() bool { s = m.backupState(); return s.Last != nil && s.Last.Result == result }) {
		m.t.Fatalf("no %s backup run: %+v\n%s", result, s, m.systemServiceOutput())
	}
	return s
}

// No destination: the schedule passes (every slot is past, so one would be
// due), no backup runs, status shows "not set" and no event is recorded.
func TestWithNoDestinationNoBackupRunsAndStatusShowsNotSet(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	if got := path(m.statusFile(), "backup", "destination"); got != "not set" {
		t.Fatalf("backup.destination = %v", got)
	}
	if s := m.backupState(); s.Last != nil {
		t.Fatalf("a backup ran: %+v", s)
	}
	if r := m.command("backup", "run"); r.code == 0 {
		t.Fatalf("backup run without a destination: %s", r)
	}
	if evs := m.openEvents("backup_destination_unusable"); len(evs) != 0 {
		t.Fatalf("events: %v", evs)
	}
	m.stopSystemService()
}

// A destination is set; no backup runs for a time that passed before it was
// set. The schedule comes; one backup runs, and the entry's service keeps
// running through it.
func TestADestinationSetBacksUpOnScheduleWithoutInterruptingTheService(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	before := m.services(records)
	entryTranscript(t, m, "c1", `{"type":"user"}`+"\n")
	at := m.scheduleAhead()
	d := m.withDestination(false)
	if s := m.backupState(); s.Last != nil {
		t.Fatalf("a backup ran when the destination was set: %+v", s.Last)
	}
	for realClock.Now().Before(at) {
		_ = clock.Sleep(context.Background(), realClock, poll)
	}
	s := m.waitBackup("ok")
	if s.Last.Trigger != "schedule" || s.Last.Files < 1 {
		t.Fatalf("last run: %+v", s.Last)
	}
	if _, err := os.Stat(filepath.Join(d, filepath.FromSlash(s.Last.RunDir), "manifest.json")); err != nil {
		t.Fatalf("no manifest: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Dir(filepath.Join(d, filepath.FromSlash(s.Last.RunDir))))
	if len(ents) != 1 {
		t.Fatalf("%d runs, want one", len(ents))
	}
	if after := m.services(records); len(after) != len(before) {
		t.Fatalf("the service was restarted during the backup: %d starts before, %d after", len(before), len(after))
	}
	m.stopSystemService()
}

// The destination cannot be used: a backup is due, and the event is open.
func TestAnUnusableDestinationIsAnEvent(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	// A backup is due at the schedule; backup run would end the
	// terminal's command with the failure, which the helper refuses.
	at := m.scheduleAhead()
	m.withDestination(true)
	for realClock.Now().Before(at) {
		_ = clock.Sleep(context.Background(), realClock, poll)
	}
	if !eventually(func() bool { return len(m.openEvents("backup_destination_unusable")) == 1 }) {
		t.Fatalf("no backup_destination_unusable\n%s", m.systemServiceOutput())
	}
	m.stopSystemService()
}

// A backup, then the native record deleted; the restore, confirmed, puts it
// back as it was, so the session can be continued from it. A restore
// to another place shows the confirmation first and leaves the original as
// it is.
func TestADeletedRecordIsRestoredAndARestoreElsewhereLeavesTheOriginal(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	const text = `{"type":"user","message":{"content":"hello"}}` + "\n"
	tr := entryTranscript(t, m, "c1", text)
	m.withDestination(false)
	m.backupNow()
	m.waitBackup("ok")

	if err := os.Remove(tr); err != nil {
		t.Fatal(err)
	}
	out := m.confirmAtTerminal("backup", "restore", "c1")
	if !strings.Contains(out, strings.Replace(tr, m.home, "~", 1)) {
		t.Fatalf("the confirmation does not name the file:\n%s", out)
	}
	if !eventually(func() bool { b, err := os.ReadFile(tr); return err == nil && string(b) == text }) {
		t.Fatalf("the record was not restored\n%s", m.systemServiceOutput())
	}

	if err := os.WriteFile(tr, []byte(text+`{"type":"user"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(m.home, "restored")
	out = m.confirmAtTerminal("backup", "restore", "c1", "--to", to)
	// The question and the result name the place alike, the home folder
	// written ~; the question is wider than the terminal, so it is wrapped.
	if !strings.Contains(out, "[y/N] ") || !strings.Contains(unwrapped(out), " to ~/restored/") || strings.Contains(out, m.home) ||
		!strings.Contains(out, "c1 is restored to ~/restored.") {
		t.Fatalf("no confirmation naming the place:\n%s", out)
	}
	var restored string
	if !eventually(func() bool {
		_ = filepath.WalkDir(to, func(p string, de os.DirEntry, err error) error {
			if err == nil && !de.IsDir() && filepath.Base(p) == "c1.jsonl" {
				restored = p
			}
			return nil
		})
		return restored != ""
	}) {
		t.Fatalf("nothing restored under %s\n%s", to, m.systemServiceOutput())
	}
	if b, _ := os.ReadFile(restored); string(b) != text {
		t.Fatalf("restored %q", b)
	}
	if b, _ := os.ReadFile(tr); string(b) == text {
		t.Fatal("the original was changed by a restore elsewhere")
	}
	m.stopSystemService()
}
