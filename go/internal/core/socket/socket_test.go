package socket

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

const data = "/data/nestbox"

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// keeper says of a pid whether it is the keeper's of the tree below.
func keeper(pid int) bool { return pid == 10 }

// A process tree: launchd (1) -> keeper (10) -> services 20 (entry) and 30
// (web) -> sessions 21 and 31 -> tool processes, hook shells, hooks.
func procs(uid int) map[int]proc.Info {
	nb := data + "/versions/nestbox/1.0.0/nestbox"
	claude := data + "/versions/claude/2.1.350/claude"
	return map[int]proc.Info{
		1:  {PID: 1, UID: 0, ArgsErr: errors.New("hidden")},
		10: {PID: 10, PPID: 1, UID: uid, Exe: data + "/bin/nestbox", Args: []string{"nestbox", "keeper"}},
		20: {PID: 20, PPID: 10, UID: uid, Exe: claude, Args: []string{"claude", "remote-control"}, Start: t0},
		21: {PID: 21, PPID: 20, UID: uid, Exe: claude, Args: []string{"claude", "--session-id", "cse_01ABCDEFGHJKMNPQRSTVWXYZ01"}},
		22: {PID: 22, PPID: 21, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}},
		23: {PID: 23, PPID: 21, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "nestbox hook Stop"}},
		24: {PID: 24, PPID: 23, UID: uid, Exe: nb, Args: []string{"nestbox", "hook", "Stop"}},
		25: {PID: 25, PPID: 21, UID: uid, Exe: "/bin/zsh", Args: []string{"zsh"}},
		26: {PID: 26, PPID: 25, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "set", "x", "y"}},
		30: {PID: 30, PPID: 10, UID: uid, Exe: claude, Args: []string{"claude", "remote-control"}, Start: t0},
		31: {PID: 31, PPID: 30, UID: uid, Exe: claude, Args: []string{"claude"}},
		32: {PID: 32, PPID: 31, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}},
		40: {PID: 40, PPID: 1, UID: 0, ArgsErr: errors.New("hidden")}, // sshd
		41: {PID: 41, PPID: 40, UID: uid, Exe: "/bin/zsh", Args: []string{"-zsh"}},
		42: {PID: 42, PPID: 41, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "set", "x", "y"}},
		50: {PID: 50, PPID: 1, UID: uid, ArgsErr: errors.New("gone")}, // unreadable, same user
		51: {PID: 51, PPID: 50, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "status"}},
		60: {PID: 60, PPID: 1, UID: uid, Exe: "/usr/bin/tmux", Args: []string{"tmux"}},
		61: {PID: 61, PPID: 60, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}}, // not under a service
		62: {PID: 62, PPID: 60, UID: uid, Exe: claude, Args: []string{"claude"}},     // opened by hand
		63: {PID: 63, PPID: 62, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "nestbox hook Stop"}},
		64: {PID: 64, PPID: 63, UID: uid, Exe: nb, Args: []string{"nestbox", "hook", "Stop"}},
		65: {PID: 65, PPID: 62, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}},
	}
}

func chain(m map[int]proc.Info, pid int) []proc.Info {
	var out []proc.Info
	for pid != 0 {
		p, ok := m[pid]
		if !ok {
			break
		}
		out = append(out, p)
		if pid == 1 {
			break
		}
		pid = p.PPID
	}
	return out
}

func held(pid int, start time.Time, run string) (string, bool) {
	switch pid {
	case 20:
		return "entry", true
	case 30:
		return "web", true
	}
	return "", false
}

