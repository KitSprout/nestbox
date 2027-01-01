package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest/envelope"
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
	reportOfInterface2(t, m)
	channelOfInterface2(t, m)
	m.stopSystemService()
}

// reportOfInterface2 adds an extension of interface 2: its program is given the envelope,
// asks for its configuration by nestbox api, and says by a request what became of the report.
func reportOfInterface2(t *testing.T, m *host) {
	t.Helper()
	dir, there := filepath.Join(m.home, "mail"), filepath.Join(m.home, "there")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("mail", "1.0.0", "mail the report") +
			`, "settings": [{"key": "to", "ask": "To whom", "default": "amy"}], "report": {"every": "1h", "run": ["./take.sh"]}}`,
		"take.sh": fmt.Sprintf("#!/bin/sh\ncat > report.json\n'%[1]s' api config --json > config.json || exit 1\n[ -e '%[2]s' ] && exit 0\n"+
			"id=$(sed 's/.*\"id\":\"\\(rep-[0-9a-f]*\\)\".*/\\1/' report.json)\n"+
			"exec '%[1]s' api ack --id \"$id\" --outcome later --reason 'the server is away'\n", m.p.exe, there),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	out, code := m.onTerminal("extensions", "add", dir)
	if code != 0 || !strings.Contains(out, "Its first report was not taken: the server is away; ") {
		t.Fatalf("add: exit %d\n%s\n%s", code, out, m.logLines("extensions.request"))
	}
	read := func(name string) envelope.Envelope {
		t.Helper()
		b, err := os.ReadFile(m.data("extensions", "mail", "data", name))
		if err != nil {
			t.Fatal(err)
		}
		e, refused := envelope.Decode(b)
		if refused != nil {
			t.Fatalf("%s: %s\n%s", name, refused.Message, b)
		}
		return e
	}
	if e := read("report.json"); e.Type != "report" || e.Body.(*envelope.Report).Host.Nestbox == "" {
		t.Errorf("the report: %+v", e)
	}
	of, err := read("config.json").Body.(*envelope.Answer).To("config")
	if err != nil || string(of.(*envelope.Config).Choices.Settings["to"]) != `"amy"` {
		t.Errorf("the configuration: %+v, %v", of, err)
	}
	if err := os.WriteFile(there, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := m.onTerminal("report", "send", "mail"); code != 0 || !strings.Contains(out, "The report was taken.") {
		t.Errorf("sent again: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
}

// channelOfInterface2 adds an extension whose service has a channel: its program opens it,
// takes the report there, says how it stands and where its page is, is told of a change
// without being started again, and is the same after the background process was killed.
func channelOfInterface2(t *testing.T, m *host) {
	t.Helper()
	dir := filepath.Join(m.home, "line")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("line", "1.0.0", "keep a line open") +
			`, "settings": [{"key": "loud", "ask": "Be loud", "type": "switch"}], "report": {"every": "1h"}, "service": {"run": ["./serve.sh"], "channel": "stdio"}, "page": {}}`,
		"serve.sh": `#!/bin/sh
trap '' INT
echo $$ >> pids
echo "a stray print"
while IFS= read -r l; do
	printf '%s\n' "$l" >> heard
	id=$(printf '%s' "$l" | sed 's/^{"protocol":2,"type":"[a-z_]*","id":"\([^"]*\)".*/\1/')
	case "$l" in
	'{"protocol":2,"type":"hello"'*)
		printf '{"protocol":2,"type":"hello","id":"%s"}\n' "$id"
		echo '{"protocol":2,"type":"health","id":"h","state":"ok","message":"connected"}'
		echo '{"protocol":2,"type":"page","id":"p","url":"http://127.0.0.1:8420/"}' ;;
	*'"what":"stopping"'*) exit 0 ;;
	'{"protocol":2,"type":"report"'*) printf '{"protocol":2,"type":"ack","id":"%s","outcome":"done"}\n' "$id" ;;
	esac
done
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		b, _ := os.ReadFile(m.data("extensions", "line", "data", name))
		return string(b)
	}
	heard := func(what string, times int) {
		t.Helper()
		if !within(commandTime, func() bool { return strings.Count(read("heard"), what) >= times }) {
			t.Fatalf("it did not hear %s %d times:\n%s\n%s", what, times, read("heard"), m.logLines("extensions."))
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, "Its first report was taken.") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	heard(`"type":"report"`, 1)
	if !within(commandTime, func() bool { return strings.Contains(m.command("extensions", "-v").stdout, ": ok, connected\n") }) {
		t.Fatalf("it does not say how it stands:\n%s", m.command("extensions", "-v").stdout)
	}
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY")+os.Getenv("WAYLAND_DISPLAY") != "" {
		t.Log("open is not tried: a browser would open")
	} else if out, code := m.onTerminal("line", "open"); code != 0 || !strings.Contains(out, "http://127.0.0.1:8420/") {
		t.Errorf("open: exit %d\n%s", code, out)
	}
	m.termAnswer = "\r" + menuDown + menuDown + menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "line"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	heard(`"what":"config_changed"`, 1)
	hellos := strings.Count(read("heard"), `"type":"hello"`)
	opened := func() int {
		return strings.Count(m.logLines(`"op":"extensions.channel"`), `"msg":"the channel of a background service is open","extension":"line"`)
	}
	before := opened()
	m.killWarden()
	heard(`"type":"hello"`, hellos+1)
	// Only once its answer is read is it told of anything more, its stop too.
	if !within(commandTime, func() bool { return opened() > before }) {
		t.Fatalf("its channel does not open again\n%s", m.logLines("extensions."))
	}
	if n := strings.Count(read("pids"), "\n"); n != 1 || !strings.Contains(read("heard"), `"loud":true`) {
		t.Errorf("it was started %d times:\n%s", n, read("heard"))
	}
	m.termAnswer = "y\r"
	if !within(commandTime, func() bool { return m.command("extensions").code == 0 }) {
		t.Fatal("the background process did not start again")
	}
	if out, code := m.onTerminal("extensions", "remove", "line"); code != 0 {
		t.Fatalf("remove: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if got, n := read("heard"), strings.Count(read("pids"), "\n"); !strings.HasSuffix(got, "\"what\":\"stopping\"}\n") || n != 1 {
		t.Errorf("it was started %d times and heard:\n%s", n, got)
	}
}
