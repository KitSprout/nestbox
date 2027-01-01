package integration

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/app"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/folders"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// program is the nestbox the scenarios run against, built once by TestMain.
// Everything the scenarios do goes through a host, which uses only the
// program's commands, its processes and the files the program writes as
// outputs (the status file, the spool).
type program struct{ exe string }

// executable is the program to run, built once for the whole run.
func (b program) executable() string { return b.exe }

// env is the environment of every process of a host in home: the
// variables that place its data location there.
func (b program) env(home string) []string {
	// The probe of the backend answers at once in a test build: the
	// scenarios do not depend on the network. Nor does git: the release before has it
	// name the user, and without an address of theirs it asks for the computer's name.
	return []string{"HOME=" + home, "PATH=/usr/bin:/bin", "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"LANG=C", "NESTBOX_TEST_PROBE=ok", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
}

func (b program) layout(home string) layout.Layout {
	env := map[string]string{}
	for _, kv := range b.env(home) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	l, err := layout.New(platform(), home, func(k string) string { return env[k] })
	if err != nil {
		panic(err)
	}
	return l
}

// dataLocation is where the host in home keeps its data.
func (b program) dataLocation(home string) string { return b.layout(home).Data }

// systemServiceArgs start the program as the system service manager does.
func (b program) systemServiceArgs() []string { return []string{"keeper"} }

// isWarden says whether a child of the system service process is the warden.
func (b program) isWarden(args []string) bool { return len(args) == 2 && args[1] == "warden" }

// plantHost is the name of the host a planted event is of: the one the
// staged host's warden uses, from the hostname, as a newer version on it
// would have stored.
func plantHost() string {
	hostname, _ := os.Hostname()
	return folders.HostNameFrom(hostname)
}

// plantForeignEvent stores an open event of a code this build does not
// know, as a newer version would have, in the stopped host's data.
func (b program) plantForeignEvent(t *testing.T, home, code, what string) {
	t.Helper()
	db, err := store.Open(b.layout(home), store.Options{Reader: store.Form, Version: "planted"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := clock.Real().Now().UnixMilli()
	host := plantHost()
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO events (code, kind, host, folder, what, todo, state, dedupe_key,
			content_key, fields, started_at, updated_at) VALUES (?, 'action', ?, '', ?, 'Look at it.', 'open',
			?, '', '', ?, ?)`, code, host, what, `["`+code+`","`+host+`","",""]`, now, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// plantEvent stores an occurrence of one of this build's own event codes in
// the host's data, its text composed by the program from the fields as
// the module that owns the code composes it, and returns the event's id.
func (b program) plantEvent(t *testing.T, home, code string, o events.Occurrence) string {
	t.Helper()
	var c *events.Code
	var codes []decl.Code
	for _, d := range app.Declarations() {
		for _, dc := range d.Codes() {
			codes = append(codes, dc)
			if dc.Name() == code {
				c = dc.(*events.Code)
			}
		}
	}
	if c == nil {
		t.Fatalf("the program declares no event code %s", code)
	}
	db, err := store.Open(b.layout(home), store.Options{Reader: store.Form, Version: "planted"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := events.New(db, events.Options{Host: plantHost(), Codes: codes, Home: home})
	if err != nil {
		t.Fatal(err)
	}
	// The running warden may hold the database's write lock a moment; a
	// write that met it is tried again.
	var id int64
	if !eventually(func() bool {
		id, err = s.Emit(context.Background(), c, o)
		return err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY")
	}) || err != nil {
		t.Fatal(err)
	}
	return events.Name(id)
}

// historyRow is one row of the sessions history as plantHistory writes it.
type historyRow struct {
	at               time.Time
	session, address string
	folder, title    string
	turns            int
	used, window     int64
	responseAt       time.Time
	cacheTTL         time.Duration
}

// plantHistory writes rows of the sessions history into the host's data,
// as the warden's looks write them over an hour, without waiting for them.
func (b program) plantHistory(t *testing.T, home string, rows []historyRow) {
	t.Helper()
	db, err := store.Open(b.layout(home), store.Options{Reader: store.Form, Version: "planted"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	write := func() error {
		return db.Tx(context.Background(), func(tx *store.Tx) error {
			for _, r := range rows {
				if _, err := tx.Exec(`INSERT INTO sessions_history (at, session, address, folder, title, state, activity,
					turns, model, used, window, window_source, response_at, cache_ttl)
					VALUES (?, ?, ?, ?, ?, 'active', 'idle', ?, 'claude-sonnet-4-6', ?, ?, 'model', ?, ?)`,
					r.at.UnixMilli(), r.session, r.address, r.folder, r.title, r.turns, r.used, r.window,
					r.responseAt.UnixMilli(), int64(r.cacheTTL/time.Second)); err != nil {
					return err
				}
			}
			return nil
		})
	}
	// The running warden may hold the database's write lock a moment.
	if !eventually(func() bool {
		err = write()
		return err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY")
	}) || err != nil {
		t.Fatal(err)
	}
}

// plantVerifiedClaude records exe as the Claude Code install verified,
// in the stopped host's data, which a warden has opened once.
func (b program) plantVerifiedClaude(t *testing.T, home, exe string) {
	t.Helper()
	b.plantClaude(t, home, exe, activeClaude)
}

// plantClaude records exe as the verified Claude Code install of version.
func (b program) plantClaude(t *testing.T, home, exe, version string) {
	t.Helper()
	// Not by the store of this version, which refuses the data of an earlier one (tools/perf).
	db, err := sql.Open("sqlite", "file:"+b.layout(home).DB()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Install puts the verified version in the versions folder, where the
	// services run it from.
	placed := b.layout(home).ClaudeExe(version)
	// A wrapper, so the stand-in still finds its control file beside itself.
	content := []byte("#!/bin/sh\nexec '" + exe + "' \"$@\"\n")
	if err := os.MkdirAll(filepath.Dir(placed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(placed, content, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT OR REPLACE INTO setup_steps (name, value, at) VALUES ('claude:info', ?, 0)`,
		`{"version":"`+version+`","exe":"`+placed+`"}`)
	if err != nil {
		t.Fatal(err)
	}
}

// claudeControl is the control file's content that steers the stand-in
// as c describes.
func (b program) claudeControl(t *testing.T, c fakeclaude.Control) []byte {
	t.Helper()
	ctl, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return ctl
}

// claudeRecords lists the runs the stand-in recorded in dir, the oldest
// first; a process group is set on each.
func (b program) claudeRecords(t *testing.T, dir string) []fakeclaude.Record {
	return fakeclaude.Records(t, dir)
}

// keeperRunning says whether a status document shows the keeper running.
func (b program) keeperRunning(doc map[string]any) bool {
	return path(doc, "keeper", "state") == "running"
}

// Waits of the scenarios, on the real clock: processes start and end in
// their own time.
const (
	patience    = 60 * time.Second      // the longest a scenario waits for something that should happen (a loaded host starts processes slowly)
	poll        = 50 * time.Millisecond // how often it looks
	commandTime = 30 * time.Second      // the longest one command may run
)

var realClock = clock.Real()

// host is one installation in a temporary home, with the system service process
// the test started for it.
type host struct {
	t    *testing.T
	p    program
	home string
	// extraEnv is added to the system service's environment, after the stand-in
	// Claude Code release site, so a scenario's own site replaces it.
	extraEnv []string
	// siteEnv names the host's stand-in Claude Code release site, made at
	// the first start of its service.
	siteEnv []string
	// termDelay, when set, is the seconds a command on a terminal waits
	// before it asks (0.5 when empty).
	termDelay string
	// termTime, when set, is the longest a command on a terminal may run, and one
	// without where it is longer than commandTime; commandTime when not.
	termTime time.Duration
	// termEnv is added to the environment of a command on a terminal.
	termEnv []string
	// cmdEnv is added to the environment of every command.
	cmdEnv []string
	// termAnswer is what a command on a terminal is answered ("y" when
	// empty).
	termAnswer string
	// termDir is the folder a command on a terminal runs in; the home when
	// empty.
	termDir string
	// runScript, when set, is what a package's supervisor runs to start the system
	// service, in place of the program.
	runScript string
	// manager starts the system service again when it ends by itself; nil where
	// the scenario starts and stops it alone.
	manager *sysManager

	mu            sync.Mutex
	systemService *exec.Cmd
	exited        chan struct{} // closed when the system service process has exited
	exitErr       error
	pgids         []int // the process groups of every system service process started
}

// newHost makes a host in a new temporary home, the program placed
// where the system service starts it. Every process the host started is gone
// when the test ends: the test fails if one is left once the system service was
// stopped, and is ended by its process group in any case.
func newHost(t *testing.T, p program) *host {
	t.Helper()
	// Under /tmp, not the platform's temporary folder: the local socket's
	// path must stay short on macOS.
	home, err := os.MkdirTemp("/tmp", "nbi")
	if err != nil {
		t.Fatal(err)
	}
	m := &host{t: t, p: p, home: home}
	live.add(m)
	t.Cleanup(func() {
		m.cleanUp()
		live.remove(m)
		os.RemoveAll(home)
	})
	return m
}

// hosts are the hosts not yet cleaned up, so a run that is cut short
// (its time limit, a signal) can still end what they started.
type hosts struct {
	mu  sync.Mutex
	set map[*host]bool
}

var live = hosts{set: map[*host]bool{}}

func (l *hosts) add(m *host) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set[m] = true
}

func (l *hosts) remove(m *host) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.set, m)
}

