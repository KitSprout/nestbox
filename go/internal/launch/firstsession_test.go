package launch_test

import (
	"maps"
	"slices"
	"testing"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
)

func keeps(yes claudecheck.Result) func(*world) { return func(w *world) { w.keeps = yes } }

func startsWithNone(args []string) (noFirst, keepsEnv bool) {
	return hasArg(args, "--no-create-session-in-dir"), hasArg(args, "--keep-environment")
}

// wantStart fails unless the service of folder starts with no session, with
// both options, or with one, with neither: with the first alone Claude Code
// archives the service's sessions whenever it stops.
func (w *world) wantStart(folder string, none bool) {
	w.t.Helper()
	if a, b := startsWithNone(w.spec(folder).Args); a != none || b != none {
		w.t.Errorf("%s: want no session %v, args %q", folder, none, w.spec(folder).Args)
	}
}

func TestAServiceStartsWithoutASessionAndKeepsItsEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(claudecheck.Yes))
	w.wantStart(core.EntryFolder, true)
	w.wantStart("alpha", true)
}

func TestAServiceStartsWithASessionWhereItsSettingSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha", "beta"}, keeps(claudecheck.Yes))
	w.writeSettings("[entry]\ncreate_session = true\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\ncreate_session = true\n[[folder]]\nshort = \"beta\"\npath = \"/p/beta\"\n")
	for _, f := range []string{core.EntryFolder, "alpha", "beta"} {
		w.restartNow(f)
	}
	w.wantStart(core.EntryFolder, false)
	w.wantStart("alpha", false)
	w.wantStart("beta", true)
}

// The spawn mode session is a service of one session, which ends with it.
func TestAServiceOfOneSessionStartsWithIt(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha", "beta"}, keeps(claudecheck.Yes))
	w.writeSettings("[entry]\nspawn = \"session\"\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\nspawn = \"session\"\n[[folder]]\nshort = \"beta\"\npath = \"/p/beta\"\nspawn = \"worktree\"\n")
	for _, f := range []string{core.EntryFolder, "alpha", "beta"} {
		w.restartNow(f)
	}
	w.wantStart(core.EntryFolder, false)
	w.wantStart("alpha", false)
	w.wantStart("beta", true)
}

// A version without the option would refuse to start with it.
func TestAServiceStartsWithASessionOnAVersionThatCannotKeepTheEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(claudecheck.No))
	w.wantStart(core.EntryFolder, false)
	w.wantStart("alpha", false)
}

func TestAServiceWaitsUntilItIsKnownWhatItsVersionCanDo(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(""))
	specs, _, _ := w.h.Keeper.State()
	for _, f := range []string{core.EntryFolder, "alpha"} {
		if _, ok := specs[ipc.Folder(f)]; ok {
			t.Errorf("%s has a launch spec", f)
		}
		// Nothing is wrong with its Claude Code.
		if why := w.c.Facts().WaitsFor(ipc.Folder(f)); why != launchspec.WaitsForSettings {
			t.Errorf("%s waits for %q", f, why)
		}
	}
	w.keeps = claudecheck.Yes
	w.c.Services().InvalidateSpecs()
	w.h.Settle()
	w.wantStart("alpha", true)
}

// What nothing could tell counts as there: every version from the lowest that
// nestbox runs on has it.
func TestAServiceStartsWithoutASessionWhereNothingCouldTell(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(claudecheck.Unknown))
	w.wantStart(core.EntryFolder, true)
	w.wantStart("alpha", true)
}

// Both options or neither: a version whose help lacks the one starts the service
// with a session, as one without the other does.
func TestAServiceStartsWithASessionOnAVersionWhoseHelpLacksTheOption(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, func(w *world) { w.keeps, w.options = claudecheck.Yes, []string{"--name"} })
	w.wantStart(core.EntryFolder, false)
	w.wantStart("alpha", false)
}

// What the start options need of a version, each with its setting, and the start
// options without what is lacking.
func TestWhatTheStartOptionsNeed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha", "beta")
	w.writeSettings("[blacklist]\nflags = [\"--gone\"]\n[entry]\npermission_mode = \"plan\"\nspawn = \"session\"\n",
		"[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\nenabled = false\nservice.extra_flags = [\"--one=1\", \"--two\", \"x\", \"--gone\"]\n"+
			"[[folder]]\nshort = \"beta\"\npath = \"/p/beta\"\ncreate_session = true\n")
	set := w.c.Settings()
	got := launch.Needs(set)
	if !slices.Equal(got[:len(claudecheck.Always())], claudecheck.Always()) || !slices.Equal(launch.Needs(nil), claudecheck.Always()) {
		t.Errorf("nestbox's own needs: %+v", got)
	}
	want := []claudecheck.Need{
		{Capability: "permission_mode", Item: "plan", Key: "entry.permission_mode"},
		{Capability: "start_options", Item: "--one", Key: "folder.service.extra_flags", Folder: "alpha"},
		{Capability: "start_options", Item: "--two", Key: "folder.service.extra_flags", Folder: "alpha"},
		{Capability: "keep_environment", Key: "folder.create_session", Folder: "alpha"},
		{Capability: "start_options", Item: "--no-create-session-in-dir", Key: "folder.create_session", Folder: "alpha"},
	}
	own := got[len(claudecheck.Always()):]
	if !slices.Equal(own, want) {
		t.Errorf("the settings need %+v", own)
	}
	if g := launch.Without(set, "alpha", own[2:3]); !maps.Equal(g, map[string]string{"folder.service.extra_flags": `["--one=1","--gone"]`}) {
		t.Errorf("without --two: %v", g)
	}
	if g := launch.Without(set, "alpha", own[1:3]); !maps.Equal(g, map[string]string{"folder.service.extra_flags": `["--gone"]`}) {
		t.Errorf("without both: %v", g)
	}
	if g := launch.Without(set, core.EntryFolder, own); !maps.Equal(g, map[string]string{"entry.permission_mode": ""}) {
		t.Errorf("the entry: %v", g)
	}
	if g := launch.Without(set, "beta", own); len(g) != 0 {
		t.Errorf("another folder: %v", g)
	}
}
