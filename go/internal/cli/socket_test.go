package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	switchfiles "nestbox/internal/switching"
	"nestbox/internal/textfmt"
)

// socketWarden runs a real warden on its socket, its loop in the background,
// and returns a client that reaches it the way the command does.
func socketWarden(t *testing.T) (console.Client, []*decl.Decl, *coretest.Harness) {
	t.Helper()
	h := coretest.New(t, coretest.Options{Socket: true, NoKeeper: true}, coretest.NewSample())
	h.Proc.Add(proc.Info{PID: os.Getpid(), PPID: 1, UID: os.Getuid(), Exe: "/usr/local/bin/nestbox",
		Args: []string{"nestbox", "changes"}})
	h.Proc.Add(proc.Info{PID: 1, UID: 0, ArgsErr: os.ErrPermission})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.W.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return NewClient(h.Layout), h.W.Declarations(), h
}

func TestACommandReachesTheWardenOverItsSocket(t *testing.T) {
	t.Parallel()
	c, decls, _ := socketWarden(t)
	res := runWith(t, c, decls, false, nil, nil, "changes")
	if res.code != 0 || res.err != "No pending changes.\n" {
		t.Errorf("%+v", res)
	}
	res = runWith(t, c, decls, false, nil, nil, "changes", "show", "chg-NONE")
	if res.code != api.ExitError {
		t.Errorf("exit %d", res.code)
	}
	contains(t, "message", res.err, "no change chg-NONE; run 'nestbox changes --all' to list changes")
	// The same command, asking for a change with no real terminal: refused for its caller.
	res = runWith(t, c, decls, false, nil, nil, "sample", "set", "a", "b")
	if res.code != api.ExitNotAllowed {
		t.Errorf("exit %d: %s", res.code, res.err)
	}
}

func TestWithNoWardenTheUserIsToldWhatIsMissing(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	res := runWith(t, NewClient(lay), nil, false, nil, nil, "changes")
	if res.code != api.ExitUsage {
		t.Errorf("no commands declared: exit %d", res.code)
	}
	d := coreLikeDecls()
	// No data location at all: not installed.
	res = runWith(t, NewClient(lay), d, false, nil, nil, "changes")
	if res.code != api.ExitWardenDown {
		t.Errorf("exit %d, want 4", res.code)
	}
	contains(t, "message", res.err, "nestbox is not installed on this host", "nestbox install")
	// A data location with no socket: installed, the warden is not running.
	if err := os.MkdirAll(lay.Data, 0o700); err != nil {
		t.Fatal(err)
	}
	res = runWith(t, NewClient(lay), d, false, nil, nil, "changes")
	if res.code != api.ExitWardenDown {
		t.Errorf("exit %d, want 4", res.code)
	}
	// What happened and what to do, with the log's path as a person writes
	// it; nothing more.
	keeperLog := textfmt.HomePath(lay.KeeperLog(), lay.Home)
	if !strings.HasPrefix(keeperLog, "~/") {
		t.Fatalf("the test's layout has its data outside its home: %s", lay.KeeperLog())
	}
	contains(t, "message", res.err, "error: the nestbox warden is not running; try again in a minute; if it is still not running, see "+keeperLog+"\n")
	lacks(t, "message", res.err, "not installed", "by itself", lay.KeeperLog())
	res = runWith(t, NewClient(lay), d, false, nil, nil, "changes", "--json")
	contains(t, "JSON", res.out, `"code":"warden_down"`, `"exit":4`)
}

func TestASocketOfAnotherUserIsExitThree(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads any socket")
	}
	lay := coretest.TempLayout(t)
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(lay.Socket()), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(lay.Socket()), 0o700) })
	res := runWith(t, NewClient(lay), coreLikeDecls(), false, nil, nil, "changes")
	if res.code != api.ExitNotAllowed {
		t.Errorf("exit %d, want 3: %s", res.code, res.err)
	}
	contains(t, "message", res.err, "another user")
}

