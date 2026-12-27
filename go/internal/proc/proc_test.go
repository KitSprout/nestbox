package proc

import (
	"golang.org/x/sys/unix"

	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

func startSleeper(t *testing.T, dir string, attr *syscall.SysProcAttr) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	cmd.SysProcAttr = attr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestGetSelf(t *testing.T) {
	i, err := System().Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if i.PID != os.Getpid() || i.PPID != os.Getppid() || i.UID != os.Getuid() || i.PGID != syscall.Getpgrp() {
		t.Fatalf("got pid %d ppid %d uid %d pgid %d", i.PID, i.PPID, i.UID, i.PGID)
	}
	exe, _ := os.Executable()
	if realPath(t, i.Exe) != realPath(t, exe) {
		t.Errorf("Exe = %q, want %q", i.Exe, exe)
	}
	if len(i.Args) == 0 || i.ArgsErr != nil {
		t.Errorf("arguments %q not read: %v", i.Args, i.ArgsErr)
	}
	now := clock.Real().Now()
	if i.Start.IsZero() || i.Start.After(now) || now.Sub(i.Start) > time.Hour {
		t.Errorf("Start = %v", i.Start)
	}
}

// A process whose command line the system does not show is returned with
// ArgsErr set, not as a process that runs nothing: on macOS launchd (pid 1,
// root's), on Linux kthreadd (pid 2, no command line).
func TestGetMarksAnUnreadableCommandLine(t *testing.T) {
	pid := 1
	switch runtime.GOOS {
	case "darwin":
		if os.Geteuid() == 0 {
			t.Skip("root reads every command line")
		}
	case "linux":
		if b, err := os.ReadFile("/proc/2/cmdline"); err != nil || len(b) != 0 {
			t.Skip("no kernel thread with an empty command line here")
		}
		pid = 2
	}
	i, err := System().Get(pid)
	if err != nil {
		t.Fatalf("Get(%d): %v, want the process with its command line marked unknown", pid, err)
	}
	if i.PID != pid || i.UID != 0 {
		t.Fatalf("got pid %d uid %d, want pid %d of root", i.PID, i.UID, pid)
	}
	if i.ArgsErr == nil || i.Exe != "" || len(i.Args) != 0 {
		t.Fatalf("Exe %q Args %q ArgsErr %v, want empty with ArgsErr set", i.Exe, i.Args, i.ArgsErr)
	}
}

func TestGetOfAMissingProcess(t *testing.T) {
	if _, err := System().Get(999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err %v, want ErrNotFound", err)
	}
}

func TestListFindsThisProcess(t *testing.T) {
	all, err := System().List()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.PID == os.Getpid() && p.PPID == os.Getppid() {
			return
		}
	}
	t.Fatalf("this process is not among %d", len(all))
}

