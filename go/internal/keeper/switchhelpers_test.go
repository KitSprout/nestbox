package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// Another version's executable in these tests is a hard link to this test
// binary at versions/nestbox/<version>/nestbox, as for the wardens
// (placeWarden). Run as `nestbox switch <verb>` it is standIn, run as `nestbox
// keeper` the helper keeper of main_test.go (runPlaced).
func init() { _ = os.Setenv(driverEnv, driverEnvValue) }

// A variable of the test process, which the commands a keeper runs find in
// their environment: they get the keeper's own.
const (
	driverEnv      = "NESTBOX_HELPER_DRIVER_ENV"
	driverEnvValue = "the keeper's own"
)

// What a stand-in is told to do, in the file `switch-mode` beside it as
// "<verb> <mode> <text>"; without one it saves and converts as asked.
const (
	modeFail  = "fail"  // converts half, prints the text as its error output and exits 1
	modeHang  = "hang"  // converts half, then waits for its standard input to close
	modeKill  = "kill"  // converts half, then is ended by a signal
	modeLeave = "leave" // does its work, but leaves a process of its group running
	modeOpen  = "open"  // the same outside its group, with its output open
	modeGone  = "gone"  // does its work, then its own executable is no longer there
	modeBlock = "block" // does its work, then puts a folder in the place of the journal
)

// standInCall is what a stand-in notes of its run, one line each in
// callsFile.
type standInCall struct {
	Args             []string
	Version          string // of the executable, by its place
	Dir, Env         string
	PID, PGID        int
	StdinIsPipe      bool
	JournalStage     string
	WardenInTheState bool
}

func callsFile(l layout.Layout) string { return filepath.Join(l.Home, "switch-calls") }

func standInCalls(t *testing.T, l layout.Layout) []standInCall {
	t.Helper()
	b, err := os.ReadFile(callsFile(l))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var out []standInCall
	for line := range strings.Lines(string(b)) {
		var c standInCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func standIn() int {
	refuse := func(err error) int { fmt.Fprintln(os.Stderr, "stand-in:", err); return 2 }
	if len(os.Args) != 5 || os.Args[3] != "--journal" || !filepath.IsAbs(os.Args[4]) {
		return refuse(fmt.Errorf("arguments %q", os.Args[1:]))
	}
	verb, path := os.Args[2], os.Args[4]
	l := layout.Layout{Data: filepath.Dir(filepath.Dir(path)), Home: filepath.Dir(filepath.Dir(filepath.Dir(path)))}
	gone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(gone) }()
	release, err := switchlog.Lock(context.Background(), realClock, l)
	if err != nil {
		return refuse(err)
	}
	defer release()
	j, err := switchlog.Read(path)
	if err != nil || j == nil || j.Stage != verb {
		return refuse(fmt.Errorf("the journal is %+v, %v", j, err))
	}
	version := filepath.Base(filepath.Dir(os.Args[0]))
	st, _ := statefile.Load(l.KeeperFile())
	dir, _ := os.Getwd()
	stdin, _ := os.Stdin.Stat()
	call, _ := json.Marshal(standInCall{Args: os.Args[1:], Version: version, Dir: dir, Env: os.Getenv(driverEnv),
		PID: os.Getpid(), PGID: syscall.Getpgrp(), StdinIsPipe: stdin != nil && stdin.Mode()&fs.ModeNamedPipe != 0,
		JournalStage: j.Stage, WardenInTheState: st.Warden != nil})
	f, err := os.OpenFile(callsFile(l), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return refuse(err)
	}
	fmt.Fprintf(f, "%s\n", call)
	f.Close()

	mode, text := "", ""
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "switch-mode")); err == nil {
		if rest, ok := strings.CutPrefix(string(b), verb+" "); ok {
			mode, text, _ = strings.Cut(rest, " ")
		}
	}
	half := mode == modeFail || mode == modeHang || mode == modeKill
	if verb == "backup" {
		err = saveSet(l, j, !half)
	} else {
		err = convertData(l, version, !half)
	}
	if err != nil {
		return refuse(err)
	}
	fmt.Println("stand-in:", verb, "by", version)
	switch mode {
	case modeFail:
		fmt.Fprintf(os.Stderr, "the first line\n%s\n\n", text)
		return 1
	case modeKill:
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		<-gone
	case modeHang:
		_ = os.WriteFile(filepath.Join(l.Home, "hangs"), []byte(verb), 0o600)
		<-gone
		return 9
	case modeGone:
		if err := os.Rename(os.Args[0], os.Args[0]+".gone"); err != nil {
			return refuse(err)
		}
	case modeLeave, modeOpen:
		rest := exec.Command("/bin/sleep", "30")
		if mode == modeOpen {
			rest.Stdout, rest.Stderr, rest.SysProcAttr = os.Stdout, os.Stderr, &syscall.SysProcAttr{Setsid: true}
		}
		if err := rest.Start(); err != nil {
			return refuse(err)
		}
		_ = os.WriteFile(filepath.Join(l.Home, "left"), []byte(itoa(rest.Process.Pid)), 0o600)
	case modeBlock:
		_ = os.Remove(path)
		if err := os.MkdirAll(filepath.Join(path, "in the way"), 0o700); err != nil {
			return refuse(err)
		}
	}
	return 0
}

