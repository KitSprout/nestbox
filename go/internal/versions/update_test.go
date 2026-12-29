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

	var r asked.Reply
	h.Decode(h.Call(coretest.Terminal(), true, asked.OpUpdate, nil), &r)
	const first = "Claude Code is already being checked; nestbox is being checked for a new version."
	if r.Text != first || !r.Nestbox.Checking {
		t.Errorf("a terminal: %+v", r)
	}
	h.Settle()
	a := h.Tool("web", "cse_1", asked.ToolUpdate, struct{}{})
	const then = first + " nestbox 0.5.0 is in use. If there is a newer version, every service restarts at once, that of this folder last, " +
		"and the turns that run in docs are interrupted. The tool version_show gives the result."
	if !a.OK || !strings.Contains(string(a.Data), then) {
		t.Errorf("a session: %s, %+v", a.Data, a.Error)
	}
}
