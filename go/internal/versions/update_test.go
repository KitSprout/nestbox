package versions

import (
	"os"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// One request reaches both programs. A terminal, whose command follows, is told what is
// checked; a session also what comes of it, and in which other folders a turn runs.
func TestAnUpdateAskedForReachesBothPrograms(t *testing.T) {
	t.Parallel()
	noDist := claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })
	x := &idle{}
	site := fakerelease.NewNestbox(t)
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"docs", "web"}}, x, New(Options{
		Claude: []claude.Option{noDist}, Nestbox: []nestbox.Option{nestbox.WithSite(site.URL, fakerelease.NestboxRepo, site.Pub, site.Client())}}))
	for i, f := range []string{"docs", "web"} {
		h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder(f), State: ipc.StateRunning, PID: 71 + i})
		x.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), true))
	}
	h.Settle()

	const first = "Claude Code is already being checked; nestbox is being checked for a new version."
	a := h.Tool("web", "cse_1", asked.ToolUpdate, struct{}{})
	const then = first + " nestbox 0.5.0 is in use. If there is a newer version, every service restarts at once, that of this folder last, " +
		"and the turns that run in docs are interrupted. The user is shown how a switch ended in the next turn that they begin here; the tool version_show shows how the versions stand."
	if !a.OK || !strings.Contains(string(a.Data), then) {
		t.Errorf("a session: %s, %+v", a.Data, a.Error)
	}
	b := h.Tool("web", "cse_2", asked.ToolUpdate, struct{}{}) // the first one is told the result
	if !b.OK || strings.Contains(string(b.Data), "The user is shown") || !strings.Contains(string(b.Data), "The tool version_show shows how the versions stand.") {
		t.Errorf("another session that asks too: %s, %+v", b.Data, b.Error)
	}
	h.Settle()
	var r asked.Reply
	h.Decode(h.Call(coretest.Terminal(), true, asked.OpUpdate, nil), &r)
	if r.Text != first || !r.Nestbox.Checking {
		t.Errorf("a terminal: %+v", r)
	}
}

// An update that waits for idle folders is made at once by the request, also where nothing
// newer is out: the session is told that, and to which version.
func TestASessionIsToldThatAnUpdateThatWaitsIsMade(t *testing.T) {
	t.Parallel()
	noDist := claude.WithDist(func(core.Core) (download.Dist, error) { return nil, os.ErrNotExist })
	site := fakerelease.NewNestbox(t)
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Folders: []string{"docs", "web"}}, &idle{}, New(Options{Claude: []claude.Option{noDist},
		Nestbox: []nestbox.Option{nestbox.WithSite(site.URL, fakerelease.NestboxRepo, site.Pub, site.Client())}}))
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerAutomatic, Kind: switchlog.KindRolling, From: "0.4.9", To: "0.5.0", WaitingFor: &switchlog.Waiting{What: switchlog.WaitIdle}}
	j.Begin(switchlog.StageServices, coretest.Start)
	h.SwitchGoesTo(j)
	a := h.Tool("web", "cse_1", asked.ToolUpdate, struct{}{})
	const want = "The update to nestbox 0.5.0 is under way and waits for no idle folder any more: every service that it has not reached restarts at once, " +
		"that of this folder last, also where there is no newer version. The user is shown how a switch ended in the next turn that they begin here; the tool version_show shows how the versions stand."
	if !a.OK || !strings.Contains(string(a.Data), want) || strings.Contains(string(a.Data), "If there is a newer version") {
		t.Errorf("%s, %+v", a.Data, a.Error)
	}
}