// killAll ends every process of every host still live and removes the
// run's folders, without judging anything: the run is over.
func (l *hosts) killAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for m := range l.set {
		m.adopt()
		m.mu.Lock()
		pgids := slices.Clone(m.pgids)
		m.mu.Unlock()
		for _, g := range pgids {
			_ = syscall.Kill(-g, syscall.SIGKILL)
		}
		os.RemoveAll(m.home)
	}
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
}

// adopt adds the process group of every process that runs a file of the
// host's home or names one in its arguments. The keeper starts each
// service in a group of its own, and a service outlives a keeper that was
// killed, so the system service's group alone does not hold everything the host
// started.
func (m *host) adopt() {
	all, err := proc.System().List()
	if err != nil {
		return
	}
	own, _ := syscall.Getpgid(os.Getpid())
	prefix := m.home + string(filepath.Separator)
	for _, p := range all {
		if p.UID != os.Getuid() || p.PGID == own || p.PGID <= 1 {
			continue
		}
		info, err := proc.System().Get(p.PID)
		if err != nil {
			continue
		}
		ours := strings.HasPrefix(info.Exe, prefix)
		for _, a := range info.Args {
			ours = ours || strings.Contains(a, prefix)
		}
		if !ours {
			continue
		}
		m.mu.Lock()
		if !slices.Contains(m.pgids, p.PGID) {
			m.pgids = append(m.pgids, p.PGID)
		}
		m.mu.Unlock()
	}
}