// TestAYesTypedAtAPseudoTerminalConfirmsTheChange runs the whole command on
// a pseudo-terminal: the real-terminal rule holds it, the person's typing is
// the line the question reads.
func TestAYesTypedAtAPseudoTerminalConfirmsTheChange(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	master, slave, err := proc.OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	// The person: reads the screen, answers yes, and reads on to the end, since
	// closing a terminal waits for what nobody has read yet.
	go func() {
		var seen strings.Builder
		buf := make([]byte, 512)
		for answered := false; ; {
			n, err := master.Read(buf)
			if err != nil {
				return
			}
			seen.Write(buf[:n])
			if !answered && promptCode.MatchString(seen.String()) {
				master.Write([]byte("y\n"))
				answered = true
			}
		}
	}()
	env := console.Env{Decls: w.h.W.Declarations(), Client: w, Stdin: slave, Stdout: slave, Stderr: slave,
		Terminal: proc.IsTerminal(slave.Fd()), Zone: time.UTC}
	if !env.Terminal {
		t.Fatal("the pseudo-terminal is not seen as a terminal")
	}
	if code := Run(env, []string{"sample", "set", "web", "one"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if w.sample.Values()["web"] != "one" {
		t.Errorf("not applied: %v", w.sample.Values())
	}
	if !w.calls[0].TTY {
		t.Error("the request did not say it came from a terminal")
	}
}

// silentWarden listens on the socket of lay, accepts every connection and
// never answers.
func silentWarden(t *testing.T, lay layout.Layout) (accepted chan struct{}) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	accepted = make(chan struct{}, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			accepted <- struct{}{}
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	return accepted
}

func callAfterSilence(t *testing.T, op string, wait time.Duration) (api.Response, error) {
	t.Helper()
	return callSilent(t, coretest.TempLayout(t), op, wait)
}

// callSilent is callAfterSilence on the data location of lay.
func callSilent(t *testing.T, lay layout.Layout, op string, wait time.Duration) (api.Response, error) {
	t.Helper()
	accepted := silentWarden(t, lay)
	clk := clocktest.New(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	c := socketClient{lay: lay, clk: clk}
	req, err := api.NewRequest(op, "cid", nil)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		resp api.Response
		err  error
	}
	done := make(chan result, 1)
	go func() { r, e := c.Call(req); done <- result{r, e} }()
	<-accepted
	// the connect's own timer is gone once the connection is made; the
	// answer's timer is the one left
	for clk.Waiters() != 1 {
		runtime.Gosched()
	}
	select {
	case r := <-done:
		t.Fatalf("returned before the wait ended: %+v", r)
	default:
	}
	clk.Advance(wait)
	r := <-done
	return r.resp, r.err
}

func TestACommandDoesNotWaitForEverForAWardenThatNeverAnswers(t *testing.T) {
	t.Parallel()
	_, err := callAfterSilence(t, "status", answerTimeout)
	var e *api.Error
	if !errors.As(err, &e) || e.Exit != api.ExitWardenDown {
		t.Fatalf("error %v, want the warden-down exit", err)
	}
	if !strings.Contains(e.Message, "did not answer within 30s") || !strings.HasPrefix(e.Where, "See ~/") {
		t.Errorf("message %q, where %q", e.Message, e.Where)
	}
}

func TestAConfirmationWaitsLongerAndEndsAsAnUnknownResult(t *testing.T) {
	t.Parallel()
	_, err := callAfterSilence(t, opConfirm, confirmAnswerTimeout)
	var e *api.Error
	if err == nil || errors.As(err, &e) {
		t.Fatalf("error %v, want a plain error that the confirm flow follows by reading the state", err)
	}
}

// leavingWarden listens on the socket of lay, takes each request and goes
// away without an answer.
func leavingWarden(t *testing.T, lay layout.Layout) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var buf [4096]byte
			_, _ = conn.Read(buf[:]) // takes the request, then goes away
			conn.Close()
		}
	}()
}

func TestAWardenThatGoesAwayWhileAnsweringIsTheWardenNotRunningWithWhatToDo(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	leavingWarden(t, lay)
	res := runWith(t, NewClient(lay), coreLikeDecls(), false, nil, nil, "changes")
	if res.code != api.ExitWardenDown {
		t.Errorf("exit %d, want 4: %s", res.code, res.err)
	}
	contains(t, "message", res.err, "error: the nestbox warden stopped while it was answering", "again")
	lacks(t, "message", res.err, "EOF")
	res = runWith(t, NewClient(lay), coreLikeDecls(), false, nil, nil, "changes", "--json")
	contains(t, "JSON", res.out, `"code":"warden_down"`, `"exit":4`)
}

// writeJournal leaves a journal of a switch to 0.5.0 at the stage convert in
// lay, changed by change.
func writeJournal(t *testing.T, lay layout.Layout, change func(*switchfiles.Journal)) {
	t.Helper()
	at := time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)
	j := &switchfiles.Journal{ID: switchfiles.NewID(at, "0.5.0"), Caller: switchfiles.CallerUpdate,
		Kind: switchfiles.KindConversion, From: "0.4.1", To: "0.5.0"}
	j.Begin(switchfiles.StageConvert, at)
	if change != nil {
		change(j)
	}
	if err := os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchfiles.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
}

