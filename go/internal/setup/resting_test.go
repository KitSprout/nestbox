package setup

import (
	"context"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/setup/config"
	"nestbox/internal/switchlog"
)

// extWarden says what became of the extensions; by the number of the question.
type extWarden struct {
	*fakeWarden
	asked int
	says  func(asked int) extform.AfterSwitch
}

func (w *extWarden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if req.Op == extform.OpAfterSwitch {
		w.asked++
		return api.Reply(w.says(w.asked))
	}
	return w.fakeWarden.Call(ctx, req)
}

// Install stays until the extensions that the version does not run were gone through, and
// its report leaves those that still rest.
func TestAnInstallFollowsTheExtensionsThatRest(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.CheckExtensions = func(context.Context, string, map[string]string) ([]placing.Resting, error) {
		var out []placing.Resting
		for _, name := range []string{"feeds", "notes"} {
			out = append(out, placing.Resting{Extension: switchlog.Extension{Name: name, Version: "1.2.0", Problems: []string{"p"}}})
		}
		return out, nil
	}
	m.cfg.Warden = &extWarden{fakeWarden: m.warden, says: func(asked int) extform.AfterSwitch {
		a := extform.AfterSwitch{Switch: m.journal().ID, Rows: []extform.Brought{{Name: "feeds", Runs: true, Text: "feeds runs again."}}}
		if asked > 2 {
			a.Over, a.Rows = true, append(a.Rows, extform.Brought{Name: "notes", Text: "notes stays."})
		}
		return a
	}}
	r, err := m.installs()
	if err != nil || len(r.Extensions) != 1 || r.Extensions[0].Name != "notes" {
		t.Errorf("%v, the report names %v", err, r.Extensions)
	}
	contains(t, m.warn.String(), "\nfeeds runs again.\n")
	contains(t, m.warn.String(), "\nnotes stays.\n")
}

// A change of an extension that is under way ends before nestbox goes; one that does not end
// holds the uninstall up no longer than that.
func TestUninstallWaitsForAChangeOfAnExtension(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ends int // with which question
		took [2]time.Duration
	}{"it ends": {3, [2]time.Duration{time.Second, time.Minute}}, "it does not": {1 << 30, [2]time.Duration{changeWait, changeWait + time.Minute}}} {
		m := placed(t, layout.Linux)
		if _, err := m.installs(); err != nil {
			t.Fatal(err)
		}
		m.cfg.Warden = &extWarden{fakeWarden: m.warden, says: func(asked int) extform.AfterSwitch {
			if asked >= c.ends {
				return extform.AfterSwitch{}
			}
			return extform.AfterSwitch{Changing: []string{"feeds", "notes"}}
		}}
		out, took, err := m.waiting(config.UninstallOptions{}, func(time.Duration) { m.wantRemoved(false) }, "y", "n")
		if err != nil || took < c.took[0] || took > c.took[1] {
			t.Errorf("%s: %v after %s", name, err, took)
		}
		contains(t, out, "Waiting for a change of these extensions to end: feeds, notes.\n")
		m.wantRemoved(true)
	}
}