// data is a path inside the data location.
func (m *host) data(elem ...string) string {
	return filepath.Join(append([]string{m.p.dataLocation(m.home)}, elem...)...)
}

// startService starts the program as the system service manager does: in a process
// group of its own, with the system service's arguments, and waits for nothing.
func (m *host) startSystemService() {
	m.t.Helper()
	out, err := os.OpenFile(filepath.Join(m.home, "service.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		m.t.Fatal(err)
	}
	// The scenario may have written the executable a moment ago, while
	// another scenario of this process started a process (on Linux, "text
	// file busy" for that moment).
	if m.siteEnv == nil {
		m.siteEnv = quietClaudeSite(m.t, activeClaude)
	}
	site := m.siteEnv
	var cmd *exec.Cmd
	err = proc.RetryBusy(context.Background(), realClock, func() error {
		cmd = exec.Command(cmp.Or(m.runScript, m.p.executable()), m.p.systemServiceArgs()...)
		cmd.Env = append(append(m.p.env(m.home), site...), m.extraEnv...)
		cmd.Dir = m.home
		cmd.Stdout, cmd.Stderr = out, out
		cmd.SysProcAttr = proc.NewGroup(nil)
		return cmd.Start()
	})
	if err != nil {
		out.Close()
		m.t.Fatal(err)
	}
	exited := make(chan struct{})
	m.mu.Lock()
	m.systemService, m.exited = cmd, exited
	m.pgids = append(m.pgids, cmd.Process.Pid)
	m.mu.Unlock()
	go func() {
		err := cmd.Wait()
		out.Close()
		m.mu.Lock()
		m.exitErr = err
		m.mu.Unlock()
		close(exited)
	}()
}

// systemServicePID is the system service process's pid.
func (m *host) systemServicePID() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.systemService.Process.Pid
}

