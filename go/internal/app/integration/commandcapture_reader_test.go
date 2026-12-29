package integration

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/app"
	"nestbox/internal/decl"
)

// The rules below hold what a person reads to what it is for: no internal
// name as prose, a folder change's result naming the folder, a list's free
// text never cut to nothing, a next step naming a list that shows names of
// the form refused, and the short statement of a terminal change. Each is
// stated where it is checked.

// internalOps are the declared operation names a person never needs to read:
// the ones with an underscore that are not also an event code or a tool
// name, which outputs show on purpose.
func internalOps() []string {
	shown := map[string]bool{}
	var ops []string
	for _, d := range app.Declarations() {
		for _, c := range d.Codes() {
			shown[c.Name()] = true
		}
		for _, t := range d.Tools() {
			shown[t.Name] = true
		}
	}
	for _, d := range app.Declarations() {
		for _, o := range d.Ops() {
			if strings.Contains(o.Name, "_") && !shown[o.Name] {
				ops = append(ops, o.Name)
			}
		}
	}
	return ops
}

// internalNames finds an operation name in an output, as a whole word. The
// logs and the timings name operations on purpose and are not read.
func internalNames(ops []string, args []string, shown string) []string {
	if len(args) > 0 && (args[0] == "logs" || args[0] == "diag" && len(args) > 1 && args[1] == "perf") {
		return nil
	}
	var bad []string
	for _, op := range ops {
		if regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(op) + `($|[^\w])`).MatchString(shown) {
			bad = append(bad, fmt.Sprintf("the internal operation name %s is printed", op))
		}
	}
	return bad
}

// folderChanges are the commands that change one folder, by the place of
// its short name among their arguments.
var folderChanges = map[string]bool{"enable": true, "disable": true, "remove": true, "expire": true, "restart": true, "add": true}

// folderOfRun is the short name a folder change's run names: its first
// argument, or for add the --name value or the path's last element.
func folderOfRun(args []string) string {
	if len(args) < 2 || args[1] == "--all" {
		return ""
	}
	if args[0] != "add" {
		return args[1]
	}
	if i := slices.Index(args, "--name"); i > 0 && i+1 < len(args) {
		return args[i+1]
	}
	return filepath.Base(args[1])
}

// resultNamesFolder checks that the last line of a successful text run of a
// folder change names the folder.
func resultNamesFolder(args []string, res result, isJSON bool) []string {
	if len(args) == 0 || !folderChanges[args[0]] || isJSON || res.code != 0 {
		return nil
	}
	short := folderOfRun(args)
	if short == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(stripEscapes(res.stdout+res.stderr), "\n"), "\n")
	last := lines[len(lines)-1]
	if !regexp.MustCompile(`\b` + regexp.QuoteMeta(short) + `\b`).MatchString(last) {
		return []string{fmt.Sprintf("the result line %q does not name the folder %s", last, short)}
	}
	return nil
}

var (
	// reListsThem is a next step that names a list: "...; nestbox changes
	// lists them."
	reListsThem = regexp.MustCompile(`(nestbox [a-z][a-z -]*?) lists (?:them|the [a-z]+)`)
	reIDShape   = regexp.MustCompile(`^(chg|msg|blk|evt)-`)
)

// shapeOf is the form of a name: an id's prefix, or "name" for a bare word.
func shapeOf(name string) string {
	if m := reIDShape.FindStringSubmatch(name); m != nil {
		return m[1] + "-"
	}
	return "name"
}

