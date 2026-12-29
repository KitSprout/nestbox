package online

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// table is the host's processes for a test: which ones there are, their working
// folders, and how often the list was read.
type table struct {
	*coretest.FakeProc
	cwd     map[int]string
	lists   int
	refuses error // of List
}

func (p *table) List() ([]proc.Info, error) {
	p.lists++
	if p.refuses != nil {
		return nil, p.refuses
	}
	return p.FakeProc.List()
}

func (p *table) Cwd(pid int) (string, error) {
	if d, ok := p.cwd[pid]; ok {
		return d, nil
	}
	return "", errors.New("not shown")
}

const testKeeper = 77

type beside struct {
	*fixture
	p      *table
	folder string
}

// newBeside is a host whose folder a is a real one; every folder's service runs.
func newBeside(t *testing.T) *beside {
	t.Helper()
	p := &table{FakeProc: coretest.NewFakeProc(), cwd: map[int]string{}}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "Web")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	w, n := &world{cwd: folder}, &netState{}
	m := New(WithProbe(n.probe), WithProcesses(Processes{Proc: p, Cwd: p.Cwd}))
	h := coretest.New(t, coretest.Options{Folders: []string{"a"}, KeeperPID: testKeeper}, w, onlyIn{"a", folder}, m)
	w.idle(core.EntryFolder, "a")
	h.Settle()
	return &beside{&fixture{t: t, h: h, w: w, net: n, m: m}, p, folder}
}

// onlyIn gives each other folder a place of its own, so that one server serves one.
type onlyIn struct{ folder, path string }

func (onlyIn) Name() string       { return "folders" }
func (onlyIn) Declare(*decl.Decl) {}
func (o onlyIn) Start(c core.Core) error {
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if folder != o.folder {
			d.Cwd = o.path + "-" + folder
		}
	}))
	return nil
}

// runs puts a process into the table that began before now.
func (b *beside) runs(pid, parent int, cwd string, before time.Duration, args ...string) proc.Info {
	i := proc.Info{PID: pid, PPID: parent, UID: os.Getuid(), Start: b.h.Clock.Now().Add(-before), Exe: "/opt/bin/claude", Args: append([]string{"claude"}, args...)}
	b.p.Add(i)
	if cwd != "" {
		b.p.cwd[pid] = cwd
	}
	return i
}

// marked is the field of folder a in the status.
func (b *beside) marked() *elsewhere {
	b.t.Helper()
	switch v := b.w.c.Status().Folders["a"]["served_elsewhere"].Value.(type) {
	case nil:
		return nil
	case elsewhere:
		return &v
	default:
		b.t.Fatalf("served_elsewhere is %T", v)
		return nil
	}
}

func (b *beside) want(what, by string, pid int) {
	b.t.Helper()
	switch e := b.marked(); {
	case by == "" && e != nil:
		b.t.Errorf("%s: marked %+v", what, *e)
	case by != "" && (e == nil || e.By != by || e.PID != pid):
		b.t.Errorf("%s: %+v, want %s %d", what, e, by, pid)
	}
}

func TestAServerThatNestboxDidNotStartMarksItsFolderWhileItRuns(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	pid := b.service("a").PID
	b.want("nothing beside", "", 0)

	b.runs(900, 1, "/", 5*time.Hour, "daemon", "run", "--origin", "service")
	began := b.runs(901, 900, b.folder, time.Hour, "remote-control", "--name", "box/web").Start
	b.h.Advance(coredecl.RecheckInterval)
	b.want("a service of Claude Code", byClaudeService, 901)
	if e := b.marked(); e != nil && !e.Since.Equal(began.UTC().Truncate(time.Second)) {
		t.Errorf("since %s, it began at %s", e.Since, began)
	}
	if b.service("a").PID != pid || len(b.sentFor(ipc.TypeStop, "a"))+len(b.sentFor(ipc.TypeRestart, "a")) != 0 || len(b.p.Signals()) != 0 {
		t.Error("something was stopped")
	}
	if e := b.w.c.Status().Folders[core.EntryFolder]["served_elsewhere"]; e.Value != nil {
		t.Errorf("the entry is marked: %+v", e)
	}
	for _, e := range b.h.Events(true) {
		if e.Folder == "a" {
			t.Errorf("an event: %+v", e)
		}
	}
	b.p.Remove(901)
	b.runs(903, 1, "/", 5*time.Hour)
	b.runs(904, 903, b.folder, time.Hour, "remote-control")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("started by a session", byHand, 904)
	b.p.Remove(904)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("it ended", "", 0)

	b.runs(902, 1, b.folder, time.Hour, "rc")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("by hand, under the command's other name", byHand, 902)
}