// signalSystemService sends sig to the system service process and waits for it to exit,
// returning how it exited.
func (m *host) signalSystemService(sig syscall.Signal) error {
	m.t.Helper()
	m.mu.Lock()
	cmd, exited := m.systemService, m.exited
	m.mu.Unlock()
	if err := cmd.Process.Signal(sig); err != nil {
		m.t.Fatal(err)
	}
	select {
	case <-exited:
	case <-realClock.NewTimer(patience).C():
		m.t.Fatalf("the system service process did not exit within %s of %v", patience, sig)
	}
	return m.endedWith()
}

// endedWith is how the system service process exited last.
func (m *host) endedWith() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.exitErr
}

// stopSystemService stops the system service with SIGTERM, as launchd and systemd do,
// and fails the test unless it exits cleanly.
func (m *host) stopSystemService() {
	m.t.Helper()
	if err := m.signalSystemService(syscall.SIGTERM); err != nil {
		m.t.Fatalf("the system service process exited with %v; want a clean exit\n%s", err, m.systemServiceOutput())
	}
}

func (m *host) systemServiceOutput() string {
	b, _ := os.ReadFile(filepath.Join(m.home, "service.out"))
	return string(b)
}

// group lists the live processes of the system service's process groups.
func (m *host) group() []proc.Info {
	m.mu.Lock()
	pgids := slices.Clone(m.pgids)
	m.mu.Unlock()
	all, err := proc.System().List()
	if err != nil {
		m.t.Fatal(err)
	}
	var out []proc.Info
	for _, p := range all {
		if slices.Contains(pgids, p.PGID) && !zombie(p.PID) {
			out = append(out, p)
		}
	}
	return out
}

// zombie says whether pid has exited and waits to be reaped, as a process
// orphaned in a container whose first process reaps nothing does forever.
// Only Linux shows it here (in /proc); on macOS launchd reaps orphans.
func zombie(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')') // the command name may hold spaces and parentheses
	return i >= 0 && i+2 < len(b) && b[i+2] == 'Z'
}

// cleanUp ends whatever the host left running, by process group; a
// process left after the system service was stopped fails the test.
func (m *host) cleanUp() {
	m.adopt()
	m.mu.Lock()
	exited, pgids := m.exited, slices.Clone(m.pgids)
	m.mu.Unlock()
	stopped := exited != nil
	if stopped {
		select {
		case <-exited:
		default:
			stopped = false
		}
	}
	// A process that has just exited is listed until it is reaped.
	if stopped && !eventually(func() bool { return len(m.group()) == 0 }) {
		m.t.Errorf("processes left after the system service stopped:%s", m.left())
	}
	for _, g := range pgids {
		_ = syscall.Kill(-g, syscall.SIGKILL)
	}
	if exited != nil {
		select {
		case <-exited:
		case <-realClock.NewTimer(patience).C():
			m.t.Errorf("the system service process did not end")
		}
	}
	if !eventually(func() bool { return len(m.group()) == 0 }) {
		m.t.Errorf("processes still running at the end:%s", m.left())
	}
}