func TestCallersAreClassifiedFromTheirAncestry(t *testing.T) {
	const uid = 501
	m := procs(uid)
	cases := []struct {
		pid     int
		class   decl.Class
		folder  string
		session string
		event   string
	}{
		{22, decl.ToolProcess, "entry", "cse_01ABCDEFGHJKMNPQRSTVWXYZ01", ""},
		{24, decl.Hook, "entry", "cse_01ABCDEFGHJKMNPQRSTVWXYZ01", "Stop"},
		{32, decl.ToolProcess, "web", "pid:31", ""},
		{26, decl.Other, "", "", ""},    // nestbox run by a session's shell
		{42, decl.Terminal, "", "", ""}, // a person over ssh: the root ancestors cannot be read
		{51, decl.Other, "", "", ""},    // an unreadable ancestor of the same user may be Claude Code
		{61, decl.Other, "", "", ""},    // nestbox mcp outside any service
	}
	for _, c := range cases {
		got := Classify(chain(m, c.pid), uid, data, held, keeper)
		if got.Class != c.class || got.Folder != c.folder || got.Session != c.session || got.Event != c.event {
			t.Errorf("pid %d: %+v", c.pid, got)
		}
	}
	if got := Classify(chain(m, 61), uid, data, held, keeper); got.Why == "" {
		t.Error("no reason for a nestbox mcp that was not taken for a tool process")
	}
	if got := Classify(chain(m, 22), uid, data, nil, keeper); got.Class == decl.ToolProcess {
		t.Error("with no service held nothing is a tool process")
	}
}

func TestACommandOfASessionNamesTheSessionAndIsNothingMore(t *testing.T) {
	const uid = 501
	m := procs(uid)
	m[33] = proc.Info{PID: 33, PPID: 31, UID: uid, Exe: "/bin/zsh", Args: []string{"zsh"}}
	m[34] = proc.Info{PID: 34, PPID: 33, UID: uid, Exe: "/c/claude", Args: []string{"claude", "-p", "install it"}} // a session's own claude
	m[35] = proc.Info{PID: 35, PPID: 34, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "install"}}
	m[66] = proc.Info{PID: 66, PPID: 62, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "install"}}
	for pid, want := range map[int][2]string{
		26: {"entry", "cse_01ABCDEFGHJKMNPQRSTVWXYZ01"}, 35: {"web", "pid:31"}, 66: {"", ""}, 42: {"", ""}, 24: {"", ""},
	} {
		got := Classify(chain(m, pid), uid, data, held, keeper)
		if got.RunFolder != want[0] || got.RunSession != want[1] {
			t.Errorf("pid %d: %+v", pid, got)
		}
		if hand := map[int]string{66: "pid:62"}[pid]; got.RunHand != hand || got.RunUnknown {
			t.Errorf("pid %d: the session opened by hand: %+v", pid, got)
		}
		if want[0] != "" && (got.Class != decl.Other || got.Folder != "" || got.Session != "" || got.Hand) {
			t.Errorf("pid %d is taken for more than a command: %+v", pid, got)
		}
	}
}

// Below a service that the warden does not know yet, a command's session is not taken
// for one opened by hand.
func TestACommandBelowAServiceNotKnownYetSaysSo(t *testing.T) {
	const uid = 501
	m := procs(uid)
	m[70] = proc.Info{PID: 70, PPID: 10, UID: uid, Exe: "/c/claude", Args: []string{"claude", "remote-control"}, Start: t0}
	m[71] = proc.Info{PID: 71, PPID: 70, UID: uid, Exe: "/c/claude", Args: []string{"claude", "--session-id", "cse_02"}}
	m[72] = proc.Info{PID: 72, PPID: 71, UID: uid, Exe: "/bin/zsh", Args: []string{"zsh"}}
	m[73] = proc.Info{PID: 73, PPID: 72, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "notes", "add"}}
	if got := Classify(chain(m, 73), uid, data, held, keeper); !got.RunUnknown || got.RunFolder != "" || got.Class != decl.Other {
		t.Errorf("%+v", got)
	}
}

// A command brings the folder its session runs in, as the tool process does. Until the
// keeper said which services it holds, no command's session is taken for one
// opened by hand either.
func TestACommandBeforeTheServicesAreKnownSaysSo(t *testing.T) {
	const uid = 501
	m := procs(uid)
	m[66] = proc.Info{PID: 66, PPID: 62, UID: uid, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "notes", "add"}}
	dir := t.TempDir()
	cwd := func(pid int) (string, error) {
		if pid != 62 {
			t.Errorf("the folder of %d was read", pid)
		}
		return dir, nil
	}
	for ready, in := range map[bool]string{true: dir, false: ""} {
		if got := Identify(table(m), 66, uid, data, nil, nil, func() bool { return ready }, cwd); got.RunHand != "pid:62" || got.RunUnknown == ready || got.Dir != in {
			t.Errorf("ready %v: %+v", ready, got)
		}
	}
	// Its folder that cannot be read is none, and the reason is kept.
	none := func(int) (string, error) { return "", errors.New("not permitted") }
	if got := Identify(table(m), 66, uid, data, nil, nil, nil, none); got.RunHand != "pid:62" || got.Dir != "" || !strings.Contains(got.Why, "not permitted") || got.Class != decl.Other {
		t.Errorf("not read: %+v", got)
	}
}

