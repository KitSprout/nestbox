package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A whole run against the fake world passes, runs every step in order with
// the installed copy after install, leaves nothing of its own and leaves
// the owner's state as it was.
func TestAWholeRunPassesAndLeavesTheOwnersStateAsItWas(t *testing.T) {
	w, l := newWorld(t)
	before, _ := os.ReadFile(l.p.ClaudeJSON)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d; failed: %v", code, l.failed)
	}
	order := []string{"nestbox install --entry", "nestbox status", "nestbox help all", "nestbox add", "nestbox disable work --now",
		"nestbox enable work", "nestbox restart work --now", "nestbox usage", "nestbox install", "launchctl bootout",
		"launchctl bootstrap", "nestbox remove work", "nestbox uninstall --purge"}
	i := 0
	for _, c := range w.calls {
		if i < len(order) && strings.HasPrefix(c, order[i]) {
			i++
		}
	}
	if i != len(order) {
		t.Fatalf("the steps ran out of order or not at all; reached %q\n%s", order[i], strings.Join(w.calls, "\n"))
	}
	for _, c := range w.calls {
		if strings.Contains(c, "bootout") && !strings.HasSuffix(c, "/"+l.p.Label) {
			t.Errorf("acted on another service: %s", c)
		}
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
	after, _ := os.ReadFile(l.p.ClaudeJSON)
	g0, _ := parseGlobal(before)
	g1, _ := parseGlobal(after)
	if strings.Join(g0.Projects, ",") != strings.Join(g1.Projects, ",") {
		t.Errorf("projects before %v, after %v", g0.Projects, g1.Projects)
	}
	cap := captureOf(l)
	for _, want := range []string{"== install", "$ " + dataHomeVar + "=" + l.p.DataHome + " " + l.cfg.Exe + " install --entry " + l.p.Entry,
		"1> nestbox is installed.", "2> warning:", "== stop and start the system service", "every check passed",
		"the Remote Control sessions of the host nb-live"} {
		if !strings.Contains(cap, want) {
			t.Errorf("the capture lacks %q", want)
		}
	}
}

// A pre-check that fails ends the run before anything is made or started,
// and the clean-up acts on nothing.
func TestAFailedPreCheckRunsNothing(t *testing.T) {
	cases := map[string]func(w *world, l *live) string{
		"the data location is the account's default": func(w *world, l *live) string {
			l.p.DefaultData = l.p.Data
			l.p.Label, _ = namesFor(l.p.Data, l.p.DefaultData)
			return "the account's default data location"
		},
		"the service of the derived name is loaded": func(w *world, l *live) string {
			w.loaded[l.p.Label] = true
			return "is loaded already"
		},
		"the owner's service is not running": func(w *world, l *live) string {
			w.ownerPID = ""
			return "is not loaded and running"
		},
		"the executable is missing": func(w *world, l *live) string {
			l.cfg.Exe = "/nonexistent/nestbox"
			return "not an executable file"
		},
		"the run folder is not under /tmp": func(w *world, l *live) string {
			l.p.Root = "/nowhere-for-the-live-check/nblive-x" // the test's own folders are under /tmp on Linux
			return "not under /tmp"
		},
		"CLAUDE_CONFIG_DIR is set": func(w *world, l *live) string {
			l.environ = append(l.environ, "CLAUDE_CONFIG_DIR=/x")
			return "CLAUDE_CONFIG_DIR is set"
		},
		"the command link is absent": func(w *world, l *live) string {
			must(t, os.Remove(l.p.Shortcut))
			return "~/.local/bin/nestbox is not there"
		},
		"a run folder's key is in the global file": func(w *world, l *live) string {
			w.l = l
			must(t, os.MkdirAll(l.p.Work, 0o700))
			w.trust(l.p.Work, true)
			must(t, os.RemoveAll(l.p.Root))
			return "already has a key under projects"
		},
	}
	for name, setUp := range cases {
		t.Run(name, func(t *testing.T) {
			w, l := newWorld(t)
			want := setUp(w, l)
			if code := l.Run(context.Background()); code != 2 {
				t.Fatalf("exit %d, want 2", code)
			}
			if !strings.Contains(strings.Join(l.failed, "\n"), want) {
				t.Fatalf("no refusal saying %q: %v", want, l.failed)
			}
			for _, c := range w.calls {
				t.Errorf("ran %s", c)
			}
			if _, err := os.Lstat(l.p.Root); err == nil {
				t.Errorf("the run folder was made")
			}
		})
	}
}

