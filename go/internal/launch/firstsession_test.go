package launch_test

import (
	"testing"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/ipc"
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