func TestAHookAndAToolProcessOfASessionOpenedByHandAreMarkedButNotTakenForAServicesOwn(t *testing.T) {
	const uid = 501
	m := procs(uid)
	got := Classify(chain(m, 64), uid, data, held, keeper)
	if got.Class != decl.Other || !got.Hand || got.Session != "pid:62" || got.Event != "Stop" || got.Folder != "" {
		t.Fatalf("hook: %+v", got)
	}
	if got := Classify(chain(m, 65), uid, data, held, keeper); !got.Hand || got.Class != decl.Other || got.Session != "pid:62" {
		t.Fatalf("tool process: %+v", got)
	}
	if got := Classify(chain(m, 24), uid, data, held, keeper); got.Hand {
		t.Fatalf("service hook: %+v", got)
	}
	if got := Classify(chain(m, 64), uid, data, nil, keeper); !got.Hand {
		t.Fatalf("no service held: %+v", got)
	}
	o := m[62]
	o.UID = 502
	m[62] = o
	if got := Classify(chain(m, 64), uid, data, held, keeper); got.Hand {
		t.Fatalf("another user's session: %+v", got)
	}
}

// A Claude Code that a hook of a session starts, with no shell between or with one, is a
// session of its own, whatever stands above it: neither the service's nor one that
// nestbox opened. What a session runs itself, a subagent's too, is below its own process.
func TestAClaudeCodeThatASessionsHookStartsIsASessionOfItsOwn(t *testing.T) {
	const uid = 501
	nb, claude := data+"/versions/nestbox/1.0.0/nestbox", data+"/versions/claude/2.1.350/claude"
	for name, outer := range map[string]int{"a service's session": 21, "one that nestbox opened": 82} {
		for _, shell := range []bool{false, true} {
			m := background(procs(uid), uid, 1)
			up := above{held: held, holder: keeper, opened: ours(m)}
			parent := outer
			if shell {
				m[90] = proc.Info{PID: 90, PPID: outer, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "claude -p x"}}
				parent = 90
			}
			m[91] = proc.Info{PID: 91, PPID: parent, UID: uid, Exe: claude, Args: []string{"claude", "-p", "x"}, Start: t0}
			m[92] = proc.Info{PID: 92, PPID: 91, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}}
			m[93] = proc.Info{PID: 93, PPID: 91, UID: uid, Exe: nb, Args: []string{"nestbox", "hook", "Stop"}}
			m[94] = proc.Info{PID: 94, PPID: 91, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "nestbox hook Stop"}}
			m[95] = proc.Info{PID: 95, PPID: 94, UID: uid, Exe: nb, Args: []string{"nestbox", "hook", "Stop"}}
			for _, pid := range []int{92, 93, 95} {
				got, by := classify(chain(m, pid), uid, data, up)
				if !got.Hand || got.Class != decl.Other || got.Folder != "" || got.Session != "pid:91" || got.Background || by.PID != 91 {
					t.Errorf("below %s, a shell between %v, pid %d: %+v", name, shell, pid, got)
				}
			}
		}
	}
}

