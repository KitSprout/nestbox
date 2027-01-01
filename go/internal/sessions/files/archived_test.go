package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	logArchived = "[print.ts] end_session received, reason=archived"
	logStale    = "[print.ts] stale 'archived' end_session ignored"
	logRefused  = "CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down"
	logOther    = "CCRClient: Epoch mismatch (409, reason=other), shutting down"

	copyStart   = `{"type":"system","subtype":"hook_response","hook_name":"SessionStart:startup"}`
	copyResume  = `{"type":"system","subtype":"hook_response","hook_name":"SessionStart:resume"}`
	copyArchive = `{"type":"control_request","request":{"subtype":"end_session","reason":"archived"}}`
	copyOther   = `{"type":"control_request","request":{"subtype":"end_session","reason":"other"}}`
	copyTurn    = `{"type":"user"}`
)

// What a session's log says decides, the newest line first; its transcript copy
// is asked only when the log says nothing.
func TestASessionIsArchivedByItsLogElseByItsTranscriptCopy(t *testing.T) {
	at := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		log      []string
		copy     []string
		archived bool // since the process started
		end      bool // an archive ended it then
	}{
		{"nothing said", nil, nil, false, false},
		{"archived", []string{logArchived}, nil, true, true},
		{"a stale end", []string{logStale}, []string{copyArchive}, false, false},
		{"archived, then a stale end", []string{logArchived, logStale}, nil, false, true},
		{"refused as archived", []string{logRefused}, nil, true, false},
		{"refused for another cause", []string{logOther}, []string{copyArchive}, false, false},
		{"by the copy", nil, []string{copyStart, copyTurn, copyArchive}, true, false},
		{"ended for another cause in the copy", nil, []string{copyStart, copyOther}, false, false},
		{"a turn after the end", nil, []string{copyArchive, copyTurn}, false, false},
		{"a new process after the end", nil, []string{copyArchive, copyStart}, false, false},
		{"an end after a resume", nil, []string{copyResume, copyArchive}, false, false},
	} {
		dir := t.TempDir()
		log, transcript := filepath.Join(dir, "debug-cse_a.log"), filepath.Join(dir, "copy.jsonl")
		var b strings.Builder
		for _, l := range c.log {
			b.WriteString(at.Format("2006-01-02T15:04:05.000Z") + " [DEBUG] " + l + "\n")
		}
		if err := os.WriteFile(log, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(transcript, []byte(strings.Join(c.copy, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Archived([]string{log, filepath.Join(dir, "absent.log")}, transcript, at); got != c.archived {
			t.Errorf("%s: archived %v, want %v", c.name, got, c.archived)
		}
		if got := ArchivedAt(log, at, at.Add(time.Second)); got != c.end {
			t.Errorf("%s: ended by an archive %v, want %v", c.name, got, c.end)
		}
	}
}

// Only a process that exited is the one an exit line named just before.
func TestAFailedStartAfterAnExitIsNotThatSessions(t *testing.T) {
	service := filepath.Join(t.TempDir(), "debug.log")
	const at = "2026-12-17T02:08:01.413Z "
	if err := os.WriteFile(service, []byte(at+"[DEBUG] [bridge:session] workId=cse_a exited status=failed duration=2s\n"+
		at+"[ERROR] spawn error: ENOENT\n"+at+"[ERROR] Bridge session failed: Process exited with error\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := (&ServiceLog{Path: service}).Update()
	if err != nil || len(lines) != 2 || lines[0].Session != "" || lines[0].Exited || lines[1].Session != "cse_a" {
		t.Fatalf("%+v %v", lines, err)
	}
}

func TestAPromptOfTheUsersThatQuotesTheLeadIsNotTheLine(t *testing.T) {
	const quoted = `"message":{"content":"Another Claude session sent a message:\na line"}`
	p := write(t, `{"type":"user",`+quoted+"}\n")
	if _, found, _ := PromptSince(p, 0, "a line"); found {
		t.Error("the user's own prompt is taken for the line")
	}
	p = write(t, `{"type":"user","isMeta":true,`+quoted+"}\n")
	if system, found, _ := PromptSince(p, 0, "a line"); !found || !system {
		t.Error("the line with Claude Code's words before it is not found")
	}
}
