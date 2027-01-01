package integration

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// inboxHost is sessionHost with the inbox's drop folder set, and
// the entry's service online; it returns the drop folder, the sessions'
// folder and the entry service's pid.
func inboxHost(t *testing.T) (m *host, drop, session string, entryPID int) {
	t.Helper()
	drop = t.TempDir()
	m, records, session := sessionHost(t, "NESTBOX_TEST_INBOX_DROP="+drop)
	m.waitEntryOnline("online", isOnline)
	if !within(onlinePatience, func() bool {
		srv := m.services(records)
		if len(srv) == 0 {
			return false
		}
		entryPID = srv[len(srv)-1].PID
		_, err := os.Stat(filepath.Join(session, strconv.Itoa(entryPID)))
		return err == nil
	}) {
		t.Fatalf("the entry's session did not start\n%s", m.systemServiceOutput())
	}
	return m, drop, session, entryPID
}

// dropSeq numbers dropped files; scenarios run in parallel, so it is atomic.
var dropSeq atomic.Int64

// dropMessage writes a message through the inbox's write path and returns its
// answer.
func dropMessage(t *testing.T, drop string, msg map[string]any) map[string]any {
	t.Helper()
	name := filepath.Join(drop, fmt.Sprintf("m%03d", dropSeq.Add(1)))
	b, _ := json.Marshal(msg)
	if err := os.WriteFile(name+".json.tmp", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name+".json.tmp", name+".json"); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(name + ".result")
		return err == nil && json.Unmarshal(b, &out) == nil
	}) {
		t.Fatal("the inbox did not take the dropped message")
	}
	return out
}