// The stored data of these tests: what the files hold before a switch.
var dataBefore = map[string]string{"state/nestbox.db": "old db", "config/host.toml": "old host"}

// saveSet makes the copy that the journal names; without whole it has no list.
func saveSet(l layout.Layout, j *switchlog.Journal, whole bool) error {
	dir := l.BackupSet(j.Set)
	list := &switchlog.List{ID: j.Set, Versions: switchlog.Versions{Nestbox: j.From}, Absent: []string{"config/rules.toml"}}
	for _, p := range []string{"state/nestbox.db", "config/host.toml"} {
		b, err := os.ReadFile(filepath.Join(l.Data, p))
		if err != nil {
			return err
		}
		if err := putFile(filepath.Join(dir, "files", p), string(b)); err != nil {
			return err
		}
		list.Files = append(list.Files, switchlog.File{Path: p, Stored: "files/" + p, Mode: "0600"})
	}
	if !whole {
		return nil
	}
	list.Schema = switchlog.ListSchema
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return putFile(filepath.Join(dir, "manifest.json"), string(b))
}

// convertData writes the version into the data; without whole only the first
// file is done.
func convertData(l layout.Layout, version string, whole bool) error {
	b, err := os.ReadFile(l.DB())
	if err != nil {
		return err
	}
	if err := putFile(l.DB(), string(b)+", "+version); err != nil || !whole {
		return err
	}
	if err := putFile(l.HostSettings(), "host of "+version); err != nil {
		return err
	}
	return putFile(l.RulesSettings(), "rules of "+version)
}

const (
	setName  = "set-20261118T080000Z-0.4.9"
	switchTo = "0.5.9"
)

// switchHost is a data location with data in it, bin/nestbox naming the version
// before (this test binary's own link), and the version switched to placed.
func switchHost(t *testing.T) layout.Layout {
	t.Helper()
	l := newLayout(t)
	for p, text := range dataBefore {
		if err := putFile(filepath.Join(l.Data, p), text); err != nil {
			t.Fatal(err)
		}
	}
	repoint(t, l.Bin(), selfLink(t))
	placeWarden(t, l, switchTo)
	return l
}

func wantData(t *testing.T, l layout.Layout, want map[string]string) {
	t.Helper()
	for _, p := range []string{"state/nestbox.db", "config/host.toml", "config/rules.toml"} {
		b, err := os.ReadFile(filepath.Join(l.Data, p))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if string(b) != want[p] {
			t.Errorf("%s holds %q, want %q", p, b, want[p])
		}
	}
}

func setThere(t *testing.T, l layout.Layout, name string, want bool) {
	t.Helper()
	if _, err := os.Stat(l.BackupSet(name)); (err == nil) != want {
		t.Errorf("the set %s: %v, want it there: %v", name, err, want)
	}
}

