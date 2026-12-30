package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/core/question"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/proc"
)

// openings is a host on which nestbox is asked to open sessions of itself.
type openings struct {
	*host
	records  string
	asked    string // the folder of the requests
	drop     string // that of the messages
	sessions string // the stand-in's sessions in the background
	// recordsLate has the sessions opened from now on write their record only after the
	// hook of their start.
	recordsLate func()
	// holdsCommand has claude --bg wait, once it has begun, until what it gives is called.
	holdsCommand func() (release func())
}

type openedSession struct {
	Address string `json:"address"`
	ID      string `json:"id"`
	PID     int    `json:"pid"`
	Code    string `json:"code"`
}

func openingHost(t *testing.T) *openings {
	t.Helper()
	o := &openings{asked: t.TempDir(), drop: t.TempDir()}
	m, records, _ := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns = true, true, true }, func(m *host) {
		o.sessions = filepath.Join(m.home, "background")
		path := filepath.Join(m.home, "claude", "control.json")
		b, err := os.ReadFile(path)
		var c fakeclaude.Control
		if err != nil || json.Unmarshal(b, &c) != nil {
			t.Fatalf("%s: %v", path, err)
		}
		c.Background = &fakeclaude.Session{Dir: o.sessions, Lines: true, Transcript: true, Hooks: true,
			Command: []string{m.data("versions", "nestbox", "test", "nestbox"), "mcp"}, Env: m.p.env(m.home)}
		fakeclaude.Write(t, path, c)
		o.recordsLate = func() {
			c.Background.LateRecord = true
			fakeclaude.Write(t, path, c)
		}
		o.holdsCommand = func() func() {
			file := filepath.Join(t.TempDir(), "go")
			c.HoldUntil = map[string]string{"background": file}
			fakeclaude.Write(t, path, c)
			return func() {
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, "NESTBOX_TEST_OPEN_SESSIONS="+o.asked, "NESTBOX_TEST_INBOX_DROP="+o.drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	o.host, o.records = m, records
	t.Cleanup(func() {
		dirs, _ := filepath.Glob(filepath.Join(o.sessions, "bg", "*"))
		for _, d := range dirs {
			within(commandTime, func() bool { return os.RemoveAll(d) == nil }) // which ends each
		}
	})
	m.waitEntryOnline("online", isOnline)
	web := filepath.Join(m.home, "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", web, "--name", "web")
	m.waitFolderOnline("web")
	return o
}

// request asks for a session of a folder and does not wait.
func (o *openings) request(name, folder string) {
	o.t.Helper()
	b, _ := json.Marshal(map[string]string{"folder": folder, "words": "the build is red", "line": question.DeliveryLine(1, "k3x")})
	part := filepath.Join(o.asked, name+".part")
	if err := os.WriteFile(part, b, 0o600); err != nil {
		o.t.Fatal(err)
	}
	if err := os.Rename(part, filepath.Join(o.asked, name+".open")); err != nil {
		o.t.Fatal(err)
	}
}

func (o *openings) open(name, folder string) (s openedSession) {
	o.t.Helper()
	o.request(name, folder)
	if !within(onlinePatience, func() bool {
		b, err := os.ReadFile(filepath.Join(o.asked, name+".result"))
		return err == nil && json.Unmarshal(b, &s) == nil
	}) {
		o.t.Fatalf("no answer about %s\n%s", name, o.systemServiceOutput())
	}
	if s.Code != "" || s.PID == 0 {
		o.t.Fatalf("%s was not opened: %+v\n%s", name, s, o.systemServiceOutput())
	}
	return s
}

// listed is a session as nestbox lists it, found by its address.
func (o *openings) listed(address string) (e struct {
	Kind, State, Title, Activity string
	Turns                        int
}) {
	o.t.Helper()
	var r struct {
		Sessions []json.RawMessage `json:"sessions"`
		Rows     []json.RawMessage `json:"rows"`
	}
	out := o.command("sessions", address, "--json").stdout
	if json.Unmarshal([]byte(out), &r) != nil {
		o.t.Fatalf("nestbox sessions %s: %s", address, out)
	}
	for _, row := range append(r.Sessions, r.Rows...) {
		_ = json.Unmarshal(row, &e)
	}
	return e
}

func (o *openings) wantState(s openedSession, state string) {
	o.t.Helper()
	if !within(onlinePatience, func() bool { return o.listed(s.Address).State == state }) {
		o.t.Fatalf("%s is %+v, not %s\n%s", s.Address, o.listed(s.Address), state, o.systemServiceOutput())
	}
}

func runs(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

// The program's own hooks and tools run in a session that nestbox opened, and are taken
// for its folder's: its first hook comes before the session is known. It goes on over a
// restart of the service and of the warden, and ends once it is archived in the app. So
// it is for one whose record comes so late that its first hook is not waited for.
func TestASessionThatNestboxOpenedHasItsFoldersHooksAndTools(t *testing.T) {
	scenario(t)
	o := openingHost(t)
	s := o.open("one", "web")
	if !strings.HasSuffix(s.Address, "/web/1") && !strings.HasSuffix(s.Address, "/web/2") {
		t.Errorf("address %s", s.Address)
	}
	if !within(onlinePatience, func() bool { e := o.listed(s.Address); return e.State == "active" && e.Activity == "idle" }) {
		t.Fatalf("its turn did not end: %+v\n%s", o.listed(s.Address), o.systemServiceOutput())
	}
	short := strings.SplitN(s.Address, "/", 2)[1]
	if e := o.listed(s.Address); e.Kind != "background" || e.Turns != 0 || e.Title != short+" the build is red" {
		t.Errorf("%+v", e)
	}
	if left := o.spooled(); len(left) != 0 {
		t.Errorf("spooled: %v", left)
	}

	o.confirmAtTerminal("restart", "web", "--now")
	o.waitFolderOnline("web")
	if err := syscall.Kill(o.wardenPID(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	o.waitEntryOnline("online", isOnline)
	o.wantState(s, "active")
	if !runs(s.PID) {
		t.Fatal("its process ended with the service or the warden")
	}

	o.recordsLate()
	other := o.open("two", "web")
	if !within(onlinePatience, func() bool { e := o.listed(other.Address); return e.State == "active" && e.Activity == "idle" }) {
		t.Errorf("the turn of the one with a late record did not end: %+v\n%s", o.listed(other.Address), o.systemServiceOutput())
	}
	if e := o.listed(other.Address); e.Kind != "background" {
		t.Errorf("%+v", e)
	}
	if !within(commandTime, func() bool { return len(o.spooled()) == 0 }) {
		t.Errorf("spooled: %v", o.spooled())
	}
	fakeclaude.Steer(t, filepath.Join(o.sessions, "bg", s.ID[:8]), "archive", "")
	o.wantState(s, "archived")
	if runs(s.PID) || !runs(other.PID) {
		t.Error("the archived one still runs, or the other one does not")
	}
	o.stopSystemService()
	if !runs(other.PID) {
		t.Error("it ended with nestbox")
	}
}

// The warden is killed while claude --bg runs for it: the next one finds the session by
// what the command printed after that. Its folder's removal ends it. A kill before the
// command has begun is the unit tests' of the package launch.
func TestAWardenKilledWhileItOpensASessionIsFollowedByOneThatKnowsIt(t *testing.T) {
	scenario(t)
	o := openingHost(t)
	release := o.holdsCommand()
	o.request("one", "web")
	command := func() (pid int) {
		for _, r := range fakeclaude.Records(t, o.records) {
			if len(r.Args) > 0 && r.Args[0] == "--bg" {
				pid = r.PID
			}
		}
		return pid
	}
	if !within(onlinePatience, func() bool { return command() != 0 }) {
		t.Fatalf("claude --bg did not begin\n%s", o.systemServiceOutput())
	}
	warden := o.wardenPID()
	if err := syscall.Kill(warden, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !within(commandTime, func() bool { return !runs(warden) }) || !runs(command()) {
		t.Fatal("the warden goes on, or the command ended with it")
	}
	release()
	o.waitEntryOnline("online", isOnline)
	var pid int
	if !within(onlinePatience, func() bool {
		return strings.Contains(o.command("sessions", "--folder", "web", "--json", "-v").stdout, `"kind":"background"`)
	}) {
		t.Fatalf("the session is not known\n%s\n%s", o.command("sessions", "--all"), o.systemServiceOutput())
	}
	dirs, _ := filepath.Glob(filepath.Join(o.sessions, "bg", "*"))
	if len(dirs) != 1 {
		t.Fatalf("claude --bg opened %d sessions", len(dirs))
	}
	b, _ := os.ReadFile(filepath.Join(dirs[0], "pid"))
	_ = json.Unmarshal(b, &pid)
	if !runs(pid) {
		t.Fatalf("process %d does not run", pid)
	}
	o.confirmAtTerminal("remove", "web", "--now")
	if !within(onlinePatience, func() bool { return !runs(pid) }) {
		t.Errorf("it goes on without its folder\n%s", o.systemServiceOutput())
	}
	o.stopSystemService()
}

// A message that an item gives a new session has one opened for it, whose first turn is
// given the message by the program's own hook; the next one waits until that turn is over.
// Neither the service of the folder nor the warden has to go on for it, and an uninstall
// says that they end.
func TestEachMessageOpensASessionOfItsOwn(t *testing.T) {
	scenario(t)
	o := openingHost(t)
	o.confirmAtTerminal("settings", "set", "inbox.new_sessions", "1")
	o.confirmAtTerminal("settings", "set", "defaults.deliver", `[{way = "automatic", session = "web/new"}]`)
	ids := make([]string, 2)
	for i, body := range []string{"the build is red", "the docs are old"} {
		ids[i] = dropMessage(t, o.drop, map[string]any{"nestbox": true, "to": "web", "body": body})["id"].(string)
	}
	for _, id := range ids {
		if !within(2*onlinePatience, func() bool { return o.inboxState(id) == "read" }) {
			t.Fatalf("%s is %s\n%s\n%s", id, o.inboxState(id), o.command("inbox", "read", id), o.systemServiceOutput())
		}
	}
	var list struct {
		Rows []struct{ Address, Kind, Title, State string }
	}
	opened := func() (addresses []string) {
		out := o.command("sessions", "--folder", "web", "--json", "-v").stdout
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, r := range list.Rows {
			if r.Kind != "background" {
				continue
			}
			short := strings.SplitN(r.Address, "/", 2)[1]
			if r.State != "active" || !strings.HasPrefix(r.Title, short+" the ") {
				t.Errorf("%+v", r)
			}
			addresses = append(addresses, r.Address)
		}
		return addresses
	}
	if got := opened(); len(got) != 2 {
		t.Fatalf("sessions %q\n%s", got, o.systemServiceOutput())
	}
	if err := syscall.Kill(o.wardenPID(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	o.waitEntryOnline("online", isOnline)
	o.confirmAtTerminal("restart", "web", "--now")
	o.waitFolderOnline("web")
	if got := opened(); len(got) != 2 {
		t.Errorf("after the starts: sessions %q\n%s", got, o.systemServiceOutput())
	}
	dirs, _ := filepath.Glob(filepath.Join(o.sessions, "bg", "*"))
	if len(dirs) != 2 {
		t.Errorf("claude --bg ran %d times", len(dirs))
	}
	o.stopSystemService()
}