// left is what a failure says of processes that are left: each by its command, its parent,
// its group and its age, those of the host's that are in no group known, and the end of what
// the keeper wrote.
func (m *host) left() string {
	group := m.group()
	var b strings.Builder
	all, _ := proc.System().List()
	say := func(p proc.Info, what string) {
		info, err := proc.System().Get(p.PID)
		if err != nil {
			fmt.Fprintf(&b, "\n  %d %s: gone by now (%v)", p.PID, what, err)
			return
		}
		parent := "gone"
		if up, err := proc.System().Get(info.PPID); err == nil {
			parent = cut(commandOf(up), 120)
		}
		fmt.Fprintf(&b, "\n  %d %s, group %d, %s old: %s\n    its parent %d: %s", info.PID, what, info.PGID,
			realClock.Now().Sub(info.Start).Round(time.Millisecond), cut(commandOf(info), 400), info.PPID, parent)
	}
	for _, p := range group {
		say(p, "left")
	}
	in := func(pid int) bool { return slices.ContainsFunc(group, func(p proc.Info) bool { return p.PID == pid }) }
	for _, p := range all {
		if p.UID == os.Getuid() && !in(p.PID) && !zombie(p.PID) {
			if info, err := proc.System().Get(p.PID); err == nil && strings.Contains(commandOf(info), m.home+string(filepath.Separator)) {
				say(p, "in no group known")
			}
		}
	}
	m.mu.Lock()
	fmt.Fprintf(&b, "\n  the groups known: %v; now %s", m.pgids, realClock.Now().UTC().Format("15:04:05.000"))
	m.mu.Unlock()
	raw, _ := os.ReadFile(m.data("logs", "keeper.jsonl"))
	fmt.Fprintf(&b, "\nthe end of the keeper's log:\n%s\nand of its output:\n%s", lastLines(string(raw), 60), lastLines(m.systemServiceOutput(), 30))
	return b.String()
}

func commandOf(p proc.Info) string { return p.Exe + " | " + strings.Join(p.Args, " ") }