func TestAncestorsReachInit(t *testing.T) {
	a, err := Ancestors(System(), os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if len(a) == 0 || a[0].PID != os.Getppid() {
		t.Fatalf("first ancestor %+v, want the parent %d", a, os.Getppid())
	}
	if a[len(a)-1].PID != 1 {
		t.Fatalf("chain ends at %d, want 1", a[len(a)-1].PID)
	}
}

// table is a process table for tests of the functions over Proc.
type table map[int]Info

func (t table) Get(pid int) (Info, error) {
	if i, ok := t[pid]; ok {
		return i, nil
	}
	return Info{}, ErrNotFound
}
func (t table) List() ([]Info, error) {
	var out []Info
	for _, i := range t {
		out = append(out, Info{PID: i.PID, PPID: i.PPID, PGID: i.PGID, UID: i.UID, Start: i.Start})
	}
	return out, nil
}
func (t table) Signal(int, syscall.Signal) error    { return nil }
func (t table) KillGroup(int, syscall.Signal) error { return nil }

func TestAncestorsStopAtALoopAndAtAMissingParent(t *testing.T) {
	loop := table{10: {PID: 10, PPID: 11}, 11: {PID: 11, PPID: 10}}
	a, err := Ancestors(loop, 10)
	if err != nil || len(a) != 1 || a[0].PID != 11 {
		t.Fatalf("loop: %+v %v", a, err)
	}
	gap := table{10: {PID: 10, PPID: 11}, 11: {PID: 11, PPID: 12}}
	a, err = Ancestors(gap, 10)
	if !errors.Is(err, ErrNotFound) || len(a) != 1 {
		t.Fatalf("missing parent: %+v %v", a, err)
	}
}

func TestChildren(t *testing.T) {
	cmd := startSleeper(t, "", nil)
	kids, err := Children(System(), os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k.PID == cmd.Process.Pid {
			if len(k.Args) < 2 || k.Args[1] != "30" {
				t.Errorf("child args %q", k.Args)
			}
			return
		}
	}
	t.Fatalf("child %d not among %d children", cmd.Process.Pid, len(kids))
}

func TestAliveChecksTheStartTime(t *testing.T) {
	cmd := startSleeper(t, "", nil)
	p := System()
	i, err := p.Get(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if !Alive(p, i.PID, i.Start) {
		t.Fatal("a live process with its start time reported dead")
	}
	if Alive(p, i.PID, i.Start.Add(-time.Hour)) {
		t.Fatal("a pid with another start time reported alive (a reused pid would be killed)")
	}
	if Alive(p, 999999, i.Start) || Alive(p, 0, i.Start) {
		t.Fatal("a missing pid reported alive")
	}
}

func TestKillGroupEndsEveryProcessOfTheGroup(t *testing.T) {
	leader := startSleeper(t, "", NewGroup(nil))
	member := startSleeper(t, "", &syscall.SysProcAttr{Setpgid: true, Pgid: leader.Process.Pid})
	p := System()
	if i, _ := p.Get(member.Process.Pid); i.PGID != leader.Process.Pid {
		t.Fatalf("member's group %d, want %d", i.PGID, leader.Process.Pid)
	}
	if err := p.KillGroup(leader.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*exec.Cmd{leader, member} {
		st, _ := c.Process.Wait()
		if ws, ok := st.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGKILL {
			t.Errorf("pid %d ended with %v, want SIGKILL", c.Process.Pid, st)
		}
	}
	if err := p.KillGroup(leader.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatalf("a group already gone: %v", err)
	}
	if err := p.KillGroup(1, syscall.SIGTERM); err == nil {
		t.Fatal("signalling group 1 was allowed")
	}
}

func TestSignal(t *testing.T) {
	cmd := startSleeper(t, "", nil)
	if err := System().Signal(cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	st, _ := cmd.Process.Wait()
	if ws := st.Sys().(syscall.WaitStatus); ws.Signal() != syscall.SIGTERM {
		t.Fatalf("ended with %v", st)
	}
	if err := System().Signal(0, syscall.SIGTERM); err == nil {
		t.Fatal("signalling pid 0 was allowed")
	}
}

func TestIsClaude(t *testing.T) {
	cases := []struct {
		i    Info
		want bool
	}{
		{Info{Exe: "/Users/a/.local/share/claude/versions/2.1.323", Args: []string{"/Users/a/.local/share/claude/versions/2.1.323"}}, true},
		{Info{Exe: "/opt/homebrew/bin/claude", Args: []string{"claude", "rc"}}, true},
		{Info{Exe: "/Users/a/Library/Application Support/nestbox/versions/claude/2.1.327/claude"}, true},
		{Info{Exe: "/usr/local/bin/node", Args: []string{"node", "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js"}}, true},
		{Info{Exe: "/Users/a/.claude/remote/srv/abc/server"}, true},
		{Info{Exe: "/opt/homebrew/bin/node", Args: []string{"node", "/app/node_modules/@anthropic-ai/claude-agent-sdk/cli.js", "--output-format", "stream-json"}}, true},
		{Info{Exe: "/opt/homebrew/bin/node", Args: []string{"node", "--no-warnings", "/app/node_modules/@anthropic-ai/claude-agent-sdk/cli.js"}}, true},
		{Info{Exe: "/bin/sh", Args: []string{"sh", "-c", "echo claude"}}, false},
		{Info{Exe: "/bin/zsh", Args: []string{"-zsh"}}, false},
		{Info{Exe: "/Users/a/bin/claudette", Args: []string{"claudette"}}, false},
		{Info{}, false},
	}
	for _, c := range cases {
		if got := IsClaude(c.i); got != c.want {
			t.Errorf("IsClaude(%q %q) = %v, want %v", c.i.Exe, c.i.Args, got, c.want)
		}
	}
}

// An ancestor whose command line could not be read may be Claude Code unless
// it runs as another user.
func TestMayBeClaude(t *testing.T) {
	unreadable := errors.New("invalid argument")
	cases := []struct {
		name string
		i    Info
		want bool
	}{
		{"claude read", Info{UID: 501, Exe: "/opt/homebrew/bin/claude", Args: []string{"claude", "rc"}}, true},
		{"claude of another user read", Info{UID: 0, Exe: "/opt/homebrew/bin/claude", Args: []string{"claude"}}, true},
		{"shell read", Info{UID: 501, Exe: "/bin/zsh", Args: []string{"-zsh"}}, false},
		{"own user unreadable", Info{UID: 501, ArgsErr: unreadable}, true},
		{"user unknown, unreadable", Info{UID: -1, ArgsErr: unreadable}, true},
		{"root unreadable (launchd, login, sshd)", Info{UID: 0, ArgsErr: unreadable}, false},
		{"other user unreadable", Info{UID: 502, ArgsErr: unreadable}, false},
	}
	for _, c := range cases {
		if got := MayBeClaude(c.i, 501); got != c.want {
			t.Errorf("%s: MayBeClaude = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBackendID(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"claude", "--print", "--sdk-url", "https://x/cse_A1", "--session-id", "cse_A1"}, "cse_A1"},
		{[]string{"claude", "--session-id", "cse_fake0123abc_X", "--more"}, "cse_fake0123abc_X"},
		{[]string{"claude", "--session-id"}, ""},
		{[]string{"claude", "--session-id", "not an id"}, ""},
		{[]string{"claude", "--session-id=cse_A1"}, ""},
		{[]string{"claude", "remote-control", "--name", "m/f1"}, ""},
		{nil, ""},
	} {
		if got := BackendID(c.args); got != c.want {
			t.Errorf("ServiceID(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	if !ValidBackendID("cse_A1") || ValidBackendID("cse_") || ValidBackendID("x cse_A1") {
		t.Error("ValidServiceID")
	}
}

func TestSameStartAllowsTheSystemsOneSecondGrain(t *testing.T) {
	a := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if !SameStart(a, a.Add(900*time.Millisecond)) || SameStart(a, a.Add(time.Second)) {
		t.Fatal("SameStart")
	}
}

func TestPeerCredOfALocalSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbproc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		c, err := net.Dial("unix", sock)
		if err == nil {
			<-done
			c.Close()
		}
	}()
	conn, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	pid, uid, err := PeerCred(conn)
	close(done)
	if err != nil {
		t.Fatal(err)
	}
	if pid != os.Getpid() || uid != os.Getuid() {
		t.Fatalf("peer pid %d uid %d, want %d %d", pid, uid, os.Getpid(), os.Getuid())
	}
}

func TestCwd(t *testing.T) {
	dir := t.TempDir()
	cmd := startSleeper(t, dir, nil)
	got, err := Cwd(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if realPath(t, got) != realPath(t, dir) {
		t.Fatalf("Cwd = %q, want %q", got, dir)
	}
}

// A working folder is told by its name as it is, whatever that holds, also to a
// service that has no locale.
func TestCwdOfAnyName(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	for _, name := range []string{"a b", "Disk [1]", "caf\u00e9", "cafe\u0301", "\u6587", `back\slash`, `x\x41`, "^A", "two\nlines", "tab\t.", "\x7f", "-n", " end "} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := Cwd(startSleeper(t, dir, nil).Process.Pid)
		if want := realPath(t, dir); got != want || err != nil {
			t.Errorf("%q: %q, %v", name, strings.TrimPrefix(got, filepath.Dir(want)), err)
		}
	}
}

func TestIsTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r.Fd()) {
		t.Fatal("a pipe reported as a terminal")
	}
	master, slave, err := OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	if !IsTerminal(slave.Fd()) {
		t.Fatal("a pseudo-terminal reported as no terminal")
	}
}

func TestKeysModeHandsOverEachKeyAndRestores(t *testing.T) {
	master, slave, err := OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := KeysMode(r.Fd()); err == nil {
		t.Error("a pipe was put into keys mode")
	}
	before, _ := unix.IoctlGetTermios(int(slave.Fd()), getTermios)
	restore, err := KeysMode(slave.Fd())
	if err != nil {
		t.Fatal(err)
	}
	in, _ := unix.IoctlGetTermios(int(slave.Fd()), getTermios)
	if in.Lflag&(unix.ICANON|unix.ECHO|unix.ISIG) != 0 || in.Oflag != before.Oflag {
		t.Errorf("in keys mode: lflag %#x oflag %#x, before %#x", in.Lflag, in.Oflag, before.Oflag)
	}
	if _, err := master.Write([]byte("\x03")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8)
	if n, err := slave.Read(b); err != nil || string(b[:n]) != "\x03" {
		t.Errorf("Ctrl-C reads as %q %v", b[:n], err)
	}
	restore()
	if after, _ := unix.IoctlGetTermios(int(slave.Fd()), getTermios); *after != *before {
		t.Errorf("not restored: %+v, was %+v", after, before)
	}
}

func TestStartWithAPseudoTerminal(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", `test -t 0 && test -t 1 && echo "on a terminal $$"`)
	master, err := StartPTY(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	line, _ := bufio.NewReader(master).ReadString('\n')
	_ = cmd.Wait()
	if !strings.HasPrefix(line, "on a terminal") {
		t.Fatalf("output %q", line)
	}
}

func TestLoginShellEnvironment(t *testing.T) {
	t.Setenv("NESTBOX_TEST_MULTI", "line one\nline two")
	env, err := LoginShellEnv(context.Background(), "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range env {
		if !strings.Contains(e, "=") || strings.HasPrefix(e, "=") {
			t.Errorf("entry %q is not NAME=value", e)
		}
		found = found || e == "NESTBOX_TEST_MULTI=line one\nline two"
	}
	if !found {
		t.Fatalf("a value with a newline was not read whole from %d entries", len(env))
	}
}

// A program the shell's startup file leaves running holds the output open:
// the environment is given without waiting for that program's end.
func TestLoginShellEnvironmentDoesNotWaitForAProgramTheStartupLeavesRunning(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("(sleep 4; echo > \"$HOME/ended\") &\nexport NBPROBE=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	env, err := LoginShellEnv(context.Background(), "/bin/sh")
	if err != nil || !slices.Contains(env, "NBPROBE=1") {
		t.Fatalf("%d entries, %v", len(env), err)
	}
	if _, err := os.Stat(filepath.Join(home, "ended")); err == nil {
		t.Fatal("it waited for the program's end")
	}
}

func TestLoginShellFailures(t *testing.T) {
	if _, err := LoginShellEnv(context.Background(), ""); err == nil {
		t.Error("no shell accepted")
	}
	if _, err := LoginShellEnv(context.Background(), "/usr/bin/false"); err == nil {
		t.Error("a failing shell gave no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := LoginShellEnv(ctx, "/bin/sh"); err == nil {
		t.Error("an ended context gave no error")
	}
}

// A system's login message may name a file at the start of a line, as Ubuntu's
// does ("... please create the", then "<home>/.hushlogin file."): that is not
// where the name looked for is.
func TestTerminalLookPathPassesOverAPathTheLoginMessageNames(t *testing.T) {
	home := t.TempDir()
	profile := "echo 'To disable this message please create the'\necho \"$HOME/.hushlogin file.\"\n"
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if got, err := TerminalLookPath(context.Background(), "/bin/sh", env, "nbprobe"); got != "" || err == nil {
		t.Errorf("a name that is not on PATH: %q, %v", got, err)
	}
}

// The shell is started as a log-in starts it: its own startup file
// may put a folder on PATH that the given environment does not have.
func TestTerminalLookPathFindsANameTheShellsStartupPutsOnPath(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "tools")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "nbprobe")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "ENV=" + filepath.Join(home, ".shrc")}
	got, err := TerminalLookPath(context.Background(), "/bin/sh", env, "nbprobe")
	if got != "" || err == nil {
		t.Errorf("before the startup file: %q, %v", got, err)
	}
	// a login shell reads ~/.profile; an interactive one the file $ENV names
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte("echo said at login\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".shrc"), []byte(`PATH="$HOME/tools:$PATH"`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = TerminalLookPath(context.Background(), "/bin/sh", env, "nbprobe")
	if got != exe || err != nil {
		t.Errorf("after the startup file: %q, %v", got, err)
	}
	if _, err := TerminalLookPath(context.Background(), "", env, "nbprobe"); err == nil {
		t.Error("no shell accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TerminalLookPath(ctx, "/bin/sh", env, "nbprobe"); err == nil {
		t.Error("an ended context gave no error")
	}
}

func TestThisProcessesOwnProcessorTimeAndOpenFiles(t *testing.T) {
	if SelfCPU() <= 0 {
		t.Error("no processor time")
	}
	before, err := SelfFiles()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if after, err := SelfFiles(); err != nil || after != before+1 {
		t.Errorf("%d open files, then %d with one more (%v)", before, after, err)
	}
}

func TestAProcessThatEndedAndIsNotNotedSaysSo(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	_, _ = io.ReadAll(out) // ends as the process does
	for range 1000 {
		i, err := System().Get(cmd.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		if i.Ended {
			return
		}
		runtime.Gosched()
	}
	t.Error("the ended process is shown as running")
}
