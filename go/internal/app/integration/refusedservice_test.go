package integration

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
)

// An extension's service that sends on and on what is refused, on a host that keeps 100,000
// refused messages already, holds nobody up: commands are answered as before it, 20 of its
// messages are kept in the minute, and one event says how many more there were.
func TestAServiceWhoseMessagesAreAllRefusedHoldsUpNobody(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	dir := filepath.Join(m.home, "stubborn")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("stubborn", "1.0.0", "b") + `, "messages": {"send": "what it finds"}, "service": {"run": ["./serve.sh"], "channel": "stdio"}}`,
		"serve.sh": `#!/bin/sh
IFS= read -r l
id=$(printf '%s' "$l" | sed 's/^{"protocol":2,"type":"hello","id":"\([^"]*\)".*/\1/')
printf '{"protocol":2,"type":"hello","id":"%s"}\n' "$id"
cat > /dev/null &
while [ ! -e go ]; do sleep 0.1; done
exec yes '{"protocol":2,"type":"send","id":"s","to":"nowhere","text":"the same again"}'
`} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r\r \r" + strings.Repeat(menuDown, 3) + "\r" // it may send to the entry
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	m.stopSystemService()
	m.keepMany(100_000)
	m.startSystemService()
	m.waitStatus()

	// The longest of some answers.
	longest := func() (most time.Duration) {
		t.Helper()
		for range 15 {
			start := realClock.Now()
			if r := m.command("status"); r.code != 0 {
				t.Fatalf("status: %s", r)
			}
			most = max(most, realClock.Now().Sub(start))
		}
		return most
	}
	before := longest()
	if err := os.WriteFile(m.data("extensions", "stubborn", "data", "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	kept := func() int {
		n := 0
		for _, l := range strings.Split(m.command("blocked", "--limit", "1000", "--since", "10m").stdout, "\n") {
			if strings.Contains(l, "extension:stubborn") {
				n++
			}
		}
		return n
	}
	if !within(commandTime, func() bool { return kept() >= 20 }) {
		t.Fatalf("%d of its messages are kept\n%s", kept(), m.logLines("inbox."))
	}
	during := longest()
	t.Logf("status took at most %s before, %s while it sends", before, during)
	if during > 3*before+time.Second {
		t.Errorf("status took %s while it sends, %s before", during, before)
	}
	if n := kept(); n > 40 { // the 20 of a second minute may have begun
		t.Errorf("%d of its messages are kept", n)
	}
	m.stopSystemService() // the minute is told as the warden ends
	m.startSystemService()
	m.waitStatus()
	if told := fmt.Sprint(m.recordedEvents("message_rejected")); !strings.Contains(told, "more messages from extension:stubborn were refused within that minute") {
		t.Errorf("nothing tells how many more there were: %s", told[:min(len(told), 2000)])
	}
	m.stopSystemService()
}

// keepMany puts n refused messages among those that are kept, a second apart, while nothing
// of nestbox runs.
func (m *host) keepMany(n int) {
	m.t.Helper()
	folder := under.layout(m.home).SecretsBlocked()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		m.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+under.layout(m.home).DB()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < ?)
	INSERT INTO blocked_entries (id, kind, sender, target, at, reason, size, bytes, file)
	SELECT printf('blk-seed%06d', i), 'message', 'extension:other', 'box/docs', ? - (? - i) * 1000, 'not_allowed', 2, 2, printf('blk-seed%06d.json', i) FROM c`,
		n, realClock.Now().Add(-time.Hour).UnixMilli(), n); err != nil {
		m.t.Fatal(err)
	}
	for i := range n {
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("blk-seed%06d.json", i)), []byte("{}"), 0o600); err != nil {
			m.t.Fatal(err)
		}
	}
}