func cut(s string, most int) string {
	if len(s) > most {
		return s[:most] + "..."
	}
	return s
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// wardenPID is the pid of the warden the system service process runs, or 0.
func (m *host) wardenPID() int {
	kids, err := proc.Children(proc.System(), m.systemServicePID())
	if err != nil {
		return 0
	}
	for _, k := range kids {
		info, err := proc.System().Get(k.PID)
		if err == nil && m.p.isWarden(info.Args) {
			return k.PID
		}
	}
	return 0
}

// result is how one command ended.
type result struct {
	stdout, stderr string
	code           int
}

func (r result) String() string {
	return fmt.Sprintf("exit %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
}

// run runs the program with args and stdin, in the host's environment
// plus extra variables.
func (m *host) run(stdin string, extra []string, args ...string) result {
	m.t.Helper()
	limit := max(commandTime, m.termTime)
	ctx, cancel := clock.WithTimeout(context.Background(), realClock, limit)
	defer cancel()
	var out, errOut bytes.Buffer
	err := proc.RetryBusy(ctx, realClock, func() error {
		cmd := exec.CommandContext(ctx, m.p.executable(), args...)
		// a command that waits for a change being applied waits a twentieth of
		// its time, so a folder that never comes online costs seconds
		cmd.Env = append(append(append(m.p.env(m.home), "NESTBOX_TEST_APPLY_FOLLOW_SCALE=0.05"), m.cmdEnv...), extra...)
		cmd.Dir = m.home
		cmd.Stdin = strings.NewReader(stdin)
		out.Reset()
		errOut.Reset()
		cmd.Stdout, cmd.Stderr = &out, &errOut
		return cmd.Run()
	})
	r := result{stdout: out.String(), stderr: errOut.String()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		r.code = exit.ExitCode()
	default:
		m.t.Fatalf("nestbox %s: %v", strings.Join(args, " "), err)
	}
	if ctx.Err() != nil {
		m.t.Fatalf("nestbox %s did not end within %s", strings.Join(args, " "), limit)
	}
	return r
}

// command runs a terminal command.
func (m *host) command(args ...string) result {
	m.t.Helper()
	return m.run("", nil, args...)
}

// statusJSON runs nestbox status --json and decodes its output; ok is false
// when the command did not succeed.
func (m *host) statusJSON() (doc map[string]any, r result, ok bool) {
	m.t.Helper()
	r = m.command("status", "--json")
	if r.code != 0 {
		return nil, r, false
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		m.t.Fatalf("status --json is not JSON: %v\n%s", err, r)
	}
	asNow(doc)
	return doc, r, true
}

// answer is the warden's own answer to a request on its socket.
func (m *host) answer(req api.Request) api.Response {
	m.t.Helper()
	conn, err := api.Dial(context.Background(), m.p.layout(m.home).Socket())
	if err != nil {
		m.t.Fatal(err)
	}
	defer conn.Close()
	r, err := api.Call(conn, req)
	if err != nil {
		m.t.Fatal(err)
	}
	return r
}

// asNow gives a status document of the release before the names it has now, of
// what the scenarios read of it.
func asNow(doc map[string]any) {
	host, ok := doc["host"].(map[string]any)
	if !ok || doc["nestbox"] != nil {
		return
	}
	doc["nestbox"], doc["keeper"] = map[string]any{"version": host["nestbox_version"]}, host["keeper"]
	folders, _ := doc["folders"].([]any)
	for _, f := range folders {
		if f, ok := f.(map[string]any); ok {
			f["folder"] = f["short"]
		}
	}
}

// statusFile waits for run/status.json, the answer of status --json
// --verbose, and reads it.
func (m *host) statusFile() (doc map[string]any) {
	m.t.Helper()
	if !eventually(func() bool {
		b, err := os.ReadFile(m.data("run", "status.json"))
		return err == nil && json.Unmarshal(b, &doc) == nil
	}) {
		m.t.Fatal("no status file")
	}
	return doc
}

// waitStatus waits until status --json answers with the keeper running and
// returns its document.
func (m *host) waitStatus() map[string]any {
	m.t.Helper()
	var doc map[string]any
	var last result
	if !eventually(func() bool {
		d, r, ok := m.statusJSON()
		doc, last = d, r
		return ok && m.p.keeperRunning(d)
	}) {
		m.t.Fatalf("status never answered with the keeper running; last:\n%s\nservice output:\n%s", last,
			m.systemServiceOutput())
	}
	return doc
}

// spooled lists the hook signals waiting in the spool.
func (m *host) spooled() []string {
	ents, _ := os.ReadDir(m.data("run", "spool"))
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// toolSession runs the tool process with role (the service's NESTBOX_ROLE),
// sends it the handshake and then each request, and returns the answers by
// their ids.
func (m *host) toolSession(role string, requests ...string) map[float64]map[string]any {
	m.t.Helper()
	lines := []string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
	lines = append(lines, requests...)
	r := m.run(strings.Join(lines, "\n")+"\n", []string{"NESTBOX_ROLE=" + role}, "mcp")
	if r.code != 0 {
		m.t.Fatalf("the tool process failed:\n%s", r)
	}
	answers := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		var a map[string]any
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			m.t.Fatalf("the tool process wrote %q: %v", line, err)
		}
		if id, ok := a["id"].(float64); ok {
			answers[id] = a
		}
	}
	return answers
}

// eventually polls cond until it holds or patience runs out.
func eventually(cond func() bool) bool {
	deadline := realClock.Now().Add(patience)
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

// path reads a nested member of decoded JSON, nil when absent.
func path(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// processArgs are the arguments of the process pid, nil when it is gone.
func processArgs(pid int) []string {
	info, err := proc.System().Get(pid)
	if err != nil {
		return nil
	}
	return info.Args
}
