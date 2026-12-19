package cli

import (
	"strings"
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
		if got := shortForm(command{Command: decl.Command{Synopsis: syn}}); got != want {
			t.Errorf("%s: %q, want %q", syn, got, want)
		}
	}
	if got := shownForm("nestbox settings claude-set <key_path> [<value>]"); got != "nestbox settings claude-set <key path> [<value>]" {
		t.Errorf("the usage form %q", got)
	}
}

// The help of a command that heads others says which of them take options of
// their own, and where those are.
func TestACommandsHelpMarksTheCommandsUnderItThatTakeOptions(t *testing.T) {
	d := decl.New("test")
	d.Noun("things", "Things.")
	d.Op(decl.Op{Name: "things", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	cmd := func(name, synopsis string, flags ...decl.Flag) decl.Command {
		return decl.Command{Name: name, Synopsis: "nestbox " + synopsis, Kind: decl.CommandQuery, Op: "things", Group: "t",
			Brief: "do " + name, Help: "Do " + name + ".", Flags: flags}
	}
	d.Command(cmd("things", "things [--all]", decl.Flag{Name: "all", Doc: "every one"}),
		cmd("things run", "things run <id> [--now]", decl.Flag{Name: "now", Doc: "at once"}), cmd("things stop", "things stop"))
	res := runWith(t, nil, []*decl.Decl{d}, false, nil, nil, "things", "--help")
	contains(t, "help", res.out, "\n  things  do things\n", "\n  things run <id> [options]  ", "\n  things stop  do things stop\n",
		"\n\nRun 'nestbox help <command>' for more about a command.\n")
	if res = runWith(t, nil, []*decl.Decl{d}, false, nil, nil, "things", "stop", "--help"); res.code != 0 ||
		!strings.Contains(res.out, "Usage: nestbox things stop\n") || strings.Contains(res.out, "nestbox help <command>") {
		t.Errorf("a command that heads none gives its own help and points at no others: exit %d\n%s", res.code, res.out)
	}
}
