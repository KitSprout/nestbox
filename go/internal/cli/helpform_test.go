package cli

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
)

// The help of a command that heads others says which of them take options of
// their own, and where those are.
func TestACommandsHelpMarksTheCommandsUnderItThatTakeOptions(t *testing.T) {
	t.Parallel()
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