// A service the keeper has just started, whose state the warden has not
// handled yet: a hook or a tool process under it is not placed, and is
// never taken for a session opened by hand.
func TestAHookUnderAServiceTheKeeperStartedButTheWardenDoesNotHoldYetIsAskedToComeBack(t *testing.T) {
	const uid = 501
	m := procs(uid)
	nb := data + "/versions/nestbox/1.0.0/nestbox"
	claude := data + "/versions/claude/2.1.350/claude"
	m[70] = proc.Info{PID: 70, PPID: 10, UID: uid, Exe: claude, Args: []string{"claude", "remote-control"}, Start: t0}
	m[71] = proc.Info{PID: 71, PPID: 70, UID: uid, Exe: claude, Args: []string{"claude", "--session-id", "cse_02"}}
	m[72] = proc.Info{PID: 72, PPID: 71, UID: uid, Exe: nb, Args: []string{"nestbox", "mcp"}}
	m[73] = proc.Info{PID: 73, PPID: 71, UID: uid, Exe: "/bin/sh", Args: []string{"/bin/sh", "-c", "x"}}
	m[74] = proc.Info{PID: 74, PPID: 73, UID: uid, Exe: nb, Args: []string{"nestbox", "hook", "SessionStart"}}
	for _, pid := range []int{74, 72} {
		got := Classify(chain(m, pid), uid, data, held, keeper)
		if got.Hand || got.Class != decl.Other || got.Why != WhyServicesUnknown || got.Folder != "" {
			t.Fatalf("pid %d: %+v", pid, got)
		}
	}
	// Without knowing the keeper the hook stays one opened by hand.
	if got := Classify(chain(m, 74), uid, data, held, nil); !got.Hand {
		t.Fatalf("keeper not known: %+v", got)
	}
	// A service of another user under the keeper's pid places nothing.
	s := m[70]
	s.UID = 502
	m[70] = s
	if got := Classify(chain(m, 74), uid, data, held, keeper); got.Why == WhyServicesUnknown {
		t.Fatalf("another user's service: %+v", got)
	}
}

func TestAnotherUsersProcessCannotPoseAsAToolProcess(t *testing.T) {
	m := procs(501)
	c := m[21]
	c.UID = 502
	m[21] = c
	if got := Classify(chain(m, 22), 501, data, held, keeper); got.Class == decl.ToolProcess {
		t.Fatalf("%+v", got)
	}
}