func TestALookIsTakenAtEachStartOfAService(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, b.folder, time.Hour, "remote-control")
	b.h.Keeper.Exit("a", 69)
	b.h.Settle()
	b.want("after a start", byHand, 900)
}

func TestNoServerOfNestboxIsTakenForAnother(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	service := []string{"remote-control", "--name", "box/a", "--settings"}
	b.runs(b.service("a").PID, 1, b.folder, time.Hour, "remote-control") // the one that is known, under any parent
	b.runs(900, testKeeper, b.folder, time.Hour, "remote-control")       // just started, or about to end: the keeper's child
	b.runs(901, 1, b.folder, time.Hour, append(service, b.h.Layout.ServiceSettings("folder", "a"))...)
	b.runs(902, 4000, b.folder, time.Hour, append(service, "/srv/other/run/services/folder/web/settings.json")...)
	b.runs(903, 4000, b.folder, time.Hour, append(service, "/srv/other/run/nests/web/settings.json")...)
	ended := b.runs(904, 1, b.folder, time.Hour, "remote-control")
	ended.Ended = true
	b.p.Add(ended)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("nestbox's own", "", 0)
	b.runs(905, 1, b.folder, time.Hour, append(service, "/home/sam/settings.json")...)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("another's settings file", byHand, 905)
}

// A second server that Claude Code refuses stays for 72 seconds and ends.
func TestAServerThatHasJustBegunMarksNothingYet(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, b.folder, 20*time.Second, "remote-control")
	b.h.Advance(coredecl.RecheckInterval) // 80 s at most
	b.want("a refused one", "", 0)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("one that stays", byHand, 900)
}

func TestARefusedServerIsNeverMarkedInItsSeventyTwoSeconds(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, b.folder, 0, "remote-control")
	for s := range 73 {
		b.m.lookElsewhere()
		b.h.Settle()
		b.want(fmt.Sprintf("after %d s", s), "", 0)
		b.h.Advance(time.Second)
	}
}

func TestALookAskedForDuringAnotherFollowsIt(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.p.lists = 0
	b.m.lookElsewhere()
	b.m.lookElsewhere()
	b.m.lookElsewhere()
	b.h.Settle()
	if b.p.lists != 2 {
		t.Errorf("the processes were read %d times, not once more after the first", b.p.lists)
	}
}

// The module as the program makes it reads the host's own processes.
func TestTheHostsOwnProcessesAreLookedAt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "remote-control"), []byte("read -r line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := &exec.Cmd{Path: "/bin/sh", Args: []string{"claude", "remote-control"}, Dir: dir}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	look := elsewhereInput{Runs: true, Now: clock.Real().Now().Add(time.Hour), After: ElsewhereAfter, Procs: New().procs,
		Parent: func(int) bool { return false }, Cwd: map[string]string{"a": dir}}.look
	// The command line of a program that has just begun cannot be read for a moment.
	found, err := look()
	for i := 0; i < 200 && err == nil && len(found) == 0; i++ {
		_ = clock.Sleep(t.Context(), clock.Real(), 10*time.Millisecond)
		found, err = look()
	}
	if err != nil || found["a"].PID != cmd.Process.Pid || found["a"].By != byHand {
		t.Errorf("found %+v, %v, want process %d", found, err, cmd.Process.Pid)
	}
}

