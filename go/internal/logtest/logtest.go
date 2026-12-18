// Package logtest keeps log records as values for tests, so a test asserts on
// a record's component, operation, reason code and folder, never on free
// text.
package logtest

import (
	"sync"

	"nestbox/internal/logx"
)

// Sink is a logx.Sink that keeps every record.
type Sink struct {
	mu   sync.Mutex
	recs []logx.Record
}

// Write keeps r.
func (s *Sink) Write(r logx.Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs = append(s.recs, r)
}

// Records returns the records kept so far, oldest first.
func (s *Sink) Records() []logx.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]logx.Record(nil), s.recs...)
}

// Find returns the records matching comp, op, code and folder; an empty
// argument matches anything.
func (s *Sink) Find(comp, op, code, folder string) []logx.Record {
	var out []logx.Record
	for _, r := range s.Records() {
		if (comp == "" || r.Comp == comp) && (op == "" || r.Op == op) &&
			(code == "" || r.Code == code) && (folder == "" || r.Folder == folder) {
			out = append(out, r)
		}
	}
	return out
}
