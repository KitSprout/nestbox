package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// openAs opens a session in the service pid as from the app and returns
// the file the service writes its id to once it started it.
func openAs(t *testing.T, session string, pid int, name string) string {
	t.Helper()
	f := filepath.Join(session, strconv.Itoa(pid), "open."+name)
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return f + ".id"
}

// openedID waits until the service started the session of an open.
func openedID(t *testing.T, idFile string) string {
	t.Helper()
	var id string
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(idFile)
		id = strings.TrimSpace(string(b))
		return err == nil && id != ""
	}) {
		t.Fatalf("the service never started the session of %s", idFile)
	}
	return id
}

// The entry's service takes two sessions at once. A second opened from
// the app gets the next address; a third is refused with the service's
// capacity line, and one event says the service is full and names the idle
// sessions to close. The user archives one in the app: it is archived
// in the list, no event says it could not start, the waiting session
// opens in the freed place, and the full event closes.
func TestAFullServiceNamesItsIdleSessionsAndAnArchivedOneFreesThePlace(t *testing.T) {
	scenario(t)
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Capacity = true, true, 2
	}, nil)
	m.waitEntryOnline("online", isOnline)
	pid, first := liveService(t, m, records, session, "")
	m.waitState("entry", first, "active")
	second := openedID(t, openAs(t, session, pid, "a"))
	m.waitState("entry", second, "active")
	if a, b := m.addressOf(first), m.addressOf(second); !strings.HasSuffix(a, "/entry/1") || !strings.HasSuffix(b, "/entry/2") {
		t.Fatalf("the addresses %s and %s", a, b)
	}

	waiting := openAs(t, session, pid, "b")
	var full []map[string]any
	if !within(onlinePatience, func() bool {
		full = m.eventsOpenFor("session_open_failed", "entry")
		return len(full) > 0
	}) {
		t.Fatalf("no event for the full service\n%s", m.systemServiceOutput())
	}
	text := fmt.Sprint(full)
	short := func(id string) string { _, a, _ := strings.Cut(m.addressOf(id), "/"); return a }
	if len(full) != 1 || !strings.Contains(text, "Service full") || !strings.Contains(text, "such as "+short(first)+", "+short(second)+".") {
		t.Fatalf("the full service's event: %v", full)
	}

	if err := os.WriteFile(filepath.Join(session, strconv.Itoa(pid), second, "archive"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.waitState("entry", second, "archived")
	third := openedID(t, waiting)
	m.waitState("entry", third, "active")
	if !within(onlinePatience, func() bool { return len(m.eventsOpenFor("session_open_failed", "entry")) == 0 }) {
		t.Fatalf("the event stays open: %v", m.eventsOpenFor("session_open_failed", "entry"))
	}
	states := m.sessionStates("entry")
	if states[first] != "active" || states[second] != "archived" || states[third] != "active" ||
		!strings.HasSuffix(m.addressOf(third), "/entry/3") {
		t.Fatalf("after the archive: %v", states)
	}
	m.noEventOpen()
	m.stopSystemService()
}
