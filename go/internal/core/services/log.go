package services

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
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
	// last is the last end taken of each service: while the record of it cannot be
	// written the same end is told again.
	last map[ipc.Service]End
	max  int64
}

// LogOptions are what a Log is given by the core.
type LogOptions struct {
	Path  func(ipc.Service) string
	Clock clock.Clock
	// Output asks the keeper for what the service printed.
	Output func(of ipc.Service, done func(ipc.Message))
	// Work runs fn in a worker and gives its error to done in the loop.
	Work func(fn func() error, done func(error))
	// Failed is told that a service's output could not be kept.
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
}

// NewLog is a log with nothing to write yet.
func NewLog(o LogOptions) *Log {
	return &Log{o: o, waiting: map[ipc.Service][]segment{}, writing: map[ipc.Service]bool{}, last: map[ipc.Service]End{}}
}

// SetMaxBytes sets the size at which a log is rotated; 0 turns that off.
func (l *Log) SetMaxBytes(n int64) { l.max = n }

// Ended takes the end of a run: its output is asked of the keeper and written.
func (l *Log) Ended(e End) {
	if l.last[e.Service] == e {
		return
	}
	l.last[e.Service] = e
	l.o.Output(e.Service, func(out ipc.Message) {
		l.waiting[e.Service] = append(l.waiting[e.Service], segment{e, ipc.RunOutput(out, e.PID)})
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
			l.o.Failed(of, err)
		}
		l.write(of)
	})
}

// text is the segment as it is written: a line with the time, the pid and how the run
// ended, then what it printed, without terminal codes.
func (s segment) text() []byte {
	head := fmt.Appendf(nil, "=== %s pid %d ended (%s)\n", s.At.UTC().Format(time.RFC3339), s.PID, s.How)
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
	how := "signal " + p.Signal
	if p.ExitCode != nil {
		how = fmt.Sprintf("exit %d", *p.ExitCode)
	}
	return End{Service: r.Service, PID: r.pid, At: p.at(), How: how}, true
}
