package integration

import (
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// On a loaded host Claude Code is slow: a service writes nothing for
// seconds after it started (9 s was seen), and a usage read can take longer
// than nestbox's limit for it. The slow service is judged starting, then
// online, and no event opens for it; the usage read that passes the limit
// says so, names no login problem, and opens no event.
func TestASlowServiceStartAndAUsageReadPastItsLimitOpenNoEvent(t *testing.T) {
	scenario(t)
	m, _ := claudeHost(t, fakeclaude.Control{DelayMS: map[string]int{"usage": 25000},
		Service: fakeclaude.Service{Register: true, StartDelayMS: 8000}})
	m.waitEntry("starting", func(e map[string]any) bool { return e["state"] == "starting" })
	m.waitEntryOnline("online", isOnline)
	r := m.command("usage")
	if out := r.stdout + r.stderr; !strings.Contains(out, "Claude Code did not answer in time") ||
		strings.Contains(strings.ToLower(out), "login") {
		t.Fatalf("the usage read past its limit: %s", r)
	}
	m.noEventOpen()
	m.stopSystemService()
}
