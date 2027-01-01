package services

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// Log writes what the runs of the services printed into the log of each, one segment
// for each run that ended without nestbox asking. The warden's loop alone uses it.
type Log struct {
	o LogOptions
	// waiting are the segments of a service to be written after those that a worker
	// writes now, so that they stand in the order the runs ended.
	waiting map[ipc.Service][]segment
	writing map[ipc.Service]bool
	max     int64
}

// LogOptions are what a Log is given by the core.
type LogOptions struct {
	Path  func(ipc.Service) string
	Clock clock.Clock
	// Output asks who holds the service for what it printed.
	Output func(of ipc.Service, done func(serverholder.Output))
	// Work runs fn in a worker and gives its error to done in the loop.
	Work func(fn func() error, done func(error))
	// Failed is told that a service's output could not be had or kept.
	Failed func(of ipc.Service, err error)
}

// End is the end of a run that nestbox did not ask for.
type End struct {
	Service ipc.Service
	PID     int
	At      time.Time
	How     string // the exit code or the signal, in words
}

type segment struct {
	End
	output []byte
	note   []byte // in place of a run's end
}

// NewLog is a log with nothing to write yet.
func NewLog(o LogOptions) *Log {
	return &Log{o: o, waiting: map[ipc.Service][]segment{}, writing: map[ipc.Service]bool{}}
}

// SetMaxBytes sets the size at which a log is rotated; 0 turns that off.
func (l *Log) SetMaxBytes(n int64) { l.max = n }

// Ended takes the end of a run: its output is asked for and written.
func (l *Log) Ended(e End) {
	l.o.Output(e.Service, func(out serverholder.Output) {
		if out.Err != nil { // that the run ended is written all the same
			l.o.Failed(e.Service, out.Err)
		}
		l.waiting[e.Service] = append(l.waiting[e.Service], segment{End: e, output: out.Run(e.PID)})
		l.write(e.Service)
	})
}

func (l *Log) write(of ipc.Service) {
	segments := l.waiting[of]
	if l.writing[of] || len(segments) == 0 {
		return
	}
	delete(l.waiting, of)
	l.writing[of] = true
	path, limit, clk := l.o.Path(of), l.max, l.o.Clock
	l.o.Work(func() error {
		var errs []error
		for _, s := range segments {
			errs = append(errs, logx.Append(path, s.text(), limit, clk))
		}
		return errors.Join(errs...)
	}, func(err error) {
		l.writing[of] = false
		if err != nil {
			l.o.Failed(of, logx.Code(err, "file_write"))
		}
		l.write(of)
	})
}

// Note writes lines about the run pid that is under way, below a line that says what.
func (l *Log) Note(of ipc.Service, pid int, what string, lines []string) {
	note := fmt.Appendf(nil, noteHead+"%s pid %d %s\n", l.o.Clock.Now().UTC().Format(time.RFC3339), pid, what)
	for _, line := range lines {
		note = append(append(note, claudetext.StripANSI([]byte(line))...), '\n')
	}
	l.waiting[of] = append(l.waiting[of], segment{note: note})
	l.write(of)
}

// runHead begins the line above what a run printed, and noteHead the one above a note,
// which is of the run after the one above it.
const (
	runHead  = "=== "
	noteHead = "==- "
)

// LastRun is the end of the service's log at path that belongs to the last run in it, at
// most limit bytes, and "" when there is none or it cannot be read.
func LastRun(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	b := make([]byte, min(limit, fi.Size()))
	n, _ := f.ReadAt(b, fi.Size()-int64(len(b)))
	text := string(b[:n])
	if i := strings.LastIndex("\n"+text, "\n"+runHead); i >= 0 {
		_, text, _ = strings.Cut(text[i:], "\n")
	} else if int64(n) < fi.Size() {
		_, text, _ = strings.Cut(text, "\n") // the first line may be cut
	}
	if i := strings.Index("\n"+text, "\n"+noteHead); i >= 0 {
		text = text[:i]
	}
	return text
}

// text is the segment as it is written: a line with the time, the pid and how the run
// ended, then what it printed, without terminal codes.
func (s segment) text() []byte {
	if s.note != nil {
		return s.note
	}
	head := fmt.Appendf(nil, runHead+"%s pid %d ended (%s)\n", s.At.UTC().Format(time.RFC3339), s.PID, s.How)
	out := claudetext.StripANSI(s.output)
	for len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return slices.Concat(head, out, []byte("\n"))
}

// unasked is the end of the run under way that p tells, when nestbox did not ask for it.
func (r Record) unasked(p report) (End, bool) {
	if r.pid == 0 || !p.ends() || p.Asked || p.refused() {
		return End{}, false
	}
	return End{Service: r.Service, PID: r.pid, At: p.at(), How: p.EndReason()}, true
}
