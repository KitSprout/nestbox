package claudetext_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
)

// Each recorded sample of a line of the logs and of the output is known by the name of
// its own pattern, and no other line by any.
func TestALineIsKnownByTheNameOfItsText(t *testing.T) {
	const both = "session_heartbeat_failed" // HeartbeatFailed is of the log that it stands in
	found := map[string]bool{}
	for _, s := range fakeclaude.Samples() {
		var names []string
		if l, ok := claudetext.ParseDebugLine("2026-12-28T10:00:00.000Z " + s.Text); ok {
			names = append(names, claudetext.ServiceText(l.OfConnection()), claudetext.ServiceText(l.OfProcesses()), claudetext.SessionText(l.InSession()))
		} else if strings.HasPrefix(s.Name, "status_") {
			for _, l := range claudetext.StatusLines([]byte(s.Text + "\n")) {
				names = append(names, l.Pattern())
			}
		}
		for _, n := range slices.DeleteFunc(names, func(n string) bool { return n == "" }) {
			found[n] = true
			if n != s.Name && s.Name != "debug_line" { // whose samples are lines of every kind
				t.Errorf("a sample of %s is taken for %s: %s", s.Name, n, s.Text)
			}
		}
	}
	for _, want := range []string{"bridge_registered", "poll_login_refused", "bridge_watch", "transcript_copy_named", "service_at_capacity",
		"session_cannot_start", "session_process_ended", "session_heartbeat_sent", both, "stream_connected", "stream_failed", "archive_end",
		"archive_end_stale", "epoch_mismatch", "status_connected", "status_reconnecting", "status_reconnected", "status_gave_up"} {
		if !found[want] {
			t.Errorf("no sample is known as %s", want)
		}
	}
	for said, want := range map[any]string{claudetext.HeartbeatFailed{}: "bridge_heartbeat_failed", claudetext.NeedsPerson{}: "needs_person", nil: ""} {
		if got := claudetext.ServiceText(said); got != want {
			t.Errorf("%#v in a service's log is %q, want %q", said, got, want)
		}
	}
	for _, p := range []string{"bridge_heartbeat_failed", "needs_person"} {
		found[p] = true
	}
	for name := range found {
		if !slices.ContainsFunc(claudetext.Patterns, func(p decl.Pattern) bool { return p.Name == name }) {
			t.Errorf("%s is no pattern", name)
		}
	}
}

func TestMatchesKeepTheNewestTimeOfEachText(t *testing.T) {
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	m := claudetext.Matches{}
	m.Add("bridge_watch", at)
	m.Add("bridge_watch", at.Add(-time.Hour))
	m.Add("", at)
	if len(m) != 1 || !m["bridge_watch"].Equal(at) {
		t.Errorf("%v", m)
	}
}
