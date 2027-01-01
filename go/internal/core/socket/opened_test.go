package socket

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/core/opened"
	"nestbox/internal/decl"
	"nestbox/internal/proc"
)

// background adds a session in the background to the processes of procs: the supervisor
// 80, whose parent is top, the session 82 and what runs in it.
func background(m map[int]proc.Info, uid, top int) map[int]proc.Info {
	nb, claude := data+"/versions/nestbox/1.0.0/nestbox", data+"/versions/claude/2.1.350/claude"
	add := func(pid, ppid int, exe string, args ...string) {
		m[pid] = proc.Info{PID: pid, PPID: ppid, UID: uid, Exe: exe, Args: args, Start: t0, Run: "boot " + args[0] + args[1]}
	}
	add(80, top, claude, "claude", "daemon", "run")
	add(81, 80, claude, "claude", "bg-pty-host")
	add(82, 81, claude, "claude", "bg-spare")
	add(83, 82, nb, "nestbox", "mcp")
	add(84, 82, "/bin/sh", "/bin/sh", "-c", "nestbox hook Stop")
	add(85, 84, nb, "nestbox", "hook", "Stop")
	add(86, 82, "/bin/zsh", "zsh", "-l")
	add(87, 86, "/usr/local/bin/nestbox", "nestbox", "status")
	add(88, 86, claude, "claude", "-p")
	add(89, 88, nb, "nestbox", "mcp")
	return m
}

func ours(m map[int]proc.Info) *opened.Table {
	t := opened.NewTable()
	t.Known(opened.Session{ID: "0a1b2c3d-1", Folder: "web", Address: "box/web/4", PID: 82, Start: m[82].Start, Run: m[82].Run})
	return t
}

// Known by its process, a session that nestbox opened is its folder's; one that is
// alike in all else is one that a person opened.
func TestTheHooksAndToolsOfASessionThatNestboxOpenedAreItsFolders(t *testing.T) {
	const uid = 501
	for _, top := range []int{1, 10} { // under the system, or under the keeper where that takes orphans
		m := background(procs(uid), uid, top)
		up := above{held: held, holder: keeper, opened: ours(m)}
		for pid, class := range map[int]decl.Class{83: decl.ToolProcess, 85: decl.Hook} {
			got, _ := classify(chain(m, pid), uid, data, up)
			if got.Class != class || got.Folder != "web" || got.Session != "0a1b2c3d-1" || !got.Background || got.Hand {
				t.Errorf("under %d, pid %d: %+v", top, pid, got)
			}
		}
		if got, _ := classify(chain(m, 87), uid, data, up); got.Class != decl.Other || got.RunFolder != "web" || got.RunSession != "0a1b2c3d-1" {
			t.Errorf("a command of it: %+v", got)
		}
		if got, _ := classify(chain(m, 89), uid, data, up); got.Class != decl.Other || got.Background {
			t.Errorf("the tool process of a claude that it runs: %+v", got)
		}
		if got, _ := classify(chain(m, 22), uid, data, up); got.Background || got.Folder != "entry" {
			t.Errorf("a service's session: %+v", got)
		}
	}
	m := background(procs(uid), uid, 1)
	up := above{held: held, holder: keeper, opened: ours(m)}
	again := m[82]
	again.Run, again.Start = "boot later", t0.Add(time.Hour)
	m[82] = again
	for _, pid := range []int{83, 85} {
		if got, _ := classify(chain(m, pid), uid, data, up); !got.Hand || got.Class != decl.Other || got.Folder != "" {
			t.Errorf("the id of its process was given again, pid %d: %+v", pid, got)
		}
	}
}

// A signal from the spool is placed by the process that its hook recorded.
func TestASpooledSignalOfASessionThatNestboxOpenedIsPlaced(t *testing.T) {
	m := background(procs(501), 501, 1)
	anc := []SpooledAncestor{{PID: 84, PPID: 82, Start: t0}, {PID: 82, PPID: 81, Start: t0}, {PID: 81, PPID: 80, Start: t0}}
	if s, ok := PlaceOpened(anc, ours(m)); !ok || s.Folder != "web" || s.ID != "0a1b2c3d-1" {
		t.Errorf("%+v %v", s, ok)
	}
	anc[1].Claude = true
	below := append([]SpooledAncestor{{PID: 88, PPID: 82, Start: t0, Claude: true}}, anc[1:]...)
	if s, ok := PlaceOpened(below, ours(m)); ok {
		t.Errorf("a Claude Code that it started: %+v", s)
	}
	anc[1].Start = t0.Add(time.Hour)
	if s, ok := PlaceOpened(anc, ours(m)); ok {
		t.Errorf("another process: %+v", s)
	}
}

