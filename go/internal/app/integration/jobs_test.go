package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The example extension runs a script a session names in a message, and its
// answer comes into that session at the next turn; what the user's own
// script sends comes in there too.
func TestTheExampleOfTheMessagesRunsAScriptAndAnswersTheSession(t *testing.T) {
	scenario(t)
	bin := t.TempDir()
	path := "PATH=" + bin + ":/usr/bin:/bin"
	m, records, session := sessionHost(t, path)
	m.cmdEnv = append(m.cmdEnv, path)
	if err := os.Symlink(m.p.executable(), filepath.Join(bin, "nestbox")); err != nil {
		t.Fatal(err)
	}
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	scripts := filepath.Join(m.home, "jobs")
	if err := os.MkdirAll(scripts, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "build"), []byte("#!/bin/sh\necho run >> runs\necho all built\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	dir, err := filepath.Abs("../../../../examples/extensions/jobs")
	if err != nil {
		t.Fatal(err)
	}
	// From the row that adds up to the folders it sends to; the entry is the
	// first of them, web the second. Then its messages come in at the next
	// turn.
	m.termAnswer = strings.Repeat(menuUp, 4) + "\r" + menuDown + " \r" + menuDown + "\r" + menuDown + "\r" + strings.Repeat(menuDown, 4) + "\r"
	out, code := m.onTerminal("extensions", "add", dir)
	m.termAnswer = ""
	if code != 0 || !strings.Contains(out, "jobs was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}

	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	ask1 := func(body string) string {
		t.Helper()
		text, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-send-%d", dropSeq.Add(1)),
			call(1, "inbox_send", map[string]any{"to": "extension:jobs", "text": body}))[1])
		if isErr {
			t.Fatalf("send: %s", text)
		}
		id := reMsg.FindString(text)
		if !within(commandTime, func() bool { return m.inboxState(id) == "answered" }) {
			t.Fatalf("the message is %s\n%s", m.inboxState(id), m.logLines("inbox.handover"))
		}
		return hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web")
	}
	if in := ask1("build"); !strings.Contains(in, "build ended with exit code 0") || !strings.Contains(in, "all built") {
		t.Errorf("the result did not come in: %s", in)
	}
	if in := ask1("deploy"); !strings.Contains(in, "Nothing was started") {
		t.Errorf("the answer to another word did not come in: %s", in)
	}
	if b, err := os.ReadFile(filepath.Join(scripts, "runs")); err != nil || string(b) != "run\n" {
		t.Errorf("the script ran %q %v", b, err)
	}

	if r := m.command("api", "send", "--extension", "jobs", "--to", "web/1", "--text", "Backup failed: the disk is full"); r.code != 0 {
		t.Fatalf("api send: %s", r)
	}
	if in := hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web"); !strings.Contains(in, "Backup failed: the disk is full") {
		t.Errorf("the script's message did not come in: %s", in)
	}
	m.stopSystemService()
}
