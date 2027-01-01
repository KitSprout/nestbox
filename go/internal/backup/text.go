package backup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// StateReply is nestbox backup: where, when and how the last run went.
type StateReply struct {
	Destination string     `json:"destination" doc:"the folder the backups go to; null when backups are off" is:"text or null"`
	Schedule    string     `json:"schedule" doc:"the time of day they run, in the host's zone"`
	KeepCount   int        `json:"keep_count" doc:"how many of the newest runs are kept whatever their age"`
	KeepAge     string     `json:"keep_age" doc:"how old a run beside those may get"`
	Running     bool       `json:"running" doc:"whether one runs now"`
	Next        time.Time  `json:"next_at,omitzero" doc:"when the next one runs"`
	Last        *runRecord `json:"last,omitempty" doc:"the last run; null before the first"`
}

// stateVerbose are its fields that come only with --verbose.
var stateVerbose = []string{"schedule", "keep_count", "keep_age", "last.trigger", "last.destination", "last.run_dir", "last.files",
	"last.copied", "last.copied_bytes", "last.manifest_sha256"}

// RunReply is the answer of backup_run.
type RunReply struct {
	State   string     `json:"state" doc:"ok, started or busy"`
	Message string     `json:"message" doc:"what became of it, in one line"`
	Run     *runRecord `json:"run,omitempty" doc:"the run; null while it goes on"`
}

// runText is a backup run's result in one line: where the backup is now,
// or why there is none; home is written ~ in a path.
func runText(r runRecord, home string) string {
	switch r.Result {
	case resultOK:
		dir := filepath.Join(r.Destination, filepath.Dir(r.RunDir))
		return fmt.Sprintf("Backup %s is in %s: %d %s, %d copied (%s).", filepath.Base(r.RunDir), textfmt.HomePath(dir, home),
			r.Files, plural(r.Files, "file", "files"), r.Copied, textfmt.Size(r.Bytes))
	case resultUnusable:
		return "The backup destination cannot be used, so the backup was skipped: " + r.Message
	}
	return "The backup did not finish: " + r.Message
}

// stateRows are nestbox backup's Label: value lines.
func stateRows(r StateReply, home string) [][2]string {
	if r.Destination == "" {
		return [][2]string{{"Destination", "not set in backup.destination; nothing is backed up"}}
	}
	keep := r.KeepAge
	if d, err := time.ParseDuration(keep); err == nil {
		keep = textfmt.Span(d)
	}
	rows := [][2]string{{"Destination", textfmt.HomePath(r.Destination, home)}, {"Schedule", "daily at " + r.Schedule},
		{"Keeps", fmt.Sprintf("the newest %d runs and any younger than %s", r.KeepCount, keep)}}
	if r.Running {
		rows = append(rows, [2]string{"State", "a backup is under way"})
	}
	rows = append(rows, [2]string{"Next run", textfmt.Time(r.Next, time.Local)})
	last := ""
	if r.Last != nil {
		last = textfmt.Time(r.Last.At, time.Local) + ": " + lowerFirst(runText(*r.Last, home))
	}
	return append(rows, [2]string{"Last run", last})
}

// lowerFirst writes a sentence's first letter in lower case, for a sentence
// that follows a label's time.
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func renderState(answer json.RawMessage, out decl.Out) error {
	home, _ := os.UserHomeDir()
	var r StateReply
	if err := decl.ReadAnswer(answer, &r); err != nil {
		return err
	}
	out.Fields(stateRows(r, home))
	return nil
}

func renderRun(reply json.RawMessage, out decl.Out) error {
	var r RunReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, r.Message)
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