// hookRun runs the hook program for event in the session of the service
// pid and returns what it wrote for Claude Code.
func hookRun(t *testing.T, session string, pid int, event string) string {
	t.Helper()
	dir := filepath.Join(session, strconv.Itoa(pid))
	in := filepath.Join(dir, fmt.Sprintf("hook.%s.%d.in", event, dropSeq.Add(1)))
	if err := os.WriteFile(in+".tmp", []byte(`{"session_id":"s-inbox","hook_event_name":"`+event+`","prompt":"hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in+".tmp", in); err != nil {
		t.Fatal(err)
	}
	var out []byte
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(strings.TrimSuffix(in, ".in") + ".out")
		out = b
		return err == nil
	}) {
		t.Fatalf("the hook %s did not run", event)
	}
	return string(out)
}

// promptOfAClaudeBelow has the session of the service pid start a Claude Code right below
// itself, as a hook of the user's can, and gives what the prompt's hook brings into that one.
func promptOfAClaudeBelow(t *testing.T, m *host, session string, pid int) string {
	t.Helper()
	dir := filepath.Join(session, strconv.Itoa(pid))
	name := fmt.Sprintf("run.below-%d", dropSeq.Add(1))
	prompt, got := filepath.Join(dir, name+".prompt"), filepath.Join(dir, name+".got")
	if err := os.WriteFile(prompt, []byte(`{"session_id":"s-below","hook_event_name":"UserPromptSubmit","prompt":"summarise"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(`exec /bin/bash -c 'exec -a claude /bin/sh -c "\"%s\" hook UserPromptSubmit < \"%s\" > \"%s\"; exit 0"'`,
		m.data("versions", "nestbox", "test", "nestbox"), prompt, got)
	in := filepath.Join(dir, name+".in")
	if err := errors.Join(os.WriteFile(in+".tmp", []byte(line), 0o600), os.Rename(in+".tmp", in)); err != nil {
		t.Fatal(err)
	}
	if !within(commandTime, func() bool { _, err := os.Stat(filepath.Join(dir, name+".out")); return err == nil }) {
		t.Fatal("the Claude Code below the session did not run")
	}
	out, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (m *host) inboxState(id string) string {
	m.t.Helper()
	r := m.command("inbox", "read", id, "--json")
	var row struct {
		State string `json:"state"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &row) != nil {
		m.t.Fatalf("inbox read: %s", r)
	}
	return row.State
}

// A message to the entry is brought in at a turn's start only once an item of the
// entry's list names the session; brought in, it is read. What a session has stays its
// own while the session can be resumed. A session asks for no messages of its own. A refusal is recorded with its reason. The
// messages and their states survive a restart.
func TestTheInboxDeliversAtATurnByTheListAndKeepsItsMessages(t *testing.T) {
	scenario(t)
	m, drop, session, pid := inboxHost(t)
	hookRun(t, session, pid, "SessionStart")

	first := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "first words"})
	if first["delivery"] != "waits" {
		t.Fatalf("answer: %v", first)
	}
	if out := hookRun(t, session, pid, "UserPromptSubmit"); strings.Contains(out, "first words") {
		t.Fatalf("brought in without an item: %s", out)
	}

	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "next_turn", session = "entry/1"}]`)
	second := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "second words"})
	if second["delivery"] != "subscribed" {
		t.Fatalf("answer: %v", second)
	}
	id2 := second["id"].(string)
	if out := promptOfAClaudeBelow(t, m, session, pid); strings.Contains(out, "second words") || m.inboxState(id2) != "unread" {
		t.Fatalf("a Claude Code that a hook of the session starts has its message, now %s: %s", m.inboxState(id2), out)
	}
	proposed := func() string {
		text, isErr := toolText(t, ask(t, session, pid, fmt.Sprintf("propose%d", dropSeq.Add(1)), call(1, "changes_propose",
			map[string]any{"kind": "setting", "content": map[string]string{"key": "defaults.capacity", "value": "3"}}))[1])
		if isErr {
			t.Fatalf("changes_propose: %s", text)
		}
		return readProposal(text).Summary
	}
	const given = "The session that asked was given messages from others in the same turn, so the request may come from one of them."
	if text := proposed(); strings.Contains(text, given) {
		t.Fatalf("before anything came in: %s", text)
	}
	out := hookRun(t, session, pid, "UserPromptSubmit")
	if !strings.Contains(out, "second words") {
		t.Fatalf("not brought in: %s\n%s", out, m.systemServiceOutput())
	}
	if !within(commandTime, func() bool { return m.inboxState(id2) == "read" }) {
		t.Fatalf("not read after delivery: %s", m.inboxState(id2))
	}
	if text := proposed(); !strings.HasSuffix(text, given) {
		t.Fatalf("in the turn into which nestbox brought messages: %s", text)
	}
	hookRun(t, session, pid, "UserPromptSubmit")
	if text := proposed(); strings.Contains(text, given) {
		t.Fatalf("after the user spoke again: %s", text)
	}

	refused := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "nowhere", "body": "stray words"})
	if refused["refused"] != "target_unknown" {
		t.Fatalf("answer: %v", refused)
	}
	if r := m.command("events", "--all", "--json"); !strings.Contains(r.stdout, "message_rejected") ||
		!strings.Contains(r.stdout, "target_unknown") || strings.Contains(r.stdout, "stray words") {
		t.Fatalf("events: %s", r)
	}

	// The first message came in with the second and is read too; a third
	// waits, as no turn starts after it.
	third := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "third words"})
	id1 := third["id"].(string)
	claim := call(1, "inbox_claim", map[string]any{"id": id1})
	if text, isErr := toolText(t, ask(t, session, pid, "claim", claim)[1]); isErr {
		t.Fatalf("claim: %s", text)
	}
	if m.inboxState(id1) != "read" {
		t.Fatal("not claimed")
	}

	if text, isErr := toolText(t, ask(t, session, pid, "subscribe", call(1, "inbox_subscribe", map[string]any{"items": []string{"direct"}}))[1]); !isErr ||
		!strings.Contains(text, "Nothing was asked for: item 1: an item is a table.") {
		t.Fatalf("a session asks in the words of an earlier version: %s", text)
	}
	// A restart of its service ends a session and resumes it: what it has stays its own.
	hookRun(t, session, pid, "SessionEnd")
	hookRun(t, session, pid, "SessionStart")
	m.stopSystemService()
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	if m.inboxState(id1) != "read" || m.inboxState(id2) != "read" {
		t.Fatalf("after the restart: %s %s", m.inboxState(id1), m.inboxState(id2))
	}

	m.stopSystemService()
}

// A message the inbox refuses is kept: nestbox blocked lists it without its
// text, and neither the events nor the list carry the text.
func TestARefusedMessageIsKeptAndListedWithoutItsText(t *testing.T) {
	scenario(t)
	m, drop, _, _ := inboxHost(t)
	refused := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "nowhere", "body": "kept-secret-words"})
	if refused["refused"] != "target_unknown" {
		t.Fatalf("answer: %v", refused)
	}
	r := m.command("blocked", "--json")
	if !strings.Contains(r.stdout, "target_unknown") || !strings.Contains(r.stdout, "nowhere") || strings.Contains(r.stdout, "kept-secret-words") {
		t.Fatalf("blocked: %s", r)
	}
	if ev := m.command("events", "--all", "--json"); strings.Contains(ev.stdout, "kept-secret-words") {
		t.Fatalf("events carry the text: %s", ev)
	}
}
