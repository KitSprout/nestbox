package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The example extension posts the report to its own receiver: at once when it
// is added, tried again while the receiver is away, and once more when it is
// asked for.
func TestTheExampleOfTheReportPostsItToItsReceiver(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("the example's receiver needs python3")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("the example needs curl")
	}
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	dir, err := filepath.Abs("../../../../examples/extensions/post-report")
	if err != nil {
		t.Fatal(err)
	}
	db, log := filepath.Join(m.home, "reports.db"), filepath.Join(m.home, "receiver.log")
	serve := func(port string) (string, func()) {
		t.Helper()
		out, err := os.Create(log)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", filepath.Join(dir, "src", "receiver.py"), "serve", "--port", port, "--file", db)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); out.Close() }
		t.Cleanup(stop)
		at := ""
		if !within(commandTime, func() bool {
			b, _ := os.ReadFile(log)
			at = regexp.MustCompile(`:(\d+)/report`).FindString(string(b))
			return at != ""
		}) {
			t.Fatal("the receiver did not start")
		}
		return strings.TrimSuffix(strings.TrimPrefix(at, ":"), "/report"), stop
	}
	posted := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), `"POST /report HTTP/1.1" 204`)
	}

	port, stop := serve("0")
	proposed := "http://127.0.0.1:8765/report"
	m.termAnswer = menuUp + menuUp + menuUp + "\r" + strings.Repeat("\x7f", len(proposed)) + "http://127.0.0.1:" + port + "/report\r" + menuDown + menuDown + menuDown + "\r"
	out, code := m.onTerminal("extensions", "add", dir)
	if code != 0 || !strings.Contains(out, "Gets a report with each reading of the usage") || !strings.Contains(out, "Its first report was taken.") || posted() < 1 {
		t.Fatalf("add: exit %d, %d posted\n%s\n%s", code, posted(), out, m.logLines("reports."))
	}
	if r := m.command("report"); r.code != 0 || !strings.Contains(r.stdout, "post-report gets it live, with each usage reading: last taken ") {
		t.Fatalf("report: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	// A reading of the usage may bring one more at any time.
	before := posted()
	if out, code := m.onTerminal("report", "send", "post-report", "--since", "7d"); code != 0 || posted() <= before {
		t.Fatalf("report send: exit %d, %d posted\n%s", code, posted(), out)
	}

	stop()
	if out, code := m.onTerminal("report", "send", "post-report"); code != 1 || !strings.Contains(out, "did not take the report") {
		t.Fatalf("with the receiver away: exit %d\n%s", code, out)
	}
	if out := m.command("extensions").stdout; strings.Contains(out, "problem") {
		t.Fatalf("a report asked for changed the state:\n%s", out)
	}
	// Turned off and on while the receiver is away, it is tried until it is there.
	m.termAnswer = menuDown + menuDown + "\r" + menuDown + menuDown + menuDown + "\r" + menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "post-report"); code != 0 {
		t.Fatalf("off: exit %d\n%s", code, out)
	}
	m.termAnswer = menuDown + menuDown + "\r" + menuUp + menuUp + menuUp + "\r" + menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "post-report"); code != 0 || !strings.Contains(out, "Its first report was not taken: curl:") {
		t.Fatalf("on: exit %d\n%s", code, out)
	}
	if out := m.command("extensions").stdout; !strings.Contains(out, "problem") {
		t.Fatalf("the list does not say it:\n%s", out)
	}
	serve(port)
	m.termAnswer = menuDown + menuDown + menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "post-report"); code != 0 || !strings.Contains(out, "Its report was taken.") || posted() < 1 {
		t.Fatalf("saved again with the receiver there: exit %d, %d posted\n%s", code, posted(), out)
	}
	m.termAnswer = ""
	m.stopSystemService()
}
