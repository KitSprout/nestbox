package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/proc"
)

// onlinePatience is how long a scenario waits for a service to come online:
// online looks at 1, 5 and 15 s after a start and then every 30 s, and a
// loaded host can slip past one look.
const onlinePatience = 60 * time.Second

// within polls cond until it holds or d runs out.
func within(d time.Duration, cond func() bool) bool {
	deadline := realClock.Now().Add(d)
	for {
		if cond() {
			return true
		}
		if realClock.Now().After(deadline) {
			return false
		}
		_ = clock.Sleep(context.Background(), realClock, poll)
	}
}

// waitEntryOnline waits, with the online patience, until the entry's status
// satisfies cond.
func (m *host) waitEntryOnline(what string, cond func(map[string]any) bool) {
	m.t.Helper()
	var last map[string]any
	if !within(onlinePatience, func() bool {
		doc, _, ok := m.statusJSON()
		last = entry(doc)
		return ok && last != nil && cond(last)
	}) {
		m.t.Fatalf("the entry was never %s; last %v\n%s", what, last, m.systemServiceOutput())
	}
}

// questionPrompt is the end of the yes/no question a terminal change asks, or
// of a question with a value shown.
// questionPrompt ends a question, the prompt for a login's code, or the key
// line of a menu.
var questionPrompt = regexp.MustCompile(`\[y/N\] |give none\): $|\]: $|Esc cancel\x1b\[22m\r*\n$`)

// confirmAtTerminal runs a change command on a pseudo-terminal, as a person
// at the host does, and answers yes to the question it asks. It returns the
// command's output.
func (m *host) confirmAtTerminal(args ...string) string {
	m.t.Helper()
	out, code := m.onTerminal(args...)
	if code != 0 {
		m.t.Fatalf("nestbox %s: exit %d\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

// onTerminal is confirmAtTerminal for a command whose exit status the caller
// judges: it returns the output (standard output and error as the terminal
// shows them) and the exit status.
func (m *host) onTerminal(args ...string) (string, int) {
	m.t.Helper()
	return m.onTerminalHeld(nil, args...)
}

// onTerminalHeld is onTerminal for a person who answers the question only once
// answer is closed; nil: at once.
func (m *host) onTerminalHeld(answer <-chan struct{}, args ...string) (string, int) {
	m.t.Helper()
	limit := commandTime
	if m.termTime > 0 {
		limit = m.termTime
	}
	ctx, cancel := clock.WithTimeout(context.Background(), realClock, limit)
	defer cancel()
	// The command runs detached from this test's process tree, as a
	// person's terminal is: the warden takes a command with Claude Code
	// among its ancestors for a session's, and the tests may run under
	// one. A subshell starts it in the background and exits at once, so it
	// is adopted by the system; it waits a moment before it asks, and its
	// exit status is written to a file the terminal's shell waits for.
	status := filepath.Join(m.t.TempDir(), "exit")
	q := shellQuote(status)
	wait := "0.5"
	if m.termDelay != "" {
		wait = m.termDelay
	}
	line := `( (sleep ` + wait + `; "$0" "$@" </dev/tty; echo $? > ` + q + `) & ); while [ ! -s ` + q + ` ]; do sleep 0.05; done`
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", line, m.p.executable()}, args...)...)
	cmd.Env = append(append(append(m.p.env(m.home), "NESTBOX_TEST_APPLY_FOLLOW_SCALE=0.05"), m.cmdEnv...), m.termEnv...)
	cmd.Dir = m.home
	if m.termDir != "" {
		cmd.Dir = m.termDir
	}
	tty, err := proc.StartPTY(cmd)
	if err != nil {
		m.t.Fatalf("nestbox %s on a terminal: %v", strings.Join(args, " "), err)
	}
	defer tty.Close()
	var out strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReader(tty)
		typed := false
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			out.Write(buf[:n])
			if !typed {
				if questionPrompt.MatchString(out.String()) {
					typed = true
					if answer != nil {
						<-answer
					}
					text := m.termAnswer
					if text == "" {
						text = "y"
					}
					_, _ = tty.Write([]byte(text + "\n"))
				}
			}
			if err != nil {
				return
			}
		}
	}()
	_ = cmd.Wait()
	var exit string
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(status)
		exit = strings.TrimSpace(string(b))
		return err == nil && exit != ""
	}) {
		tty.Close()
		<-done
		m.t.Fatalf("nestbox %s did not end within %s:\n%s", strings.Join(args, " "), commandTime, out.String())
	}
	tty.Close()
	<-done
	n, err := strconv.Atoi(exit)
	if err != nil {
		m.t.Fatalf("nestbox %s: exit status %q", strings.Join(args, " "), exit)
	}
	return out.String(), n
}

// openEvents lists the open events of a code.
func (m *host) openEvents(code string) []map[string]any {
	m.t.Helper()
	return m.eventsListed(code, "events", "--json")
}

