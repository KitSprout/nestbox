package launch

import (
	"reflect"
	"testing"
)

func TestExtraFlagsDropTheBlacklistAndTheOwnOptionsWithTheirValues(t *testing.T) {
	t.Parallel()
	got := extraFlags([]string{"--verbose", "--settings", "/x/s.json", "--chrome", "--spawn=worktree",
		"--debug", "api", "--bad"}, []string{"--bad", "--debug"})
	if want := []string{"--verbose", "--chrome"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("flags %q, want %q", got, want)
	}
}

// The permission mode keys say what they set in Claude Code's own term and
// what holds when they are unset: permissions.defaultMode as the levels
// combine it, not the user settings' alone.
func TestThePermissionModeKeysSayWhatHoldsWhenUnset(t *testing.T) {
	if d := keyFolderMode.Doc(); d != "The service's permission mode, as --permission-mode; unset: permissions.defaultMode in effect." {
		t.Errorf("folder.permission_mode: %q", d)
	}
	if d := keyEntryMode.Doc(); d != "The entry's permission mode, as folder.permission_mode." {
		t.Errorf("entry.permission_mode: %q", d)
	}
}
