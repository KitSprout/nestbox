package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/coretest/extdir"
)

// The background service of an extension is stopped and started by a command, which asks
// nothing: it stays as it was put over a restart of the warden, one of the keeper and an
// update, and runs again after a kill of its program. What cannot be is refused.
func TestAnExtensionsServiceStaysAsACommandPutIt(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	dir := filepath.Join(m.home, "board")
	write := func(more string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, text := range map[string]string{
			"nestbox-extension.json": extdir.Head("board", "1.0.0", "b") + `, "commands": [{"name": "go", "kind": "query", "brief": "go", "run": ["./serve.sh"]}` + more + `],
				"service": {"run": ["./serve.sh"], "without": "its page does not open"}}`,
			"serve.sh": "#!/bin/sh\necho $$ > pid\nexec sleep 100000\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("")
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.addExtension("plain", `, "commands": [{"name": "go", "kind": "query", "brief": "go", "run": ["./go.sh"]}]`, map[string]string{"go.sh": "#!/bin/sh\n"})
	state := func() string {
		for _, l := range strings.Split(m.command("extensions").stdout, "\n") {
			if strings.HasPrefix(l, "board ") {
				for _, w := range []string{"running", "off", "held", "starting", "backoff", "stopped", "exited"} {
					if strings.Contains(l, " "+w) {
						return w
					}
				}
				return l
			}
		}
		return "not there"
	}
	wait := func(want, when string) {
		t.Helper()
		if !within(commandTime, func() bool { return state() == want }) {
			t.Fatalf("%s the service is %s, not %s\n%s", when, state(), want, m.logLines("extensions."))
		}
	}
	run := func(want string, code int, args ...string) {
		t.Helper()
		out, got := m.onTerminal(append([]string{"extensions"}, args...)...)
		if text := strings.Join(strings.Fields(out), " "); got != code || !strings.Contains(text, want) || strings.Contains(text, "[y/N]") {
			t.Fatalf("%v: exit %d, want %d and %q\n%s", args, got, code, want, out)
		}
	}
	sets := func() int { return strings.Count(m.command("changes", "--all").stdout, "Runs its background service") }
	wait("running", "once it is added")

	const off = "board's background service is stopped and stays off: its page does not open; 'nestbox extensions start board' starts it again."
	run(off, 0, "stop", "board")
	wait("off", "after stop")
	run("board's background service is off already; 'nestbox extensions start board' starts it.", 0, "stop", "board")
	if n := sets(); n != 1 {
		t.Errorf("%d changes after two stops:\n%s", n, m.command("changes", "--all").stdout)
	}
	restarts := func(want string) {
		t.Helper()
		m.killWarden()
		if !within(commandTime, func() bool { return m.command("extensions").code == 0 }) {
			t.Fatal("the warden did not start again")
		}
		wait(want, "after a restart of the warden")
		m.stopSystemService()
		m.startSystemService()
		m.waitStatus()
		wait(want, "after a restart of the keeper")
		run("board", 0, "update", "board")
		wait(want, "after an update")
	}
	restarts("off")

	run("board's background service is started; it runs whenever nestbox does, until 'nestbox extensions stop board'.", 0, "start", "board")
	wait("running", "after start")
	run("board's background service is on already (running); it runs whenever nestbox does, until 'nestbox extensions stop board'.", 0, "start", "board")
	if n := sets(); n != 2 {
		t.Errorf("%d changes after two starts:\n%s", n, m.command("changes", "--all").stdout)
	}
	restarts("running")
	// served is the process that its program says it is, 0 until the one that runs has: the
	// state is "running" a moment before the program writes its own.
	served := func() int {
		b, _ := os.ReadFile(m.data("extensions", "board", "data", "pid"))
		if n, _ := strconv.Atoi(strings.TrimSpace(string(b))); n > 1 && alive(n) {
			return n
		}
		return 0
	}
	was := 0
	if !within(commandTime, func() bool { was = served(); return was != 0 }) {
		t.Fatalf("its program does not run; the service is %s", state())
	}
	if err := syscall.Kill(was, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !within(commandTime, func() bool { now := served(); return now != 0 && now != was && state() == "running" }) {
		t.Fatalf("after a kill the service is %s", state())
	}

	// What the folder gained meanwhile is not agreed to by either.
	write(`, {"name": "wipe", "kind": "action", "brief": "wipe all", "run": ["./serve.sh"]}`)
	run(off, 0, "stop", "board")
	m.termAnswer = menuDown + "\r" // Cancel
	if out, _ := m.onTerminal("extensions", "update", "board"); !strings.Contains(out, "Claude can wipe all") {
		t.Errorf("an update after it does not ask for what is new:\n%s", out)
	}
	m.termAnswer = ""

	run("plain has no background service", 1, "stop", "plain")
	run("no extension named \"nosuch\"", 1, "start", "nosuch")
	if r := m.command("extensions", "start", "board"); r.code != 3 || state() != "off" {
		t.Errorf("without a terminal: %s, the service is %s", r, state())
	}
	m.stopSystemService()
}