// A step that fails ends the steps; the clean-up still uninstalls the
// instance, removes its folders and its keys, and the owner's state is as
// before.
func TestAFailedStepStillCleansUp(t *testing.T) {
	w, l := newWorld(t)
	w.failAt = "add"
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if w.called("nestbox disable") {
		t.Errorf("the steps went on after the failed add")
	}
	if !w.called("nestbox uninstall --purge") {
		t.Errorf("the clean-up did not uninstall")
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
	if _, err := os.Lstat(l.p.Plist); err == nil {
		t.Errorf("the definition file is still there")
	}
	g, _ := readGlobal(l.p.ClaudeJSON)
	for _, k := range g.Projects {
		if strings.Contains(k, "nblive-") {
			t.Errorf("the run's key %s is still there", k)
		}
	}
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "add: exit code 1") || strings.Contains(failed, "owner's state") {
		t.Errorf("failures: %s", failed)
	}
	if !strings.Contains(captureOf(l), "the run's steps end here") {
		t.Errorf("the capture does not say the steps ended")
	}
}

// When uninstall itself fails, the clean-up boots out the instance's own
// service by its label and removes its definition file, and touches the
// owner's service in no way.
func TestWhenUninstallFailsTheCleanUpBootsOutOnlyItsOwnService(t *testing.T) {
	w, l := newWorld(t)
	w.failAt = "uninstall"
	l.Run(context.Background())
	if !w.called("launchctl bootout user/501/" + l.p.Label) {
		t.Fatalf("the instance's service was not booted out:\n%s", strings.Join(w.calls, "\n"))
	}
	for _, c := range w.calls {
		if strings.HasSuffix(c, "/"+defaultKeeperLabel) {
			t.Errorf("acted on the owner's service: %s", c)
		}
	}
	if _, err := os.Lstat(l.p.Plist); err == nil {
		t.Errorf("the definition file is still there")
	}
	if _, err := os.Lstat(filepath.Join(l.p.Agents, "nestbox.keeper.plist")); err != nil {
		t.Errorf("the owner's definition file is gone")
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the run folder is still there")
	}
}

// A folder that never comes online fails its step after the online wait.
func TestAFolderThatStaysOfflineFailsAfterTheWait(t *testing.T) {
	w, l := newWorld(t)
	w.neverOnline = workName
	l.Run(context.Background())
	if !strings.Contains(strings.Join(l.failed, "\n"), "work was not online within 1m0s; last starting") {
		t.Fatalf("failures: %v", l.failed)
	}
}

// An open event after the restart fails unless its code is allowed.
func TestAnOpenEventAfterTheRestartFailsUnlessAllowed(t *testing.T) {
	w, l := newWorld(t)
	w.openEvent = "folder_restarted"
	l.Run(context.Background())
	if !strings.Contains(strings.Join(l.failed, "\n"), "restart: open event evt-1 folder_restarted") {
		t.Fatalf("failures: %v", l.failed)
	}
	w, l = newWorld(t)
	w.openEvent = "folder_restarted"
	l.cfg.AllowEvents = []string{"folder_restarted"}
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d: %v", code, l.failed)
	}
}

// The owner's service restarting during the run is a failure.
func TestTheOwnersServiceRestartingFails(t *testing.T) {
	w, l := newWorld(t)
	orig := l.ld
	l.ld = launchdHook{Launchd: orig, after: func(c string) {
		if strings.HasPrefix(c, "bootstrap") {
			w.ownerPID = "5000"
		}
	}}
	l.Run(context.Background())
	failed := strings.Join(l.failed, "\n")
	if !strings.Contains(failed, "nestbox.keeper restarted: pid 4242 before, 5000 after") ||
		!strings.Contains(failed, "the owner's system service changed") {
		t.Fatalf("failures: %s", failed)
	}
}

type launchdHook struct {
	Launchd
	after func(string)
}

func (h launchdHook) Bootstrap(ctx context.Context, domain, plist string) error {
	err := h.Launchd.Bootstrap(ctx, domain, plist)
	h.after("bootstrap")
	return err
}

