package claudecli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/coretest"
	"nestbox/internal/proc"
)

// A record counts for the process that it was written for, a Claude Code of the same
// user; a killed process leaves its record, and its id is given again.
func TestASessionInTheBackgroundIsFoundByItsRecordAndItsProcess(t *testing.T) {
	t.Parallel()
	const uid, job = 501, "0a1b2c3d"
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		process func(*proc.Info)
		record  string
		written time.Duration // after the process began
		found   bool
	}{
		{"it", nil, "", time.Second, true},
		{"the record is older than the process", nil, "", -time.Minute, false},
		{"of another user", func(i *proc.Info) { i.UID = 502 }, "", time.Second, false},
		{"no Claude Code", func(i *proc.Info) { i.Exe, i.Args = "/bin/sleep", []string{"sleep", "9"} }, "", time.Second, false},
		{"ended", func(i *proc.Info) { i.Ended = true }, "", time.Second, false},
		{"another short id", nil, `{"sessionId":"0a1b2c3e-1","jobId":"0a1b2c3e"}`, time.Second, false},
		{"a whole id of another", nil, `{"sessionId":"ffffffff-1","jobId":"0a1b2c3d"}`, time.Second, false},
		{"none in the background", nil, `{"sessionId":"0a1b2c3d-1"}`, time.Second, false},
	} {
		dir := t.TempDir()
		i := proc.Info{PID: 70, PPID: 1, UID: uid, Start: at, Run: "r", Exe: "/c/claude", Args: []string{"claude", "bg-spare"}}
		if c.process != nil {
			c.process(&i)
		}
		p := coretest.NewFakeProc()
		p.Add(i)
		if c.record == "" {
			c.record = `{"sessionId":"0a1b2c3d-1","jobId":"0a1b2c3d","bridgeSessionId":"session_a"}`
		}
		file := filepath.Join(dir, "sessions", strconv.Itoa(i.PID)+".json")
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(c.record), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, at.Add(c.written), at.Add(c.written)); err != nil {
			t.Fatal(err)
		}
		got := claudecli.BackgroundSessions(dir, p, uid, job)
		if (len(got) == 1) != c.found || c.found && (got[0].PID != 70 || got[0].Run != "r" || got[0].Bridge != "session_a") {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}
