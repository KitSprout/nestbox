package versions

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// sweeper sweeps at its start, as the module that clears the logs does.
type sweeper struct{ idle }

func (x *sweeper) Start(c core.Core) error {
	c.At(c.Now(), core.Act, "sweep", func() { c.Notify(core.NotifySweep, nil) })
	return x.idle.Start(c)
}

// The versions of nestbox are swept at the warden's start although their check is due in
// the same moment, and so is any sweep that meets a check: once that has ended, and not
// an hour later. That they are passed over is told.
func TestASweepOfNestboxsVersionsThatMeetsACheckIsMadeUpFor(t *testing.T) {
	t.Parallel()
	x := &sweeper{}
	var folder string
	put := func(names ...string) {
		t.Helper()
		for _, v := range names {
			if err := os.MkdirAll(filepath.Join(folder, v), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"web"}, Before: func(l layout.Layout) {
		folder = l.NestboxVersions()
		put("0.3.0", "my-notes")
	}}, New(Options{
		Claude:  []claude.Option{claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })},
		Nestbox: []nestbox.Option{nestbox.WithoutKeys()}}), x)
	there := func(v string) bool { _, err := os.Stat(filepath.Join(folder, v)); return err == nil }
	h.Settle()
	h.Advance(time.Second)
	if there("0.3.0") || !there("my-notes") {
		t.Errorf("after the start: 0.3.0 is there %v, my-notes %v", there("0.3.0"), there("my-notes"))
	}

	put("0.3.1")
	x.c.Publish(facts.SetPluginHealthy(ipc.Folder("web"), false)) // which has the versions checked
	x.c.Notify(core.NotifySweep, nil)
	h.Settle()
	h.Advance(time.Second)
	if there("0.3.1") {
		t.Error("the sweep that met a check was not made up for")
	}
	told := 0
	for _, r := range h.Logs.Find("", "versions.sweep", "", "") {
		if r.Attr("kind") == "nestbox" && r.Msg == "a check, a repair or an update is under way; the versions are passed over" {
			told++
		}
	}
	if told != 2 {
		t.Errorf("passed over twice, told %d times", told)
	}
}

// So are those of Claude Code, whose files are checked at the warden's start.
func TestASweepOfClaudeCodesVersionsThatMeetsACheckIsMadeUpFor(t *testing.T) {
	t.Parallel()
	const spare = "2.1.300"
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Reader: store.Form, Folders: []string{"web"}, Before: func(lay layout.Layout) {
		formerData(t, lay, `INSERT INTO claudever_state (id, active) VALUES (1, '`+usedV+`')`, `INSERT INTO claudever_versions (version, state) VALUES ('`+usedV+`', 'active')`)
		convert(t, lay)
		for _, v := range []string{usedV, spare} {
			if err := errors.Join(os.MkdirAll(filepath.Dir(lay.ClaudeExe(v)), 0o700), os.WriteFile(lay.ClaudeExe(v), []byte(v), 0o755)); err != nil {
				t.Fatal(err)
			}
		}
	}}, New(Options{
		Claude:  []claude.Option{claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })},
		Nestbox: []nestbox.Option{nestbox.WithoutKeys()}}), &sweeper{})
	h.Settle()
	told := 0
	for _, r := range h.Logs.Find("", "versions.sweep", "", "") {
		if r.Attr("kind") == "claude" && r.Msg == "a check, a repair or an update is under way; the versions are passed over" {
			told++
		}
	}
	if told != 1 {
		t.Fatalf("the sweep at the start met no check: told %d times", told)
	}
	for v, want := range map[string]bool{usedV: true, spare: false} {
		if _, err := os.Stat(h.Layout.ClaudeExe(v)); (err == nil) != want {
			t.Errorf("%s is there %v, want %v", v, err == nil, want)
		}
	}
}
