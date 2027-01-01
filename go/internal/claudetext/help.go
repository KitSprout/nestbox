package claudetext

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"nestbox/internal/pattern"
)

// Help is what a help of Claude Code lists: the options it defines, the
// permission modes of --permission-mode, in its order, and the commands.
type Help struct {
	options         map[string]bool
	PermissionModes []string
	Commands        []string
	// ServiceInstall says that it is the help of claude daemon and offers to install
	// Claude Code's own service.
	ServiceInstall bool
	// Plugins says that it is the help of claude plugin and lists the commands that add
	// a plugin of a marketplace, turn it on and off and take it out again.
	Plugins bool
}

// Has reports whether the help defines the option opt ("--spawn", "-c").
func (h Help) Has(opt string) bool { return h.options[opt] }

// optionName is what an option looks like. A line of a description can begin
// with a dash too, and what it begins with is then taken for an option by Has.
var optionName = pattern.Late(`^--?[A-Za-z][A-Za-z0-9-]*$`)

// Options lists the options the help defines, sorted.
func (h Help) Options() []string {
	out := make([]string, 0, len(h.options))
	for o := range h.options {
		if optionName().MatchString(o) {
			out = append(out, o)
		}
	}
	sort.Strings(out)
	return out
}

// Missing lists the options of want the help does not define, in want's
// order.
func (h Help) Missing(want []string) []string {
	var out []string
	for _, o := range want {
		if !h.options[o] {
			out = append(out, o)
		}
	}
	return out
}

// ParseHelp reads a help text.
func ParseHelp(text string) Help {
	modes, _ := permissionModes(text)
	return Help{options: helpOptions(text), PermissionModes: modes, Commands: ParseCommands(text), ServiceInstall: serviceInstall(text), Plugins: pluginCommands(text)}
}

// helpOptions collects the options a help text defines: the leading
// dash-words of lines that start with a dash ("-c, --continue" gives both,
// "--debug[=<filter>]" gives --debug, "--[no-]chrome" gives --chrome and
// --no-chrome), not options merely mentioned in descriptions.
func helpOptions(help string) map[string]bool {
	opts := map[string]bool{}
	for _, line := range strings.Split(help, "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "-") {
			continue
		}
		for _, f := range strings.Fields(t) {
			f = strings.TrimSuffix(f, ",")
			if !strings.HasPrefix(f, "-") {
				break
			}
			if rest, ok := strings.CutPrefix(f, "--[no-]"); ok {
				f = "--" + rest
				opts["--no-"+cutValue(rest)] = true
			}
			opts[cutValue(f)] = true
		}
	}
	return opts
}

// cutValue drops a value placeholder from an option word.
func cutValue(f string) string {
	if i := strings.IndexAny(f, "=[<"); i > 0 {
		return f[:i]
	}
	return f
}

// permissionModes reads the modes listed in the --permission-mode
// description: the first parenthesized, comma-separated list of plain words
// on its line or the indented lines after it ("(acceptEdits, auto,
// bypassPermissions, default, dontAsk, plan)"; a "choices:" prefix and
// quotes are also understood).
func permissionModes(help string) ([]string, error) {
	lines := strings.Split(help, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "--permission-mode") {
			continue
		}
		text := t
		for _, next := range lines[i+1:] {
			n := strings.TrimSpace(next)
			if n == "" || strings.HasPrefix(n, "-") {
				break
			}
			text += " " + n
		}
		for rest := text; ; {
			open := strings.IndexByte(rest, '(')
			if open < 0 {
				break
			}
			end := strings.IndexByte(rest[open:], ')')
			if end < 0 {
				break
			}
			if modes := wordList(rest[open+1 : open+end]); len(modes) >= 2 {
				return modes, nil
			}
			rest = rest[open+end+1:]
		}
		return nil, errors.New("remote-control --help lists no permission modes for --permission-mode")
	}
	return nil, fmt.Errorf("remote-control --help has no --permission-mode line")
}

// wordList splits "a, b, c" (or `choices: "a", "b"`) into plain words; nil
// when any item is not a plain word.
func wordList(s string) []string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "choices:")
	var words []string
	for _, p := range strings.Split(s, ",") {
		w := strings.Trim(strings.TrimSpace(p), `"'`)
		if w == "" {
			return nil
		}
		for i, r := range w {
			ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && (r >= '0' && r <= '9' || r == '-' || r == '_')
			if !ok {
				return nil
			}
		}
		words = append(words, w)
	}
	return words
}

// The help of claude daemon: how it begins, and what it says in a version that does
// not install the service.
const (
	daemonUsage    = "Usage: claude daemon"
	installOff     = "Service install is disabled"
	installCommand = "install"
)

// serviceInstall reads it: the command install is listed, and not said to be off.
func serviceInstall(text string) bool {
	if !strings.Contains(text, daemonUsage) || strings.Contains(text, installOff) {
		return false
	}
	for _, line := range strings.Split(text, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == installCommand && strings.HasPrefix(line, " ") {
			return true
		}
	}
	return false
}

// pluginUsage begins the help of claude plugin.
const pluginUsage = "Usage: claude plugin"

// pluginCommands reads it: each command by which nestbox changes a plugin is listed.
func pluginCommands(text string) bool {
	if !strings.Contains(text, pluginUsage) {
		return false
	}
	listed := ParseCommands(text)
	return !slices.ContainsFunc([]string{"marketplace", "install", "uninstall", "enable", "disable"},
		func(c string) bool { return !slices.Contains(listed, c) })
}
