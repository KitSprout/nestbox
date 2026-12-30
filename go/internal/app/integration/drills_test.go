package integration

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fault is how something that goes wrong is told: in the log and by an event with the
// folder, the reason and the time, and in the status with the reason.
type fault struct {
	since  time.Time // not before it: when the test began or the fault was made
	folder string    // "" for the host's
	// logged are words of the line in the log, beside the folder.
	logged []string
	// event is its code, "" where another check looks at it, and says what stands in its text.
	event, says string
	// state and reason are the entry's in the status, "" where it is over by then.
	state, reason string
}

// toldAs checks that the fault is told in each of the three.
func (m *host) toldAs(t *testing.T, f fault) {
	t.Helper()
	found := false
	for line := range strings.Lines(m.logLines(f.logged[0])) {
		_, raw, _ := strings.Cut(line, ": ")
		var r struct {
			T      string `json:"t"`
			Folder string `json:"folder"`
		}
		if json.Unmarshal([]byte(raw), &r) != nil || r.Folder != f.folder {
			continue
		}
		all := true
		for _, w := range f.logged {
			all = all && strings.Contains(raw, w)
		}
		if at, err := time.Parse(time.RFC3339Nano, r.T); all && err == nil && !at.Before(f.since.Truncate(time.Millisecond)) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("the log has no line of %q with %q since %s:\n%s", f.folder, f.logged, f.since, m.logLines(f.logged[0]))
	}
	if f.event != "" {
		var last map[string]any
		for _, e := range m.recordedEvents(f.event) {
			if folder, _ := e["folder"].(string); folder == f.folder {
				last = e
			}
		}
		if last == nil {
			t.Fatalf("no event %s of %q", f.event, f.folder)
		}
		at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(last["created_at"]))
		if err != nil || at.Before(f.since.Truncate(time.Millisecond)) || at.After(realClock.Now()) {
			t.Errorf("the event %s is of %v (%v), the fault began at %s", f.event, last["created_at"], err, f.since)
		}
		if what := fmt.Sprint(last["what"]); !strings.Contains(what, f.says) {
			t.Errorf("the event %s says %q, want %q in it", f.event, what, f.says)
		}
	}
	last := ""
	if f.state != "" && !within(onlinePatience, func() bool {
		doc, _, _ := m.statusJSON()
		e := entry(doc)
		reason, _ := e["reason"].(string)
		last = fmt.Sprintf("%v, %s", e["state"], reason)
		return last == f.state+", "+f.reason
	}) {
		t.Errorf("the status has the entry as %s, want %s, %s", last, f.state, f.reason)
	}
}
