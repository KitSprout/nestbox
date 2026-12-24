package launch_test

import (
	"testing"

	"nestbox/internal/core"
)

func keeps(yes *bool) func(*world) { return func(w *world) { w.keeps = yes } }

var yes = true

func startsWithNone(args []string) (noFirst, keepsEnv bool) {
	return hasArg(args, "--no-create-session-in-dir"), hasArg(args, "--keep-environment")
}

// Both options or neither: with the first alone Claude Code archives the
// service's sessions whenever it stops.
func TestTheEntryStartsWithoutASessionAndKeepsItsEnvironmentAndAFolderDoesNot(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(&yes))
	if a, b := startsWithNone(w.spec(core.EntryFolder).Args); !a || !b {
		t.Errorf("entry args %q", w.spec(core.EntryFolder).Args)
	}
	if a, b := startsWithNone(w.spec("alpha").Args); a || b {
		t.Errorf("alpha args %q", w.spec("alpha").Args)
	}
}

func TestTheEntryStartsWithASessionWhenTheSettingSaysSo(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(&yes))
	w.writeSettings("[entry]\ncreate_session = true\n", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n")
	w.restartNow(core.EntryFolder)
	if a, b := startsWithNone(w.spec(core.EntryFolder).Args); a || b {
		t.Errorf("entry args %q", w.spec(core.EntryFolder).Args)
	}
}

// A version without the option would refuse to start with it.
func TestTheEntryStartsWithASessionOnAVersionThatCannotKeepTheEnvironment(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(new(bool)))
	if a, b := startsWithNone(w.spec(core.EntryFolder).Args); a || b {
		t.Errorf("entry args %q", w.spec(core.EntryFolder).Args)
	}
}

func TestTheEntryWaitsUntilItIsKnownWhatItsVersionCanDoAndAFolderDoesNot(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"alpha"}, keeps(nil))
	specs, _, _ := w.h.Keeper.State()
	if _, ok := specs[core.EntryFolder]; ok {
		t.Error("the entry has a launch spec")
	}
	if _, ok := specs["alpha"]; !ok {
		t.Error("alpha has none")
	}
}
