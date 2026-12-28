package claudetext_test

import (
	"slices"
	"strings"
	"testing"

	. "nestbox/internal/claudetext"
	"nestbox/internal/fakeclaude"
)

// listed are the names of the commands in the help of the stand-in.
var listed = []string{"accept-program", "agents", "attach", "auth", "auto-mode", "doctor", "gateway", "import", "install",
	"kill", "logs", "mcp", "plugin", "plugins", "purge", "respawn", "rm", "setup-token", "stop", "ultrareview", "update", "upgrade"}

func claudeHelp() string { return string(fakeclaude.CheckOutput("--help")) }

func TestTheCommandsOfTheHelpAreRead(t *testing.T) {
	t.Parallel()
	if got := ParseCommands(claudeHelp()); !slices.Equal(got, listed) {
		t.Errorf("read %q", got)
	}
	all := slices.Sorted(slices.Values(append(slices.Clone(listed), "bridge", "daemon", "edit-memory-settings", "project", "rc", "remote",
		"remote-control", "sandbox", "self-hosted-agent-proxy", "self-hosted-runner", "sync", "workspace-trust")))
	if !slices.Equal(CommandNames, all) {
		t.Errorf("the built-in list %q, want %q", CommandNames, all)
	}
}

func TestOnlyWhatACommandsSectionListsIsAName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ what, help, want string }{
		{"a command", "Commands:\n  mcp  Manage servers\n", "mcp"},
		{"aliases", "Commands:\n  stop|kill <id>  Stop it\n  update|upgrade\n      Look for updates\n", "kill stop update upgrade"},
		{"arguments", "Commands:\n  a <x|y>  one\n  b [options] [source]  two\n  c <id> [more]  three\n", "a b c"},
		{"the description below", "Commands:\n  accept-program [path]\n      Let it run\n  mcp\n\tservers\n", "accept-program"},
		{"CR LF", "Commands:\r\n  mcp  servers\r\n  rm <id>\r\n      remove\r\n", "mcp rm"},
		{"colours", "\x1b[1mCommands:\x1b[0m\n  \x1b[36mmcp\x1b[39m  servers\n", "mcp"},
		{"another heading", "Session commands:\n  attach <id>  open\n", "attach"},
		{"capitals in the heading", "COMMANDS:\n  attach <id>  open\n", "attach"},
		{"two sections", "Commands:\n  b  two\n  mcp  one\nMore commands:\n    a  three\n    mcp  again\n", "a b mcp"},
		{"other sections", "Options:\n  verbose  not one\nCommands:\n  mcp  servers\nExamples:\n  rm  not one\n", "mcp"},
		{"lines at the margin", "Commands:\n\nsee also below\n  mcp  servers\n\n  rm  remove\n", "mcp rm"},
		{"no commands", "Usage: claude\nOptions:\n  -p, --print  print\n", ""},
		{"nothing", "", ""},
		{"a line cut short", "Commands:\n  mcp  servers\n  accept-program [pa\nth]  Let it run\n  plugin|plu\ngins  Manage\n", "mcp"},
		{"wrapped descriptions", "Commands:\n  attach <id>  Open it,\n      too\n  too\n  rm <id>  Remove it\n", "attach rm"},
		{"a command of a command", "Commands:\n  claude mcp list  text\n  mcp list  text\n  mcp  servers\n", "mcp"},
		{"one space", "Commands:\n  mcp servers\n", ""},
		{"capitals", "Commands:\n  Mcp  servers\n  MCP  servers\n  mCp  servers\n", ""},
		{"slash commands", "Slash commands:\n  help  Show help\nCommands:\n  mcp  servers\n", "mcp"},
		{"groups", "Commands:\n  session\n    attach <id>  open\n    rm <id>  remove\n  mcp  servers\n", "mcp"},
		{"text behind the section", "Commands:\n  mcp  servers\n\nRun one with --help for more.\n  fix  a word\n", "mcp"},
		{"no description", "Commands:\n  frob\n  mcp  servers\n", "mcp"},
		{"not names", "Commands:\n  -p  print\n  1st  one\n  a|  two\n  |b  three\n  c,d  four\n", ""},
		{"tabs for the indentation", "Commands:\n\tmcp  servers\n\t\tdeeper  no\n  rm  other\n", "mcp"},
		{"a tab before the description", "Commands:\n  mcp\tservers\n  rm  remove\n", "rm"},
		{"the first line's indentation", "Commands:\n      a wrapped text\n  mcp  servers\n", ""},
	} {
		if got := strings.Join(ParseCommands(c.help), " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}

// Every option of the help takes of the words after it what its placeholder
// shows, which is told by what is then taken for the command.
func TestTheOptionsOfTheHelpTakeWhatTheirPlaceholdersShow(t *testing.T) {
	t.Parallel()
	// Whether mcp is the command behind the option and these words.
	behind := map[string]func(string) bool{}
	for words := range map[string]bool{"": true, "x": true, "x y": true, "-unknown": true} {
		behind[words] = func(o string) bool {
			return RunsCommand(slices.Concat([]string{o}, strings.Fields(words), []string{"mcp"}), []string{"mcp"})
		}
	}
	shapes := map[string]map[string]bool{
		"":    {"": true, "x": false, "x y": false, "-unknown": false},
		"<>":  {"": false, "x": true, "x y": false, "-unknown": true},
		"[]":  {"": false, "x": true, "x y": false, "-unknown": false},
		"...": {"": false, "x": false, "x y": false, "-unknown": false},
	}
	seen := 0
	_, options, _ := strings.Cut(claudeHelp(), "\nOptions:\n")
	options, _, _ = strings.Cut(options, "\nCommands:\n")
	for _, line := range strings.Split(options, "\n") {
		if !strings.HasPrefix(line, "  -") {
			continue
		}
		spec, _, _ := strings.Cut(strings.TrimSpace(line), "  ")
		shape := ""
		switch {
		case strings.Contains(spec, "...>"):
			shape = "..."
		case strings.Contains(spec, "<"):
			shape = "<>"
		case strings.Contains(spec, "["):
			shape = "[]"
		}
		for _, f := range strings.Fields(spec) {
			if !strings.HasPrefix(f, "-") {
				break
			}
			o := strings.TrimSuffix(f, ",")
			seen++
			for words, want := range shapes[shape] {
				if got := behind[words](o); got != want {
					t.Errorf("%s %q before mcp: command %v, want %v", o, words, got, want)
				}
			}
			if !RunsCommand([]string{o + "=v", "mcp"}, []string{"mcp"}) {
				t.Errorf("%s=v mcp: no command", o)
			}
		}
	}
	if seen < 70 {
		t.Errorf("%d options read from the help", seen)
	}
}

// What the real program runs behind an option, by the help it then prints.
func TestTheCommandsBehindAnOption(t *testing.T) {
	t.Parallel()
	want := []string{"accept-program", "agents", "auth", "auto-mode", "doctor", "edit-memory-settings", "gateway", "import", "install",
		"mcp", "plugin", "plugins", "project", "purge", "rc", "remote-control", "sandbox", "setup-token", "ultrareview", "update",
		"upgrade", "workspace-trust"}
	var got []string
	for _, n := range CommandNames {
		if RunsCommand([]string{"--model", "opus", n}, CommandNames) {
			got = append(got, n)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestWhichArgumentsRunACommand(t *testing.T) {
	t.Parallel()
	names := append([]string{"frob"}, CommandNames...)
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"mcp"}, true},
		{[]string{"mcp", "list"}, true},
		{[]string{"fix", "mcp"}, false},
		{[]string{"mcp is slow"}, false},
		{[]string{"--model", "opus", "mcp", "list"}, true},
		{[]string{"--verbose", "mcp", "list"}, true},
		{[]string{"--model=opus", "mcp", "list"}, true},
		{[]string{"-c", "mcp", "list"}, true},
		{[]string{"--add-dir", "/tmp", "--verbose", "mcp", "list"}, true},
		{[]string{"--debug", "mcp", "list"}, false},
		{[]string{"--remote-control", "mcp", "list"}, false},
		{[]string{"--rc", "mcp", "list"}, false},
		{[]string{"--add-dir", "/tmp", "mcp", "list"}, false},
		{[]string{"--max-turns", "3", "mcp"}, true},
		{[]string{"--unknown", "mcp"}, false},
		{[]string{"-cp", "mcp"}, false},
		{[]string{"--", "mcp"}, false},
		{[]string{"-", "mcp"}, false},
		{[]string{"--model"}, false},
		{[]string{"--debug"}, false},
		{[]string{"--add-dir"}, false},
		{[]string{"--verbose", "-c", "--model", "opus", "--debug", "api", "doctor"}, true},
		{[]string{"--model", "mcp", "hello"}, false},
		{[]string{"frob"}, true},
		{[]string{"--verbose", "frob"}, false},
		{[]string{"stop", "12"}, true},
		{[]string{"--model", "opus", "stop"}, false},
		{[]string{"-c", "logs", "look", "odd"}, false},
		{[]string{"--verbose", "sync", "the", "files"}, false},
	} {
		if got := RunsCommand(c.args, names); got != c.want {
			t.Errorf("%q: %v", c.args, got)
		}
	}
}