// recordedEvents lists every event of a code, closed ones and records too.
func (m *host) recordedEvents(code string) []map[string]any {
	m.t.Helper()
	return m.eventsListed(code, "events", "--all", "--json")
}

func (m *host) eventsListed(code string, args ...string) []map[string]any {
	m.t.Helper()
	r := m.command(args...)
	var l struct {
		Events []map[string]any `json:"rows"`
		Before []map[string]any `json:"events"` // of the release before
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &l) != nil {
		return nil
	}
	var out []map[string]any
	for _, e := range append(l.Events, l.Before...) {
		if e["code"] == code {
			out = append(out, e)
		}
	}
	return out
}

// steer rewrites the stand-in's control file; later runs follow it.
func steer(t *testing.T, m *host, records string, c fakeclaude.Control) {
	t.Helper()
	c.RecordDir = records
	c.Auth = map[string]any{"loggedIn": true, "authMethod": "claude.ai"}
	b := m.p.claudeControl(t, c)
	if err := os.WriteFile(filepath.Join(m.home, "claude", "control.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func hasArgs(r fakeclaude.Record, want ...string) bool {
	for i := range r.Args {
		if slices.Equal(r.Args[i:min(i+len(want), len(r.Args))], want) {
			return true
		}
	}
	return false
}

// A start option confirmed at the terminal is applied while the entry is
// idle: the service is started again with it and comes online.
func TestAStartOptionIsAppliedAtIdleWithARealRestart(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntryOnline("online", isOnline)
	m.confirmAtTerminal("settings", "set", "defaults.capacity", "3")
	if !within(onlinePatience, func() bool {
		runs := m.services(records)
		return len(runs) >= 2 && hasArgs(runs[len(runs)-1], "--capacity", "3")
	}) {
		t.Fatalf("the service was not started again with the option: %+v\n%s", m.services(records), m.systemServiceOutput())
	}
	m.waitEntryOnline("online with the new option", isOnline)
	if len(m.recordedEvents("settings_rolled_back")) != 0 {
		t.Fatal("the option fell back")
	}
	m.stopSystemService()
}

// A start option the service does not run with falls back: after its failed
// starts the option is taken out of the file and settings_rolled_back
// recorded.
func TestAStartOptionTheServiceDoesNotRunWithFallsBack(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}},
		"NESTBOX_TEST_KEEPER_TIMER_SCALE=0.01")
	m.waitEntryOnline("online", isOnline)
	steer(t, m, records, fakeclaude.Control{Service: fakeclaude.Service{ExitAfterMS: 50, ExitCode: 1}})
	m.confirmAtTerminal("settings", "set", "defaults.capacity", "3")
	if !within(onlinePatience, func() bool { return len(m.recordedEvents("settings_rolled_back")) == 1 }) {
		t.Fatalf("no fall-back; runs %d\n%s", len(m.services(records)), m.systemServiceOutput())
	}
	b, _ := os.ReadFile(m.data("config", "host.toml"))
	if strings.Contains(string(b), "capacity") {
		t.Fatalf("the option is still in host.toml:\n%s", b)
	}
	steer(t, m, records, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntryOnline("online with the options that worked", isOnline)
	m.stopSystemService()
}

// A Claude Code setting written by nestbox is in the user settings file;
// a hand edit of another key follows; the revert takes back only the key
// nestbox wrote.
func TestAClaudeCodeSettingIsWrittenAndRevertedLeavingAHandEditAlone(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	out := m.confirmAtTerminal("settings", "claude-set", "model", `"opus"`, "--user")
	file := filepath.Join(m.home, ".claude", "settings.json")
	var doc map[string]any
	read := func() {
		b, _ := os.ReadFile(file)
		doc = nil
		_ = json.Unmarshal(b, &doc)
	}
	if !within(patience, func() bool { read(); return doc["model"] == "opus" }) {
		t.Fatalf("not written: %v\n%s", doc, out)
	}
	doc["theme"] = "dark"
	b, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// The change is applied a moment after its confirmation is answered.
	id, r := "", m.command("changes", "--all", "--json")
	if !within(patience, func() bool {
		r = m.command("changes", "--all", "--json")
		var l struct {
			Changes []struct{ ID, Kind, State string } `json:"rows"`
		}
		_ = json.Unmarshal([]byte(r.stdout), &l)
		for _, c := range l.Changes {
			if c.Kind == "claude_setting" && c.State == "applied" {
				id = c.ID
			}
		}
		return id != ""
	}) {
		t.Fatalf("no applied Claude Code setting:\n%s\n%s", r, m.logLines("core.change", "settings_write"))
	}
	m.confirmAtTerminal("changes", "revert", id)
	if !within(patience, func() bool { read(); _, ok := doc["model"]; return !ok }) || doc["theme"] != "dark" {
		t.Fatalf("after the revert: %v", doc)
	}
	m.stopSystemService()
}