// The plan names every command, the paths and the service name, and runs
// nothing.
func TestThePlanRunsNothing(t *testing.T) {
	w, l := newWorld(t)
	var b strings.Builder
	l.plan(&b)
	if len(w.calls) != 0 {
		t.Fatalf("the plan ran %v", w.calls)
	}
	plan := b.String()
	for _, s := range l.steps() {
		if s.action == nil && !strings.Contains(plan, l.commandLine(s)) {
			t.Errorf("the plan lacks %s", l.commandLine(s))
		}
	}
	for _, want := range []string{l.p.Label, l.p.Plist, l.p.HostTOML, l.p.Entry, l.p.Work, "launchctl bootout user/501/" + l.p.Label,
		"launchctl bootstrap user/501 " + l.p.Plist, "remove " + l.p.Root} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan lacks %q", want)
		}
	}
	if _, err := os.Lstat(l.p.Root); err == nil {
		t.Errorf("the plan made the run folder")
	}
}

// mainWith's dry run prints the plan and needs no launchd or runner.
func TestTheDryRunOfTheCommandLinePrintsThePlan(t *testing.T) {
	var out, errb strings.Builder
	code := mainWith([]string{"--nestbox", "/x/nestbox", "--root", "/tmp/nblive-dry", "--dry-run"}, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "the plan (nothing is run)") {
		t.Fatalf("exit %d\n%s%s", code, out.String(), errb.String())
	}
	if _, err := os.Lstat("/tmp/nblive-dry"); err == nil {
		t.Errorf("the dry run made the run folder")
	}
	if code := mainWith(nil, &out, &errb); code != 2 {
		t.Errorf("no executable: exit %d, want 2", code)
	}
}

// Every nestbox call drops session and nestbox variables and sets the
// instance's data home.
func TestTheEnvironmentOfACall(t *testing.T) {
	_, l := newWorld(t)
	env := strings.Join(l.env(true), "\n")
	// AI_AGENT, like CLAUDECODE, makes nestbox print plain text, so the
	// terminal steps would not show how a person's terminal lays it out.
	for _, gone := range []string{"CLAUDECODE=", "AI_AGENT=", "NESTBOX_ROLE=", "COLUMNS=80"} {
		if strings.Contains(env, gone) {
			t.Errorf("%s was passed", gone)
		}
	}
	for _, kept := range []string{"HOME=" + l.cfg.Home, dataHomeVar + "=" + l.p.DataHome, "COLUMNS=120"} {
		if !strings.Contains(env, kept) {
			t.Errorf("%s is missing", kept)
		}
	}
}

// launchd keeps a booted-out service while the keeper stops its services:
// the clean-up waits for it to be gone before it judges.
func TestTheCleanUpWaitsForItsOwnBootoutToTakeEffect(t *testing.T) {
	w, l := newWorld(t)
	w.failAt = "uninstall"
	w.bootoutLinger = 3
	l.Run(context.Background())
	if strings.Contains(strings.Join(l.failed, "\n"), "still loaded") {
		t.Fatalf("judged before the bootout took effect: %v", l.failed)
	}
}

// Claude Code's data for the run's folders is removed by the clean-up, by
// the names the run folder's path gives only, and listed; the owner's stays.
func TestTheCleanUpRemovesClaudeCodesDataOfTheRunsFolders(t *testing.T) {
	_, l := newWorld(t)
	if code := l.Run(context.Background()); code != 0 {
		t.Fatalf("exit %d: %v", code, l.failed)
	}
	ents, _ := os.ReadDir(l.p.ProjectsDir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "-Users-you-notes" {
		t.Fatalf("left under projects: %v", names)
	}
	if !strings.Contains(captureOf(l), "removed "+filepath.Join(l.p.ProjectsDir, projectDirName(realPath(l.p.Entry)))) {
		t.Errorf("the capture does not list what was removed")
	}
}

// Ten seconds after uninstall the data location, the entry folder and the
// system service are still gone and no process of the instance runs.
func TestAProcessOfTheInstanceLeftAfterUninstallFails(t *testing.T) {
	w, l := newWorld(t)
	w.late = true
	if code := l.Run(context.Background()); code != 1 {
		t.Fatalf("exit %d", code)
	}
	failed := strings.Join(l.failed, "\n")
	for _, want := range []string{"a process of the instance still runs: 84113 ", l.p.Data + " is there again"} {
		if !strings.Contains(failed, want) {
			t.Errorf("no failure saying %q:\n%s", want, failed)
		}
	}
}
