package console

import (
	"testing"

	"nestbox/internal/decl"
)

// help all writes each command's form without its options, an alternative
// that is an option included, and an argument's name in words as the
// command's help and usage line write it.
func TestHelpAllWritesAFormWithoutItsOptionsAndArgumentsInWords(t *testing.T) {
	for syn, want := range map[string]string{
		"nestbox backup restore <address-or-id> | --folder <name> [--to <path>]": "backup restore <address-or-id>",
		"nestbox settings claude-set <key_path> [<value>] [--user | --entry]":    "settings claude-set <key path> [<value>]",
		"nestbox expire <name> [<time> <action>] [--cancel]":                     "expire <name> [<time> <action>]",
	} {
		if got := ShortForm(Command{Command: decl.Command{Synopsis: syn}}); got != want {
			t.Errorf("%s: %q, want %q", syn, got, want)
		}
	}
	if got := ShownForm("nestbox settings claude-set <key_path> [<value>]"); got != "nestbox settings claude-set <key path> [<value>]" {
		t.Errorf("the usage form %q", got)
	}
}
