package claudever

import (
	"errors"
	"os"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

func TestNestboxClaudeIsToldTheListedFolderAndTheVersionInUse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{world: func(w *world) { w.cwd = true }})
	// c is listed and has no launch spec yet.
	e.SetEnabled("c", true)
	e.w.c.Contribute(core.FolderReader(func(*store.Tx) (core.FolderRecords, error) {
		return core.FolderRecords{Known: []core.KnownFolder{{Short: "c", Path: "/srv/c"}, {Short: "old", Path: "/srv/old"}}}, nil
	}))
	for dir, want := range map[string]string{"/srv/a": "a", "/srv/a/x/y": "a", "/srv/b/": "b", "/srv/ax": "", "/srv/c/x": "c", "/srv/old": "", "/": "", "": ""} {
		var r HereReply
		e.Decode(e.Call(coretest.Other(), false, OpHere, HereArgs{Dir: dir}), &r)
		if r.Folder != want || r.Version != oldV || r.Exe != e.Layout.ClaudeExe(oldV) || !r.RemoteControl {
			t.Errorf("%s: %+v, want folder %q", dir, r, want)
		}
	}
}

func TestTheSweepKeepsTheVersionASessionOpenedByHandRuns(t *testing.T) {
	t.Parallel()
	const used, unused = "2.1.327", "2.1.328"
	e := newEnv(t, setup{before: func(l layout.Layout) {
		plant(t, l, used, content(used))
		plant(t, l, unused, content(unused))
	}})
	runs := used
	e.w.c.Contribute(core.SessionReader(func(*store.Tx) ([]core.SessionRecord, error) {
		return []core.SessionRecord{{ID: "x", Kind: "manual", Claude: runs}}, nil
	}))
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(used)); err != nil {
		t.Fatalf("the version the session runs was deleted: %v", err)
	}
	if _, err := os.Stat(e.Layout.ClaudeExe(unused)); err == nil {
		t.Fatal("a version nothing runs was kept")
	}
	runs = ""
	e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
	e.Settle()
	if _, err := os.Stat(e.Layout.ClaudeExe(used)); err == nil {
		t.Fatal("the version is kept though its session ended")
	}
}

func TestTheSweepDeletesNothingWhenTheSessionsCannotBeRead(t *testing.T) {
	t.Parallel()
	const unused = "2.1.328"
	e := newEnv(t, setup{before: func(l layout.Layout) { plant(t, l, unused, content(unused)) }})
	fail := true
	e.w.c.Contribute(core.SessionReader(func(*store.Tx) ([]core.SessionRecord, error) {
		if fail {
			return nil, errors.New("unreadable")
		}
		return nil, nil
	}))
	sweep := func() bool {
		e.w.c.Notify(core.NotifySweep, core.Sweep{At: e.w.c.Now()})
		e.Settle()
		_, err := os.Stat(e.Layout.ClaudeExe(unused))
		return err == nil
	}
	if !sweep() {
		t.Fatal("a version was deleted though what runs it is not known")
	}
	if fail = false; sweep() {
		t.Fatal("the next sweep deleted nothing")
	}
}