func TestNoProcessIsLookedForWhileNoServiceRuns(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, b.folder, time.Hour, "remote-control")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("while it runs", byHand, 900)
	b.p.lists = 0
	hold := func() {
		for _, f := range []string{core.EntryFolder, "a"} {
			b.w.c.Services().Hold(ipc.Folder(f), "test")
			b.w.c.Servers().Stop(f)
		}
		b.h.Settle()
	}
	hold()
	b.h.Advance(5 * coredecl.RecheckInterval)
	b.want("the other goes on", byHand, 900)
	b.p.Remove(900)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("the other ended", "", 0)
	if b.p.lists != 0 {
		t.Errorf("the list of processes was read %d times while no service ran", b.p.lists)
	}
}

func TestWhatCannotBeReadOfAProcessNeitherMarksNorUnmarks(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, "", time.Hour, "remote-control")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("its folder is not shown", "", 0)
	b.p.cwd[900] = b.folder
	b.h.Advance(coredecl.RecheckInterval)
	b.want("its folder is shown", byHand, 900)
	delete(b.p.cwd, 900)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("no longer shown", byHand, 900)
	i, _ := b.p.Get(900)
	unread := i
	unread.Args, unread.ArgsErr = nil, errors.New("not shown")
	b.p.Add(unread)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("nor its command", byHand, 900)
	b.p.refuses = errors.New("no processes")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("nor the list", byHand, 900)
	b.p.refuses = nil

	i.Args = []string{"claude", "doctor"} // the same process runs something else
	b.p.Add(i)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("another command", "", 0)
	i.Args, b.p.cwd[900] = []string{"claude", "rc"}, b.folder
	b.p.Add(i)
	b.h.Advance(coredecl.RecheckInterval)
	b.want("a server again", byHand, 900)
	delete(b.p.cwd, 900)
	b.runs(900, 1, "", time.Minute*30, "remote-control") // the pid is another process's now
	b.h.Advance(coredecl.RecheckInterval)
	b.want("another process of that pid", "", 0)
	b.p.cwd[900] = b.folder + "-elsewhere"
	b.h.Advance(coredecl.RecheckInterval)
	b.want("in another folder", "", 0)
}

func TestAFolderReachedByAnotherPathIsTheSame(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(b.folder, link); err != nil {
		t.Fatal(err)
	}
	b.runs(900, 1, link, time.Hour, "remote-control")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("through a link", byHand, 900)
	b.p.cwd[900] = filepath.Join(filepath.Dir(b.folder), strings.ToLower(filepath.Base(b.folder)))
	b.h.Advance(coredecl.RecheckInterval)
	if _, err := os.Stat(b.p.cwd[900]); err == nil && runtime.GOOS == "darwin" {
		b.want("in other letters", byHand, 900)
	} else {
		b.want("another name", "", 0)
	}
}

func TestOfSeveralServersTheOldestIsNamedAndADisabledFolderHasNoMark(t *testing.T) {
	t.Parallel()
	b := newBeside(t)
	b.online("a")
	b.runs(900, 1, b.folder, time.Hour, "remote-control")
	b.runs(901, 1, b.folder, 2*time.Hour, "remote-control")
	b.h.Advance(coredecl.RecheckInterval)
	b.want("two of them", byHand, 901)
	b.h.SetEnabled("a", false)
	b.h.Settle()
	b.want("disabled", "", 0)
	b.h.Advance(2 * coredecl.RecheckInterval)
	b.want("and later", "", 0)
	b.h.SetEnabled("a", true)
	b.h.Advance(2 * coredecl.RecheckInterval)
	b.want("enabled again", byHand, 901)
}