func TestTheSocketAnswersItsUserAndRefusesOthers(t *testing.T) {
	dir, err := os.MkdirTemp("", "nbsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "w.sock")
	var peerUID atomic.Int64
	peerUID.Store(501)
	s, err := Listen(path, Options{Proc: fakeProc(procs(501)), UID: 501, Data: data, Held: held,
		Peer: func(net.Conn) (int, int, error) { return 42, int(peerUID.Load()), nil }})
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v %v", fi.Mode(), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ctx, func(c Caller, req api.Request, reply func(api.Response)) {
			r, _ := api.Reply(map[string]string{"class": c.Class.String(), "op": req.Op})
			if req.Op == "everything" {
				r, _ = api.Reply(strings.Repeat("a", api.MaxMessage))
			}
			reply(r)
		})
	}()
	// An answer over the bound says so, and the connection serves on.
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for op, want := range map[string]bool{"everything": false, "status": true} {
		for range 2 {
			req, _ := api.NewRequest(op, "", nil)
			r, err := api.Call(conn, req)
			if err != nil || r.OK != want || !want && (r.Error.Code != api.CodeTooLarge || !strings.Contains(r.Error.Error(), "--since")) {
				t.Fatalf("%s: %+v %v", op, r.Error, err)
			}
		}
	}
	call := func() api.Response {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		req, _ := api.NewRequest("status", "", nil)
		r, err := api.Call(conn, req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var got map[string]string
	if err := call().DecodeData(&got); err != nil || got["class"] != "terminal" || got["op"] != "status" {
		t.Fatalf("got %v %v", got, err)
	}
	peerUID.Store(502)
	if r := call(); r.OK || r.Error.Code != api.CodeNotAllowed {
		t.Fatalf("another user: %+v", r)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type fakeProc map[int]proc.Info

func (f fakeProc) Get(pid int) (proc.Info, error) {
	p, ok := f[pid]
	if !ok {
		return proc.Info{}, proc.ErrNotFound
	}
	return p, nil
}
func (f fakeProc) List() ([]proc.Info, error)          { return nil, nil }
func (f fakeProc) Signal(int, syscall.Signal) error    { return nil }
func (f fakeProc) KillGroup(int, syscall.Signal) error { return nil }

// Each request is identified against the services the warden knows when it
// arrives, so a tool process that connected while the warden did not know its
// service yet is taken for one on its next request. Until then it is no
// terminal and no session: other, with the reason that the warden does
// not know its services yet.
func TestEachRequestIsIdentifiedAgainstTheServicesKnownThen(t *testing.T) {
	dir, err := os.MkdirTemp("", "nbsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "w.sock")
	var known atomic.Bool
	s, err := Listen(path, Options{Proc: fakeProc(procs(501)), UID: 501, Data: data,
		Held: func(pid int, start time.Time, run string) (string, bool) {
			if !known.Load() {
				return "", false
			}
			return held(pid, start, run)
		},
		Ready: known.Load,
		Peer:  func(net.Conn) (int, int, error) { return 32, 501, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Serve(ctx, func(c Caller, req api.Request, reply func(api.Response)) {
		r, _ := api.Reply(map[string]string{"class": c.Class.String(), "folder": c.Folder, "why": c.Why})
		reply(r)
	})
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ask := func() map[string]string {
		req, _ := api.NewRequest("tool_call", "", nil)
		r, err := api.Call(conn, req)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := r.DecodeData(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := ask(); got["class"] != "other" || got["why"] != WhyServicesUnknown {
		t.Fatalf("before the services are known: %v", got)
	}
	known.Store(true)
	if got := ask(); got["class"] != "tool" || got["folder"] != "web" {
		t.Fatalf("on the same connection once they are known: %v", got)
	}
}

// failingListener fails its first Accepts with err, then accepts.
type failingListener struct {
	net.Listener
	fails atomic.Int32
	err   error
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.fails.Add(-1) >= 0 {
		return nil, l.err
	}
	return l.Listener.Accept()
}

// An Accept that fails for another reason than the listener being closed
// (too many open files, say) does not end the socket: it is logged once per
// kind of failure and tried again after a short wait that doubles.
func TestAFailedAcceptIsRetried(t *testing.T) {
	dir, err := os.MkdirTemp("", "nbsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "w.sock")
	clk := clocktest.New(t0)
	sink := &logtest.Sink{}
	s, err := Listen(path, Options{Proc: fakeProc(procs(501)), UID: 501, Data: data, Held: held, Clock: clk,
		Log:  logx.New(sink, clk, nil, "warden"),
		Peer: func(net.Conn) (int, int, error) { return 42, 501, nil }})
	if err != nil {
		t.Fatal(err)
	}
	fl := &failingListener{Listener: s.ln, err: &net.OpError{Op: "accept", Net: "unix", Err: syscall.EMFILE}}
	fl.fails.Store(2)
	s.ln = fl
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ctx, func(c Caller, req api.Request, reply func(api.Response)) {
			r, _ := api.Reply(map[string]string{"class": c.Class.String()})
			reply(r)
		})
	}()
	clk.BlockUntil(1)
	clk.Advance(acceptRetryFirst)
	clk.BlockUntil(1)
	clk.Advance(2 * acceptRetryFirst)
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := api.NewRequest("status", "", nil)
	if r, err := api.Call(conn, req); err != nil || !r.OK {
		t.Fatalf("after the failed accepts: %+v %v", r, err)
	}
	conn.Close()
	if n := len(sink.Find("warden", "core.socket", "accept_failed", "")); n != 1 {
		t.Fatalf("%d records of the failed accepts, want 1:\n%+v", n, sink.Records())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// orderConn is a connection that holds one request to read and records
// whether it was read before anything was written.
type orderConn struct {
	net.Conn
	in            []byte
	read, written bool
	writeFirst    bool
}

func (c *orderConn) Read(p []byte) (int, error) {
	if len(c.in) == 0 {
		return 0, io.EOF
	}
	c.read = true
	n := copy(p, c.in)
	c.in = c.in[n:]
	return n, nil
}

func (c *orderConn) Write(p []byte) (int, error) {
	if !c.read && !c.written {
		c.writeFirst = true
	}
	c.written = true
	return len(p), nil
}

func (c *orderConn) Close() error { return nil }

// A caller of another user is refused only after its request was read: a
// refusal written and the connection closed before that would make the
// caller's own write fail, and the caller would never see the refusal.
func TestARefusalIsWrittenOnlyAfterTheRequestWasRead(t *testing.T) {
	var buf bytes.Buffer
	req, _ := api.NewRequest("status", "", nil)
	if err := api.WriteMessage(&buf, req); err != nil {
		t.Fatal(err)
	}
	s := &Server{o: Options{UID: 501, Peer: func(net.Conn) (int, int, error) { return 42, 502, nil }}}
	c := &orderConn{in: buf.Bytes()}
	s.serveConn(c, func(Caller, api.Request, func(api.Response)) { t.Fatal("another user's request was handled") })
	if !c.written || c.writeFirst {
		t.Fatalf("written %v, before the request was read %v", c.written, c.writeFirst)
	}
}

// placed is what Identify makes of the tool process 65, whose session 62 was
// opened by hand, with the processes m and the reading of folders cwd.
func placed(t *testing.T, m map[int]proc.Info, cwd func(pid int) (string, error)) Caller {
	t.Helper()
	return Identify(table(m), 65, 501, data, held, keeper, nil, cwd)
}

// table is a process table that is not the system's.
type table map[int]proc.Info

func (p table) Get(pid int) (proc.Info, error) {
	if i, ok := p[pid]; ok {
		return i, nil
	}
	return proc.Info{}, proc.ErrNotFound
}
func (table) List() ([]proc.Info, error)          { return nil, nil }
func (table) Signal(int, syscall.Signal) error    { return nil }
func (table) KillGroup(int, syscall.Signal) error { return nil }

func TestAToolProcessOfASessionOpenedByHandBringsTheFolderItsSessionRunsInAtEachRequest(t *testing.T) {
	m, dir := procs(501), t.TempDir()
	asked := 0
	cwd := func(pid int) (string, error) {
		if asked++; pid != 62 {
			t.Errorf("the folder of %d was read", pid)
		}
		return dir, nil
	}
	for range 2 { // it moves between two requests
		if c := placed(t, m, cwd); c.Dir != dir || !c.Hand || c.Session != "pid:62" || c.Why != whyNoService {
			t.Fatalf("%+v, want it in %s", c, dir)
		}
		dir = t.TempDir()
	}
	if asked != 2 {
		t.Errorf("the folder was read %d times", asked)
	}
	// Of a hook, a service's tool process and a command it is not asked.
	for _, pid := range []int{64, 22, 32, 66, 42} {
		if c := Identify(table(m), pid, 501, data, held, keeper, nil, cwd); c.Dir != "" {
			t.Errorf("pid %d: %+v", pid, c)
		}
	}
	// Nor while the services are not known: it may be one's.
	if c := Identify(table(m), 65, 501, data, held, keeper, func() bool { return false }, cwd); c.Dir != "" || c.Why != WhyServicesUnknown {
		t.Errorf("%+v", c)
	}
	if asked != 2 {
		t.Errorf("a folder nobody needs was read")
	}
}

// Under a supervisor or a terminal multiplexer the nearest Claude Code is the
// session; one that a service's session started is a session of its own.
func TestTheFolderOfASessionOpenedByHandIsThatOfTheNearestClaudeCode(t *testing.T) {
	m, dir := procs(501), t.TempDir()
	m[67] = proc.Info{PID: 67, PPID: 60, UID: 501, Exe: "/c/claude", Args: []string{"claude", "supervisor"}}
	s := m[62]
	for name, parent := range map[string]int{"a multiplexer": 60, "a supervisor": 67, "a shell of a service's session": 25} {
		s.PPID = parent
		m[62] = s
		c := placed(t, m, func(pid int) (string, error) {
			if pid != 62 {
				t.Errorf("under %s: the folder of %d was read", name, pid)
			}
			return dir, nil
		})
		if !c.Hand || c.Dir != dir || c.Session != "pid:62" || c.Class != decl.Other {
			t.Errorf("under %s: %+v", name, c)
		}
	}
}

func TestAFolderThatCannotBeReadIsNone(t *testing.T) {
	dir := t.TempDir()
	in := func(int) (string, error) { return dir, nil }
	other := func(change func(*proc.Info)) func(map[int]proc.Info) func(int) (string, error) {
		return func(m map[int]proc.Info) func(int) (string, error) {
			return func(int) (string, error) { // the process ends and its id is given again meanwhile
				i := m[62]
				change(&i)
				m[62] = i
				return dir, nil
			}
		}
	}
	for name, c := range map[string]struct {
		cwd func(map[int]proc.Info) func(int) (string, error)
		why string
	}{
		"not readable": {func(map[int]proc.Info) func(int) (string, error) {
			return func(int) (string, error) { return "", errors.New("permission denied") }
		}, "permission denied"},
		"deleted": {func(map[int]proc.Info) func(int) (string, error) {
			return func(int) (string, error) { return filepath.Join(dir, "gone"), nil }
		}, "no longer there"},
		"another start":     {other(func(i *proc.Info) { i.Start, i.Run = i.Start.Add(time.Hour), "" }), "has ended"},
		"another run":       {other(func(i *proc.Info) { i.Run = "boot:2" }), "has ended"},
		"ended, not reaped": {other(func(i *proc.Info) { i.Ended = true }), "has ended"},
		"gone when it is in": {func(m map[int]proc.Info) func(int) (string, error) {
			return func(int) (string, error) { delete(m, 62); return dir, nil }
		}, "has ended"},
	} {
		m := procs(501)
		s := m[62]
		s.Start, s.Run = t0, "boot:1"
		m[62] = s
		got := placed(t, m, c.cwd(m))
		if got.Dir != "" || !got.Hand || !strings.Contains(got.Why, c.why) {
			t.Errorf("%s: folder %q, why %q", name, got.Dir, got.Why)
		}
	}
	if c := placed(t, procs(501), in); c.Dir != dir {
		t.Errorf("readable: %+v", c)
	}
}

// A process of the system, as /proc and lsof give its folder.
func TestTheFolderOfARealProcessIsFollowed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, moved := filepath.Join(root, "a b"), filepath.Join(root, "c")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "read x")
	cmd.Dir = link
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer in.Close()
	sys := proc.System()
	i, err := sys.Get(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := folderOf(sys, i, proc.Cwd); got != dir || err != nil {
		t.Errorf("opened by a link: %q %v, want %q", got, err, dir)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if got, err := folderOf(sys, i, proc.Cwd); got != moved || err != nil {
		t.Errorf("after a move: %q %v, want %q", got, err, moved)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	if got, err := folderOf(sys, i, proc.Cwd); err == nil {
		t.Errorf("after it was deleted: %q", got)
	}
}

// Linux says so of an executable whose version was swept since: a session that
// the user opened long ago is known all the same.
func TestAToolProcessOfAVersionDeletedSinceIsKnown(t *testing.T) {
	m := procs(501)
	p := m[65]
	p.Exe += " (deleted)"
	m[65] = p
	if c := Classify(chain(m, 65), 501, data, held, keeper); !c.Hand || c.Session != "pid:62" {
		t.Fatalf("%+v", c)
	}
}

// A caller that goes before its answer comes takes its connection along, however long the
// answer is held back; one that comes afterwards is dropped, and nothing waits for it.
func TestTheConnectionOfACallerThatIsGoneIsClosed(t *testing.T) {
	dir, err := os.MkdirTemp("", "nbsock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "w.sock")
	s, err := Listen(path, Options{Proc: fakeProc(procs(501)), UID: 501, Data: data, Held: held, Ready: func() bool { return true },
		Peer: func(net.Conn) (int, int, error) { return 32, 501, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := make(chan func(api.Response), 8)
	go s.Serve(ctx, func(_ Caller, _ api.Request, reply func(api.Response)) { replies <- reply })
	var held []func(api.Response)
	for range 5 {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := api.NewRequest("wait", "", nil)
		if err := api.WriteMessage(conn, req); err != nil {
			t.Fatal(err)
		}
		held = append(held, <-replies)
		conn.Close()
	}
	clocktest.Until("the connections to be closed", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.open) == 0
	})
	for _, reply := range held {
		reply(api.Response{OK: true})
	}
	s.Written(ctx)
	if s.unwritten != 0 {
		t.Errorf("%d answers are waited for that nobody reads", s.unwritten)
	}
}
