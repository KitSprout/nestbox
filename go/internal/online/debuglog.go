package online

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/claudetext"
)

// debugTail is the most of one debug log read at a judgement: its end.
const debugTail = 1 << 20

// debugSignals is what the debug logs say about a service's current run.
type debugSignals struct {
	Readable   bool   // the service's log has a stamped line of this run
	Registered bool   // the run registered with the backend
	EnvID      string // the environment id it registered as
	// LastFailure is the newest failure line, the service's or a counted
	// session's, that nothing after it shows to be over.
	LastFailure   time.Time
	LastHeartbeat time.Time // the newest session heartbeat
	Owing         bool      // a counted session exists, old enough to send heartbeats
	// CutSince: the run's connection left the connected state then and has
	// not come back; zero when it is connected or the log does not say.
	CutSince time.Time
	Reason   string // a cause only a person can fix, stated in the service's log
}

// readTail reads at most the last debugTail bytes of a file, from the
// start of a line.
func readTail(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, st.Size()-debugTail)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, debugTail))
	if err != nil {
		return nil, err
	}
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, nil
}

func lines(b []byte, fn func(claudetext.DebugLine)) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), debugTail)
	for sc.Scan() {
		if l, ok := claudetext.ParseDebugLine(sc.Text()); ok {
			fn(l)
		}
	}
}

// scanServiceLog reads the service's debug log for the lines of the run that
// started at since. Its failure line counts until its connection is back.
func scanServiceLog(b []byte, since time.Time, s *debugSignals) {
	var failed time.Time
	lines(b, func(l claudetext.DebugLine) {
		if l.At.Before(since) {
			return
		}
		s.Readable = true
		switch {
		case strings.HasPrefix(l.Msg, claudetext.PatRegistered):
			s.Registered = true
			id := strings.TrimPrefix(l.Msg, claudetext.PatRegistered)
			if i := strings.IndexAny(id, " ,"); i >= 0 {
				id = id[:i]
			}
			s.EnvID = id
		case strings.HasPrefix(l.Msg, claudetext.PatServiceFailed):
			failed = l.At
		case strings.HasPrefix(l.Msg, claudetext.PatAuthFailed):
			s.Reason = reasonLoginInvalid
		case strings.HasPrefix(l.Msg, claudetext.PatWatch):
			from, to, ok := strings.Cut(strings.TrimPrefix(l.Msg, claudetext.PatWatch), " -> ")
			switch {
			case !ok:
			case strings.HasPrefix(to, "connected"):
				s.CutSince, failed = time.Time{}, time.Time{}
			case from == "connected" && s.CutSince.IsZero():
				s.CutSince = l.At
			}
		default:
			if r := claudetext.ReasonOfMessage(l.Msg); r != "" {
				s.Reason = r
			}
		}
	})
	s.LastFailure = later(s.LastFailure, failed)
}

// scanSessionLog reads one session's debug log. A session younger
// than youngProcessAge is not counted: its failures and its missing
// heartbeats say nothing yet. A failed heartbeat counts until the session's
// next one goes out, a failure of its stream until the stream connects again;
// neither says anything of the other, nor of another session.
func scanSessionLog(b []byte, since, now time.Time, s *debugSignals) {
	var first time.Time
	var beat, beatFailed, streamFailed time.Time
	old := func(at time.Time) bool { return at.Sub(first) >= youngProcessAge }
	lines(b, func(l claudetext.DebugLine) {
		if l.At.Before(since) {
			return
		}
		if first.IsZero() {
			first = l.At
		}
		switch {
		case strings.HasPrefix(l.Msg, claudetext.PatHeartbeat):
			beat, beatFailed = later(beat, l.At), time.Time{}
		case strings.HasPrefix(l.Msg, claudetext.PatStreamUp):
			streamFailed = time.Time{}
		case strings.HasPrefix(l.Msg, claudetext.PatHeartFailed):
			if old(l.At) {
				beatFailed = l.At
			}
		case strings.HasPrefix(l.Msg, claudetext.PatNoResponse), strings.HasPrefix(l.Msg, claudetext.PatConnError):
			if old(l.At) {
				streamFailed = l.At
			}
		}
	})
	s.LastHeartbeat = later(s.LastHeartbeat, beat)
	if first.IsZero() || now.Sub(first) < youngProcessAge {
		return
	}
	s.Owing = true
	s.LastFailure = later(s.LastFailure, later(beatFailed, streamFailed))
}

// readDebug reads the service's debug log and the sessions' beside it,
// for the run that started at since. It runs in a worker.
func readDebug(serviceLog string, since, now time.Time) debugSignals {
	var s debugSignals
	if b, err := readTail(serviceLog); err == nil {
		scanServiceLog(b, since, &s)
	}
	dir := filepath.Dir(serviceLog)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return s
	}
	for _, e := range ents {
		if !claudetext.SessionLog.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err != nil || info.ModTime().Before(since) {
			continue
		}
		if b, err := readTail(filepath.Join(dir, e.Name())); err == nil {
			scanSessionLog(b, since, now, &s)
		}
	}
	return s
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