// waiting is a server whose callers are the processes m, each in the folder in.
func waiting(t *testing.T, m map[int]proc.Info, tab *opened.Table, in string) (*Server, *clocktest.Fake) {
	clk := clocktest.New(t0)
	return &Server{stop: make(chan struct{}), o: Options{Proc: table(m), UID: 501, Data: data, Held: held, Holder: keeper, Opened: tab, Clock: clk,
		Cwd: func(int) (string, error) { return in, nil }}}, clk
}

// The first hook of a session can come before the session is known: it is held until it
// is, and taken for nobody's meanwhile.
func TestAHookThatComesBeforeItsSessionIsKnownIsHeldUntilThen(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := background(procs(501), 501, 1)
	ask := func(s *Server, pid int) chan Caller {
		got := make(chan Caller, 1)
		go func() { got <- s.identify(pid, 501) }()
		return got
	}
	still := func(got chan Caller) {
		t.Helper()
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond) // nothing is to happen
		select {
		case c := <-got:
			t.Fatalf("answered before anything was known: %+v", c)
		default:
		}
	}

	tab := opened.NewTable()
	tab.Begin("box/web/4", dir)
	s, _ := waiting(t, m, tab, dir)
	hook, tool := ask(s, 85), ask(s, 83)
	still(hook)
	tab.Begin("box/web/5", dir) // another change wakes it for nothing
	still(hook)
	tab.Known(opened.Session{ID: "0a1b2c3d-1", Folder: "web", Address: "box/web/4", PID: 82, Start: t0, Run: m[82].Run})
	if c := <-hook; c.Class != decl.Hook || c.Folder != "web" || !c.Background {
		t.Errorf("the hook: %+v", c)
	}
	if c := <-tool; c.Class != decl.ToolProcess || c.Folder != "web" {
		t.Errorf("the tool process: %+v", c)
	}

	// Given up: it is a session like any that a person opened.
	tab = opened.NewTable()
	tab.Begin("box/web/4", dir)
	s, _ = waiting(t, m, tab, dir)
	hook = ask(s, 85)
	still(hook)
	tab.GiveUp("box/web/4")
	if c := <-hook; !c.Hand || c.Class != decl.Other {
		t.Errorf("given up: %+v", c)
	}

	// Not known in time: the hook is asked to come back, and keeps its signal.
	tab = opened.NewTable()
	tab.Begin("box/web/4", dir)
	s, clk := waiting(t, m, tab, dir)
	hook = ask(s, 85)
	still(hook)
	clk.Advance(openingWait)
	if c := <-hook; c.Hand || c.Why != WhyServicesUnknown {
		t.Errorf("past the wait: %+v", c)
	}

	// A session in another folder, one of a service and a command are not held.
	tab = opened.NewTable()
	tab.Begin("box/web/4", dir)
	s, _ = waiting(t, m, tab, t.TempDir())
	if c := s.identify(85, 501); !c.Hand {
		t.Errorf("in another folder: %+v", c)
	}
	s, _ = waiting(t, m, tab, dir)
	if c := s.identify(24, 501); c.Class != decl.Hook || c.Folder != "entry" {
		t.Errorf("a service's: %+v", c)
	}
	if c := s.identify(42, 501); c.Class != decl.Terminal {
		t.Errorf("a command: %+v", c)
	}
}

// Between the reading of its processes and that of its folder a session can become known:
// what was read before says nothing then, and its hook is not a stranger's.
func TestAHookWhoseSessionBecomesKnownWhileItIsLookedUpIsItsFolders(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := background(procs(501), 501, 1)
	tab := opened.NewTable()
	tab.Begin("box/web/4", dir)
	s, _ := waiting(t, m, tab, dir)
	known := opened.Session{ID: "0a1b2c3d-1", Folder: "web", Address: "box/web/4", PID: 82, Start: t0, Run: m[82].Run}
	s.o.Cwd = func(int) (string, error) {
		if !tab.Has(known.ID) {
			tab.Known(known)
		}
		return dir, nil
	}
	if c := s.identify(85, 501); c.Class != decl.Hook || c.Folder != "web" || !c.Background || c.Hand {
		t.Errorf("%+v", c)
	}
}
