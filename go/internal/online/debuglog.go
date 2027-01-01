package online

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/claudetext"
)

// debugTail is the most of one debug log read at a judgement: its end.
const debugTail = 1 << 20

// debugSignals is what the debug logs say about a service's current run.
type debugSignals struct {
	Readable   bool   // the service's log has a stamped line of this run
	Written    bool   // the service's log was written to since the run began, whatever stands in it
	Told       bool   // a line of the run tells of its registration, its connection, or a session's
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
// start of a line; whole when that is all of it.
func readTail(path string) (b []byte, whole bool, _ error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	off := max(0, st.Size()-debugTail)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, false, err
	}
	if b, err = io.ReadAll(io.LimitReader(f, debugTail)); err != nil {
		return nil, false, err
	}
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, off == 0, nil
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
// started at since. Its failure line counts until its connection is back. t takes
// the texts, when it is not nil; whole: b is all of the log.
func scanServiceLog(b []byte, since time.Time, s *debugSignals, t *texts, whole bool) {
	var first, failed time.Time
	lines(b, func(l claudetext.DebugLine) {
		if l.At.Before(since) {
			t.begins()
			return
		}
		if s.Readable = true; first.IsZero() {
			first = l.At
		}
		said := l.OfConnection()
		t.ofService(l, said)
		switch v := said.(type) {
		case claudetext.Registered:
			s.Told, s.Registered, s.EnvID = true, true, v.Env
		case claudetext.HeartbeatFailed:
			s.Told, failed = true, l.At
		case claudetext.LoginRefused:
			s.Reason = reasonLoginInvalid
		case claudetext.Watch:
			s.Told = true
			switch {
			case v.Back():
				s.CutSince, failed = time.Time{}, time.Time{}
			case v.Left() && s.CutSince.IsZero():
				s.CutSince = l.At
			}
		case claudetext.NeedsPerson:
			s.Reason = v.Reason
		}
	})
	if whole && (first.IsZero() || first.Sub(since) <= beginning) {
		t.begins()
	}
	s.LastFailure = later(s.LastFailure, failed)
}

// scanSessionLog reads one session's debug log. A session younger
// than youngProcessAge is not counted: its failures and its missing
// heartbeats say nothing yet. A failed heartbeat counts until the session's
// next one goes out, a failure of its stream until the stream connects again;
// neither says anything of the other, nor of another session. t takes the texts of
// the log of that name, when it is not nil; whole: b is all of it.
func scanSessionLog(b []byte, since, now time.Time, s *debugSignals, t *texts, name string, whole bool) {
	var first time.Time
	reaches, streamed := false, false
	var beat, beatFailed, streamFailed time.Time
	old := func(at time.Time) bool { return at.Sub(first) >= youngProcessAge }
	lines(b, func(l claudetext.DebugLine) {
		if l.At.Before(since) {
			reaches = true // back to the beginning of the session, which came with the run or after it
			return
		}
		if first.IsZero() {
			first = l.At
		}
		said := l.InSession()
		t.ofSession(l, said)
		switch said.(type) {
		case claudetext.HeartbeatSent, claudetext.StreamConnected, claudetext.HeartbeatFailed, claudetext.StreamFailed:
			s.Told = true
		}
		switch said.(type) {
		case claudetext.HeartbeatSent:
			beat, beatFailed = later(beat, l.At), time.Time{}
		case claudetext.StreamConnected:
			streamFailed, streamed = time.Time{}, true
		case claudetext.HeartbeatFailed:
			if old(l.At) {
				beatFailed = l.At
			}
		case claudetext.StreamFailed:
			if old(l.At) {
				streamFailed = l.At
			}
		}
	})
	t.session(name, first, now, whole, reaches, streamed)
	s.LastHeartbeat = later(s.LastHeartbeat, beat)
	if first.IsZero() || now.Sub(first) < youngProcessAge {
		return
	}
	s.Owing = true
	s.LastFailure = later(s.LastFailure, later(beatFailed, streamFailed))
}

// readDebug reads the service's debug log and the sessions' beside it, at each
// place the log may lie, for the run that started at since, and gives the texts they
// hold to t, when it is not nil. It runs in a worker.
func readDebug(serviceLogs []string, since, now time.Time, t *texts) debugSignals {
	var s debugSignals
	for _, log := range serviceLogs {
		readDebugAt(log, since, now, &s, t)
	}
	return s
}

func readDebugAt(serviceLog string, since, now time.Time, s *debugSignals, t *texts) {
	if b, whole, err := readTail(serviceLog); err == nil {
		var of *texts // none from the log of earlier runs alone
		if info, err := os.Stat(serviceLog); err == nil && len(b) > 0 && info.ModTime().After(since) {
			s.Written, of = true, t
		}
		scanServiceLog(b, since, s, of, whole)
	}
	dir := filepath.Dir(serviceLog)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !claudetext.IsSessionLog(e.Name()) {
			continue
		}
		if info, err := e.Info(); err != nil || info.ModTime().Before(since) {
			continue
		}
		if b, whole, err := readTail(filepath.Join(dir, e.Name())); err == nil {
			scanSessionLog(b, since, now, s, t, e.Name(), whole)
		}
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