func TestWhileNestboxUpdatesACommandSaysSoInPlaceOfTheMissingWarden(t *testing.T) {
	t.Parallel()
	const updating = "nestbox is updating to 0.5.0 (convert)"
	// Each way a command finds no warden, with the text it has of its own.
	places := []struct {
		name, own string
		call      func(*testing.T, layout.Layout) error
	}{
		{"not running", "The nestbox warden is not running.", func(t *testing.T, lay layout.Layout) error {
			if err := os.MkdirAll(lay.Data, 0o700); err != nil {
				t.Fatal(err)
			}
			req, err := api.NewRequest("status", "cid", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = NewClient(lay).Call(req)
			return err
		}},
		{"does not answer", "The nestbox warden accepted the request but did not answer within 30s.",
			func(t *testing.T, lay layout.Layout) error {
				_, err := callSilent(t, lay, "status", answerTimeout)
				return err
			}},
		{"stopped while answering", "The nestbox warden stopped while it was answering; it is probably restarting.",
			func(t *testing.T, lay layout.Layout) error {
				leavingWarden(t, lay)
				req, err := api.NewRequest("status", "cid", nil)
				if err != nil {
					t.Fatal(err)
				}
				_, err = NewClient(lay).Call(req)
				return err
			}},
	}
	places = append(places, struct {
		name, own string
		call      func(*testing.T, layout.Layout) error
	}{"cannot be reached", "The nestbox warden cannot be reached: too many open files.", func(_ *testing.T, lay layout.Layout) error {
		return socketClient{lay: lay, clk: clock.Real()}.dialError(errors.New("too many open files"))
	}})
	journals := []struct {
		name  string
		write func(*testing.T, layout.Layout)
		says  string // "" for no word of a switch
	}{
		{"none", func(*testing.T, layout.Layout) {}, ""},
		{"a conversion under way", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) { j.Driver = &switchfiles.Driver{PID: os.Getpid()} })
		}, updating + "."},
		{"a conversion that nothing drives", func(t *testing.T, lay layout.Layout) { writeJournal(t, lay, nil) },
			updating + ", and nothing drives it: run 'nestbox install' to settle it."},
		{"one at its check", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) {
				j.Stage, j.Driver = switchfiles.StageCheck, &switchfiles.Driver{PID: os.Getpid()}
			})
		}, "nestbox is updating to 0.5.0 (check)."},
		{"one left at its check", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) {
				j.Stage, j.Driver = switchfiles.StageCheck, &switchfiles.Driver{PID: -1}
			})
		}, ""},
		{"one at its check without a driver", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) { j.Stage = switchfiles.StageCheck })
		}, ""},
		{"one with a result", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) {
				j.End(switchfiles.OutcomeReturned, switchfiles.CodeConvertFailed, "", time.Date(2027, 3, 2, 14, 11, 0, 0, time.UTC))
			})
		}, ""},
		{"one of Claude Code alone", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, func(j *switchfiles.Journal) { j.Kind = switchfiles.KindClaude })
		}, ""},
		{"one that cannot be read", func(t *testing.T, lay layout.Layout) {
			writeJournal(t, lay, nil)
			if err := os.WriteFile(lay.SwitchJournal(), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, ""},
	}
	for _, p := range places {
		for _, j := range journals {
			t.Run(p.name+"/"+j.name, func(t *testing.T) {
				lay := coretest.TempLayout(t)
				j.write(t, lay)
				err := p.call(t, lay)
				var e *api.Error
				if !errors.As(err, &e) || e.Code != console.CodeWardenDown || e.Exit != api.ExitWardenDown {
					t.Fatalf("error %v, want warden_down with exit 4", err)
				}
				if j.says != "" && (e.Message != j.says || e.Where != "") {
					t.Errorf("message %q, where %q; want %q alone", e.Message, e.Where, j.says)
				}
				if j.says == "" && e.Message != p.own {
					t.Errorf("message %q, want %q", e.Message, p.own)
				}
			})
		}
	}
}

func TestASocketOfAnotherUserKeepsItsOwnErrorDuringASwitch(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads any socket")
	}
	lay := coretest.TempLayout(t)
	writeJournal(t, lay, nil)
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(lay.Socket()), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(lay.Socket()), 0o700) })
	res := runWith(t, NewClient(lay), coreLikeDecls(), false, nil, nil, "changes")
	if res.code != api.ExitNotAllowed {
		t.Errorf("exit %d, want 3: %s", res.code, res.err)
	}
	contains(t, "message", res.err, "another user")
}
