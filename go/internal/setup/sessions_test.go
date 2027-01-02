package setup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/store"
)

// The sessions that nestbox opened end once nothing of the install runs any more, and
// while their Claude Code and their records are still there.
func TestUninstallEndsTheSessionsThatNestboxOpened(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		asked, open := 0, map[bool]int{true: 2, false: 1}[purge]
		m.cfg.OpenSessions = func(context.Context, *store.DB) (int, error) { return open, nil }
		m.cfg.StopSessions = func(_ context.Context, db *store.DB, newest string, env []string) error {
			asked++
			if on, _ := m.svc.Running(context.Background()); on || db == nil || !hostswitch.FileExists(m.lay.Data) || !hostswitch.FileExists(newest) || len(env) == 0 {
				t.Errorf("purge %v: the service runs (%v), records %v, Claude Code %q", purge, on, db != nil, newest)
			}
			if !m.trusted(m.entryKey()) {
				t.Errorf("purge %v: Claude Code's file was changed while the sessions ran", purge)
			}
			return nil
		}
		if out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y"); err != nil || asked != 1 ||
			!strings.Contains(out, map[bool]string{true: "stops 1 service, ends 2 sessions that nestbox opened, removes ", false: "stops 1 service, ends 1 session that nestbox opened, and removes "}[purge]) {
			t.Errorf("purge %v: asked %d times, %v\n%s", purge, asked, err, out)
		}
	}
}

// The services of extensions that are on are stopped too, and are counted.
func TestUninstallCountsTheServicesOfExtensions(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.ExtensionServices = func(_ context.Context, db *store.DB) (int, error) {
		if db == nil {
			t.Error("asked without the records")
		}
		return 2, nil
	}
	if out, err := m.uninstall(config.UninstallOptions{}, "n"); err != nil || !strings.Contains(out, "stops 3 services") {
		t.Errorf("%v\n%s", err, out)
	}
}

// Of one that does not end nothing is taken away that a second try needs, and it is
// named.
func TestASessionThatDoesNotEndKeepsTheDataOfAPurge(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.StopSessions = func(context.Context, *store.DB, string, []string) error {
		return errors.New("web/3: the session still runs")
	}
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err == nil || !strings.Contains(err.Error(), "end the sessions that nestbox opened") || !strings.Contains(out, "web/3: the session still runs") {
		t.Errorf("%v\n%s", err, out)
	}
	if !hostswitch.FileExists(m.lay.DB()) || m.trusted(m.entryKey()) {
		t.Error("the records are gone, or what does not need them was not done")
	}
}