// listShows says whether a list's output holds a name of the shape in its
// first column.
func listShows(out, shape string) bool {
	for _, l := range strings.Split(out, "\n")[1:] {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		switch {
		case shape != "name" && strings.HasPrefix(f[0], shape):
			return true
		case shape == "name" && regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`).MatchString(f[0]):
			return true
		}
	}
	return false
}

// nextStepShapes checks that an error naming a list to look a refused name
// up in names a list that shows names of that form: the run's first argument
// after the command's words that is not an option is the refused name, and
// the list's output is the plain run of the same command in this capture.
func nextStepShapes(plainOut map[string]string, c *decl.Command, args []string, res result) []string {
	if res.code == 0 || c == nil {
		return nil
	}
	m := reListsThem.FindStringSubmatch(stripEscapes(res.stdout + res.stderr))
	if m == nil {
		return nil
	}
	refused := ""
	for _, a := range args[min(len(strings.Fields(c.Name)), len(args)):] {
		if !strings.HasPrefix(a, "-") {
			refused = a
			break
		}
	}
	out, ok := plainOut[strings.TrimPrefix(m[1], "nestbox ")]
	if refused == "" || !ok {
		return nil
	}
	if shape := shapeOf(refused); !listShows(out, shape) {
		return []string{fmt.Sprintf("the next step %q names a list that shows no name of the form of %q", m[0], refused)}
	}
	return nil
}

var reChangeID = regexp.MustCompile(`\bchg-[0-9A-Za-z<>]+`)

// statementRules checks the statement a terminal change shows before its
// question: it ends in [y/N], has no "Source: the terminal" line, not the id
// of the change asked about (the one the result line names; a revert names
// the change it undoes), and below its summary, after an empty line, at most
// eight rows (one wrapped at the window continues indented), none of them in the
// manner of a difference.
func statementRules(args []string, term bool, shown string) []string {
	if !term {
		return nil
	}
	shown = stripEscapes(shown)
	i := strings.Index(shown, "[y/N]")
	if i < 0 {
		if strings.Contains(shown, "Type ") && strings.Contains(shown, "to confirm") {
			return []string{"a terminal change asks for a typed code"}
		}
		return nil
	}
	var bad []string
	before := strings.TrimRight(shown[:i], " ")
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(before), "\n") {
		// The question on a line of its own is not a line of the statement.
		if !strings.HasPrefix(l, " ") && !strings.HasSuffix(l, "?") {
			lines = append(lines, l)
		}
	}
	if strings.Contains(before, "Source: the terminal") {
		bad = append(bad, "the statement names the terminal as its source")
	}
	if id := reChangeID.FindString(shown[i:]); id != "" && strings.Contains(before, id) {
		bad = append(bad, "the statement names the change id "+id+" before the answer")
	}
	// An extension is shown whole, and its settings are asked, before the
	// one yes or no.
	extension := len(args) > 1 && args[0] == "extensions" && (args[1] == "add" || args[1] == "set")
	if extension {
		return bad
	}
	if len(lines) > 10 {
		bad = append(bad, fmt.Sprintf("the statement takes %d lines", len(lines)))
	}
	// The commands that ask about a change; install and uninstall ask in words of their own.
	change := len(args) > 0 && slices.Contains([]string{"add", "remove", "enable", "disable", "expire", "settings", "changes", "inbox", "blocked", "backup"}, args[0])
	if change && len(lines) > 1 && lines[1] != "" && !strings.HasPrefix(lines[1], "Asked by ") {
		bad = append(bad, "the statement's summary does not stand alone")
	}
	for _, l := range lines {
		if l != "" && strings.Contains("+-{}", l[:1]) {
			bad = append(bad, "the statement shows a changed line: "+l)
		}
	}
	return bad
}

// TestTheReaderRulesCatchWhatTheyAreMadeFor holds each rule above to a good
// and a bad sample.
func TestTheReaderRulesCatchWhatTheyAreMadeFor(t *testing.T) {
	ops := []string{"changes_statement"}
	if len(internalNames(ops, []string{"events"}, "The change request changes_statement was refused")) != 1 ||
		len(internalNames(ops, []string{"events"}, "nestbox changes confirm was refused")) != 0 ||
		len(internalNames(ops, []string{"logs"}, "op=changes_statement")) != 0 {
		t.Error("the internal name rule")
	}
	ok := result{stdout: "Enable docs: its service starts again now. [y/N] y\nApplied change chg-AB12: docs is enabled and online.\n"}
	if len(resultNamesFolder([]string{"enable", "docs"}, ok, false)) != 0 ||
		len(resultNamesFolder([]string{"enable", "docs"}, result{stdout: "Applied: change chg-AB12.\n"}, false)) != 1 ||
		len(resultNamesFolder([]string{"add", "/x/notes"}, result{stdout: "Applied change chg-A: notes was added and is online.\n"}, false)) != 0 {
		t.Error("the folder result rule")
	}
	plain := map[string]string{"sessions --all": "ADDRESS  ID\nstudio/web/1  pid:1\n", "changes": "ID  STATE\nchg-AB12  applied\n"}
	restore, show := &decl.Command{Name: "backup restore"}, &decl.Command{Name: "changes show"}
	if len(nextStepShapes(plain, restore, []string{"backup", "restore", "nosuch"}, result{code: 1,
		stderr: "error: The backups hold no files of session nosuch; nestbox sessions --all lists the sessions.\n"})) != 1 ||
		len(nextStepShapes(plain, show, []string{"changes", "show", "chg-nosuch"}, result{code: 1,
			stderr: "error: No change chg-nosuch; nestbox changes lists them.\n"})) != 0 {
		t.Error("the next step rule")
	}
	if len(statementRules([]string{"enable", "docs"}, true, "Enable docs: its service starts again now. [y/N] y\n")) != 0 ||
		len(statementRules([]string{"enable", "docs"}, true, "Change chg-AB12\nTarget: folder docs\nSource: the terminal\nTakes effect: at once\n[y/N] y\nApplied: change chg-AB12.")) != 3 ||
		len(statementRules([]string{"changes", "revert"}, true, "Set x, undoing chg-AAAA.\n\nValue now: y\nContinue? [y/N] y\nApplied: change chg-BBBB.")) != 0 ||
		len(statementRules([]string{"add", "x"}, true, "Add a long\n  wrapped line.\n\nTrust: x\nExpires: y\nContinue? [y/N] ")) != 0 ||
		len(statementRules([]string{"enable", "docs"}, true, "Type AB12 to confirm (press Enter to cancel): ")) != 1 ||
		len(statementRules([]string{"settings", "claude-set"}, true, "Set x in f.\n+{\n+ a\n+}\n[y/N] ")) != 4 {
		t.Error("the statement rule")
	}
}
