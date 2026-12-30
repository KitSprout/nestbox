package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
	"nestbox/internal/store"
)

// plantNewerForm brings the running host's database to the next form, which
// only a newer program opens, as a newer version that ran on this host leaves
// it.
func plantNewerForm(t *testing.T, m *host) {
	t.Helper()
	b := m.p
	_, err := store.Convert(context.Background(), b.layout(m.home).DB(), store.Conversion{Reader: store.Form + 1, Version: "9.0.0",
		Modules: []store.Module{{Name: "future", Migrations: []decl.Migration{{Version: 1, SQL: "CREATE TABLE future_things (x INTEGER)"}}}},
		Step:    func(*sql.Tx, int) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
}

// killWarden ends the warden and waits for the keeper to start another.
func (m *host) killWarden() int {
	m.t.Helper()
	var warden int
	if !eventually(func() bool { warden = m.wardenPID(); return warden != 0 }) {
		m.t.Fatal("no warden")
	}
	if err := syscall.Kill(warden, syscall.SIGKILL); err != nil {
		m.t.Fatal(err)
	}
	var next int
	if !eventually(func() bool { next = m.wardenPID(); return next != 0 && next != warden }) {
		m.t.Fatalf("the warden was not started again\n%s", m.systemServiceOutput())
	}
	return next
}

// A version that wrote a newer database form ran here and was rolled back:
// the warden that starts on that database stays up and manages nothing, the
// services keep running, every command gives the versions and both ways out,
// the reason is logged once and no event is recorded. Once the user moves
// the database away, nestbox goes on with the newest copy it can read and
// records that it restored its state.
func TestAWardenOnADatabaseForANewerReaderKeepsServicesUpUntilTheDatabaseIsMovedAway(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	first := m.services(records)
	if len(first) != 1 {
		t.Fatalf("service runs %+v", first)
	}
	plantNewerForm(t, m)
	warden := m.killWarden()

	var r result
	if !eventually(func() bool {
		r = m.command("changes")
		return r.code != 0 && strings.Contains(r.stdout+r.stderr, "newer")
	}) {
		t.Fatalf("changes: %s\n%s", r, m.systemServiceOutput())
	}
	out := r.stdout + r.stderr
	for _, want := range []string{"written by nestbox 9.0.0", "nestbox install --version 9.0.0", m.data("state"), "move"} {
		if !strings.Contains(out, want) {
			t.Errorf("the answer does not name %q:\n%s", want, out)
		}
	}
	// The update looks for the newest release itself; a host that no install has set up it leaves alone.
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(releases.Info{Version: "0.0.1", MinimumCompatible: "0.0.1", ConvertsFrom: "0.0.1", Reads: map[string]int{"database": 1}}, []byte("a program"))
	own := m.cmdEnv
	sys := newSysManager(t, m) // which knows of no nestbox: the computer's own is not asked
	m.cmdEnv = append(slices.Clone(m.cmdEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo, "NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	text, code := m.onTerminal("update")
	m.cmdEnv = own
	r = result{stdout: text, code: code}
	if out := unwrapped(stripEscapes(text)); r.code != 1 || !strings.Contains(out, "nestbox was not updated: nestbox is not set up as a service on this host") ||
		!strings.Contains(out, "install --version 0.0.1'") {
		t.Errorf("the update: %s", r)
	}
	sys.mu.Lock()
	if len(sys.asked) == 0 {
		t.Error("the update did not ask the stand-in of the service manager")
	}
	sys.mu.Unlock()
	// No restart loop: the same warden still runs a while later.
	deadline := realClock.Now().Add(5 * time.Second)
	for realClock.Now().Before(deadline) {
		_ = clock.Sleep(context.Background(), realClock, poll)
	}
	if w := m.wardenPID(); w != warden {
		t.Fatalf("the warden changed from %d to %d", warden, w)
	}
	if runs := m.services(records); len(runs) != 1 || !alive(first[0].PID) {
		t.Fatalf("the service stopped or was restarted: %+v", runs)
	}
	if n := strings.Count(m.logLines(`"op":"core.start","msg":"the database was written for a newer`), "\n"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, m.logLines("database_newer"))
	}
	if n := countEventsInDB(t, m); n != 0 {
		t.Fatalf("%d events about the newer database", n)
	}

	// The way out: the database moved away.
	db := m.p.layout(m.home).DB()
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("the database is not at %s: %v", db, err)
	}
	for _, p := range []string{db, db + "-wal", db + "-shm"} {
		if err := os.Rename(p, p+".moved"); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if !eventually(func() bool { return len(m.recordedEvents("state_restored")) == 1 }) {
		t.Fatalf("no state_restored\n%s", m.systemServiceOutput())
	}
	if r := m.command("changes"); r.code != 0 {
		t.Fatalf("changes after the move: %s", r)
	}
	m.waitEntry("online after the move", isOnline)
	m.stopSystemService()
}

// The confirmed settings hold values another version of nestbox wrote and this
// one cannot use, then the database file is emptied: each time the warden that
// starts keeps every folder with the service it has, and tells what it found.
func TestAWardenOnFilesItCannotUseWholeKeepsEveryFoldersServiceAndSaysWhy(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	docs := filepath.Join(m.home, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", docs, "--name", "docs")
	m.waitFolderOnline("docs")
	before := m.services(records)
	kept := func(when string) {
		t.Helper()
		m.waitFolderOnline("docs")
		if now := m.services(records); len(now) != len(before) {
			t.Fatalf("%s: %d service runs, %d before", when, len(now), len(before))
		}
		for _, r := range before {
			if !alive(r.PID) {
				t.Fatalf("%s: the service of %s ended\n%s", when, r.Cwd, m.systemServiceOutput())
			}
		}
	}

	lay := m.p.layout(m.home)
	for _, p := range []string{lay.FolderSettings(), filepath.Join(lay.Confirmed(), filepath.Base(lay.FolderSettings()))} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(b, "peer_messages = \"as a newer version has it\"\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.killWarden()
	if !eventually(func() bool { return len(m.eventsListed("config_invalid", "events", "--json")) == 1 }) {
		t.Fatalf("no config_invalid\n%s", m.systemServiceOutput())
	}
	kept("with a value it cannot use")

	if err := os.Truncate(lay.DB(), 0); err != nil {
		t.Fatal(err)
	}
	m.killWarden()
	if !eventually(func() bool { return len(m.recordedEvents("state_restored")) == 1 }) {
		t.Fatalf("no state_restored\n%s", m.systemServiceOutput())
	}
	kept("with an empty database file")
	m.stopSystemService()
}

// A settings file as last confirmed cannot be used at all: the user is told,
// and once the file is put right and that is confirmed, the folder is served
// again under its name.
func TestAFolderComesBackOnceASettingsFileThatCouldNotBeUsedIsPutRight(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	docs := filepath.Join(m.home, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", docs, "--name", "docs")
	m.waitFolderOnline("docs")
	lay := m.p.layout(m.home)
	for _, p := range []string{lay.FolderSettings(), lay.HostSettings()} {
		name := filepath.Base(p)
		copied := filepath.Join(lay.Confirmed(), name)
		b, err := os.ReadFile(copied)
		if err != nil {
			t.Fatal(err)
		}
		newer := []byte(strings.Replace(string(b), "schema = 2", "schema = 3", 1))
		for _, f := range []string{p, copied} {
			if err := os.WriteFile(f, newer, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		m.killWarden()
		if !eventually(func() bool { return len(m.eventsListed("config_invalid", "events", "--json")) == 1 }) {
			t.Fatalf("%s: no config_invalid\n%s", name, m.systemServiceOutput())
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		var id string
		if !eventually(func() bool {
			var l struct {
				Changes []struct{ ID, State string } `json:"rows"`
			}
			r := m.command("changes", "--json")
			_ = json.Unmarshal([]byte(r.stdout), &l)
			for _, c := range l.Changes {
				if c.State == "pending" {
					id = c.ID
				}
			}
			return id != ""
		}) {
			t.Fatalf("%s: the file put right is not taken up: %s", name, m.command("changes", "--all"))
		}
		m.confirmAtTerminal("changes", "confirm", id)
		if !eventually(func() bool {
			for _, r := range m.services(records) {
				if strings.HasSuffix(r.Cwd, "/docs") && alive(r.PID) {
					return true
				}
			}
			return false
		}) {
			t.Fatalf("%s: the service of docs does not run again\n%s", name, m.systemServiceOutput())
		}
		m.waitFolderOnline("docs")
		if !eventually(func() bool { return len(m.eventsListed("config_invalid", "events", "--json")) == 0 }) {
			t.Fatalf("%s: config_invalid is still open: %s", name, m.command("events"))
		}
		if b, _ := os.ReadFile(lay.FolderSettings()); strings.Count(string(b), `"docs"`) != 1 {
			t.Fatalf("%s: the folder list\n%s", name, b)
		}
	}
	m.stopSystemService()
}

// countEventsInDB counts the events about the newer database, read with a
// reader that may open it.
func countEventsInDB(t *testing.T, m *host) int {
	t.Helper()
	db, err := store.OpenReadOnly(m.p.layout(m.home).DB(), store.Form+1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := 0
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM events WHERE code LIKE '%newer%' OR what LIKE '%newer%'`).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// With the entry online and a few commands run, no process of nestbox
// listens on a network port: the only listener is the warden's local socket.
func TestNestboxListensOnNoNetworkPort(t *testing.T) {
	scenario(t)
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		t.Skip("lsof is not on this host")
	}
	m, _ := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	for _, args := range [][]string{{"changes"}, {"status", "--json"}, {"events", "--all"}} {
		if r := m.command(args...); r.code != 0 {
			t.Fatalf("%v: %s", args, r)
		}
	}
	pids := []string{strconv.Itoa(m.systemServicePID()), strconv.Itoa(m.wardenPID())}
	out, err := exec.Command(lsof, "-nP", "-a", "-p", strings.Join(pids, ","), "-i").CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && len(out) == 0) {
		t.Fatalf("lsof: %v %s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "LISTEN") || strings.Contains(line, "UDP") {
			t.Errorf("a network listener: %s", line)
		}
	}
	sock := m.data("run", "warden.sock")
	st, err := os.Stat(sock)
	if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the local socket %s: %v %v", sock, st, err)
	}
	m.stopSystemService()
}

// A folder set to be left out of backups: a backup run copies the other
// folder's session records and none of its own.
func TestAnExcludedFolderIsLeftOutOfTheBackup(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	b := m.p
	m.startSystemService()
	m.waitStatus()
	l := b.layout(m.home)
	plant := func(short, id string) {
		dir := filepath.Join(m.home, short)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		// The folder is recorded by its real path (/tmp is a link on macOS).
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		m.confirmAtTerminal("add", dir, "--name", short)
		p := filepath.Join(l.ClaudeProjectDir(dir), id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plant("web", "w1")
	plant("secret", "s1")
	m.confirmAtTerminal("settings", "set", "folder.backup.exclude", "true", "--folder", "secret")
	d := m.withDestination(false)
	m.backupNow()
	s := m.waitBackup("ok")
	raw, err := os.ReadFile(filepath.Join(d, filepath.FromSlash(s.Last.RunDir), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || !strings.Contains(string(raw), "w1.jsonl") || strings.Contains(string(raw), "s1.jsonl") {
		t.Fatalf("manifest:\n%s", raw)
	}
	m.stopSystemService()
}