// tellStandIn says how the stand-in of version does its verb.
func tellStandIn(t *testing.T, l layout.Layout, version, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(l.NestboxDir(version), "switch-mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
}

// aSwitch is a journal handed on: a conversion begun by an update, with change
// applied.
func aSwitch(change func(*switchlog.Journal)) *switchlog.Journal {
	j := &switchlog.Journal{Schema: 1, ID: "sw-20261118T080000Z-" + switchTo, Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion,
		From: "0.4.9", To: switchTo, Stage: switchlog.StageBackup, OnFailure: switchlog.OnFailureReturn, Set: setName}
	if change != nil {
		change(j)
	}
	if j.Kind == switchlog.KindRolling {
		j.Set = ""
	}
	return j
}

// byInstall makes the switch that of an install.
func byInstall(j *switchlog.Journal) {
	j.Caller, j.OnFailure = switchlog.CallerInstall, switchlog.OnFailureReport
}

// goneDriver is a driver that no longer runs: this process's pid with the start
// of another one, as after a boot.
func goneDriver() *switchlog.Driver { return &switchlog.Driver{PID: os.Getpid(), Run: "another start"} }

// ownDriver is this process, as after the hand-over within one process.
func ownDriver() *switchlog.Driver { d := switchlog.Self(sysProcs); return &d }

func writeJournal(t *testing.T, l layout.Layout, j *switchlog.Journal) {
	t.Helper()
	putJSON(t, l.SwitchJournal(), j)
}

func readJournal(t *testing.T, l layout.Layout) *switchlog.Journal {
	t.Helper()
	j, err := switchlog.Read(l.SwitchJournal())
	if err != nil || j == nil {
		t.Fatalf("the journal: %+v, %v", j, err)
	}
	return j
}

// waitResult waits for the journal's result and checks it.
func (h *harness) waitResult(outcome, stage, code string) *switchlog.Journal {
	h.t.Helper()
	var j *switchlog.Journal
	eventually(h.t, "a result in the journal", func() bool {
		j, _ = switchlog.Read(h.layout.SwitchJournal())
		return j != nil && j.Result != nil
	})
	if r := j.Result; r.Outcome != outcome || r.Stage != stage || r.Code != code || j.Driver != nil {
		h.t.Fatalf("the switch ended %+v (driver %+v), want %s in %s with %q; log:\n%s", r, j.Driver, outcome, stage, code, h.logText())
	}
	return j
}

// execCall is a keeper that replaced itself, and what stood on the disk then.
type execCall struct {
	argv    []string
	journal *switchlog.Journal
	state   statefile.State
}

// switchKeeper starts an in-process keeper of version, whose executable is exe
// ("": the version before, which bin/nestbox names). Its execs arrive on the
// channel and count as done, after which the keeper's Run returns.
func switchKeeper(t *testing.T, l layout.Layout, version, exe string, tweak ...func(*Config)) (*harness, chan execCall) {
	t.Helper()
	execs := make(chan execCall, 4)
	h := startHarnessWith(t, l, func(c *Config) {
		c.Version = version
		if exe != "" {
			c.WardenExe = exe
		}
		c.Exec = func(argv0 string, argv, env []string) error {
			if argv0 != argv[0] || !slices.Equal(env, os.Environ()) {
				t.Errorf("exec of %s with the arguments %q, the keeper's environment: %v", argv0, argv, slices.Equal(env, os.Environ()))
			}
			j, _ := switchlog.Read(l.SwitchJournal())
			st, _ := statefile.Load(l.KeeperFile())
			execs <- execCall{argv, j, st}
			return nil
		}
		for _, f := range tweak {
			f(c)
		}
	})
	return h, execs
}

// nextKeeper is switchKeeper for the version switched to. It runs from the
// link all these tests share: the system checks each new path at its first
// start, which takes longer than most of these tests.
func nextKeeper(t *testing.T, l layout.Layout, tweak ...func(*Config)) (*harness, chan execCall) {
	t.Helper()
	return switchKeeper(t, l, switchTo, "", tweak...)
}

// waitExec waits until the keeper replaces itself by exe, and its Run has
// returned.
func (h *harness) waitExec(execs chan execCall, exe string) execCall {
	h.t.Helper()
	var c execCall
	select {
	case c = <-execs:
	case <-within(patience):
		h.t.Fatalf("the keeper did not replace itself; log:\n%s", h.logText())
	}
	if want := []string{exe, "keeper"}; !slices.Equal(c.argv, want) {
		h.t.Fatalf("the keeper replaced itself by %q, want %q", c.argv, want)
	}
	if err := h.runReturned(); err != nil {
		h.t.Fatalf("the keeper ended with %v", err)
	}
	h.stop() // another keeper may start on the same data now
	return c
}

// sendSwitch hands j on to the keeper, whose warden the test is.
func (h *harness) sendSwitch(j *switchlog.Journal) ipc.Message {
	h.t.Helper()
	writeJournal(h.t, h.layout, j)
	return h.request(ipc.Message{Type: ipc.TypeSwitch, ID: "sw", Journal: h.layout.SwitchJournal()})
}

func (h *harness) mustSwitch(j *switchlog.Journal) {
	h.t.Helper()
	if r := h.sendSwitch(j); r.Type != ipc.TypeAck || !r.OK {
		h.t.Fatalf("the switch was refused: %+v", r)
	}
}

// waitSwitchState waits for a switch_state of stage, with or without a result.
func (h *harness) waitSwitchState(stage string, ended bool) *ipc.SwitchState {
	h.t.Helper()
	m := h.waitFor("switch_state of "+stage, func(m ipc.Message) bool {
		return m.Type == ipc.TypeSwitchState && m.Switch.Stage == stage && (m.Switch.Result != nil) == ended
	})
	return m.Switch
}

// noWardenFor fails if a warden says hello within a short real time.
func (h *harness) noWarden(why string) {
	h.t.Helper()
	select {
	case m := <-h.hellos:
		h.t.Fatalf("%s: a warden was started (%+v); log:\n%s", why, m, h.logText())
	case <-within(20 * time.Millisecond):
	}
}

// wardenExes are the executables of the wardens started, in order.
func (h *harness) wardenExes() []string {
	var out []string
	for _, r := range h.findRecords("warden.start", nil) {
		if e := r.Attr("exe"); e != "" {
			out = append(out, e)
		}
	}
	return out
}

type record = logx.Record

// retry is the keeper's n-th wait before it tries something once more.
func (h *harness) retry(n int) time.Duration { return ipc.DefaultRestart().DelayFor(n) }

// waitRecords waits until the keeper has n records of op.
func (h *harness) waitRecords(op string, n int) {
	h.t.Helper()
	eventually(h.t, itoa(n)+" records of "+op, func() bool { return len(h.findRecords(op, nil)) >= n })
}

// waitStarts waits until n services were started, those that ended counted too, and each
// that runs has set its trap (waitTrap): for a test whose keeper tells no warden of them.
func (h *harness) waitStarts(n int) {
	h.t.Helper()
	h.waitRecords("service.start", n)
	for _, r := range h.findRecords("service.start", nil) {
		pid, err := strconv.Atoi(r.Attr("pid"))
		if err != nil {
			continue // it did not start
		}
		if i, err := sysProcs.Get(pid); err == nil {
			h.waitTrap(ipc.Message{Type: ipc.TypeServiceState, Proc: &ipc.ServiceProc{State: ipc.StateRunning,
				PID: pid, Start: i.Start, Run: i.Run, SpecID: r.Attr("spec_id"), Service: ipc.Folder(r.Folder)}})
		}
	}
}

// foundSwitch is what a keeper did with the switch it found at its start.
type foundSwitch struct {
	own   string // the keeper's executable
	usual bool   // it chose its warden as at any start
	good  string // the version of the known-good warden for it
	exec  *execCall
}

// findSwitch starts a keeper of version on l as far as it settles a switch,
// without its loop, in this goroutine (quietKeeper).
func findSwitch(t *testing.T, l layout.Layout, version string) foundSwitch {
	t.Helper()
	k, _ := quietKeeper(l)
	out := foundSwitch{own: k.cfg.WardenExe}
	k.cfg.Version = version
	k.cfg.Exec = func(_ string, argv, _ []string) error {
		j, _ := switchlog.Read(l.SwitchJournal())
		out.exec = &execCall{argv: argv, journal: j}
		return nil
	}
	defer k.stopHealthWatch()
	j, _ := switchlog.Read(l.SwitchJournal())
	k.open(j)
	k.settleSwitch()
	for k.sw.now != nil && k.leave == nil {
		select {
		case follow := <-k.sw.jobs:
			follow()
		case <-within(patience):
			t.Fatal("the switch was not settled")
		}
	}
	out.usual = k.usual && k.leave == nil
	_, out.good = k.knownGood()
	if k.leave != nil {
		if err := k.leave(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return out
}
