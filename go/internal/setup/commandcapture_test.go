package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/textfmt"
)

// captureEnv names a file the integration layer's command scenario writes
// every command line with its output to; this test writes a second file,
// the same name with "-setup" before its extension, for the commands that
// call the system service manager and so cannot run there: install, autostart on
// and off, and uninstall. Without the variable it writes nothing.
const captureEnv = "NESTBOX_CAPTURE"

// setupCapture is what the install commands printed, as a person sees it.
type setupCapture struct {
	text strings.Builder
}

var (
	setupTempPath  = regexp.MustCompile(`(/private)?(/tmp/[^\s"'<>,;)\]]*|/var/folders/[^\s"'<>,;)\]]*)`)
	setupEscape    = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
	setupEventID   = regexp.MustCompile(`\bevt-[^\s"',;:)\]]*`)
	setupEvtForm   = regexp.MustCompile(`^evt-\d+$`)
	setupDuration  = regexp.MustCompile(`\b\d+(h0m0s|h0m|m0s)\b`)
	setupCutID     = regexp.MustCompile(`\b(evt|msg|blk|chg)-[0-9A-Za-z]*\.\.\.`)
	setupErrorLine = regexp.MustCompile(`(?m)^error: `)
	// One form for one fact: a time in a text is "2026-12-16 18:38 +08:00",
	// never ISO with a T nor without its offset; a duration is in its
	// largest whole unit (60s is 1m).
	setupISOTime   = regexp.MustCompile(`\b\d{4}-\d\d-\d\dT\d\d:\d\d`)
	setupNoZone    = regexp.MustCompile(`\b\d{4}-\d\d-\d\d \d\d:\d\d(:\d\d)?(\s[^+\-\s]|\s*$|[^:\d\s.])`)
	setupWholeUnit = regexp.MustCompile(`(?:^|[\s"(=])(\d+)([sm])\b`)
	// A list the confirmation shows, one item a line, and a result line
	// that repeats an item ("Took back ..." after "take back ...").
	setupListItem = regexp.MustCompile(`(?m)^  - (\w+ back .+)$`)
	// A question on a line of its own.
	setupQuestion = regexp.MustCompile(`^[A-Z][^.]*\? \[y/N\]`)
)

// uninstallRules holds uninstall's list and last line to what is true: the
// start at boot is turned off only while it is on; without --purge the
// last line says where the records stay.
func uninstallRules(t *testing.T, out string, bootOn, purge, yes bool) {
	t.Helper()
	if named := strings.Contains(out, "turns off start at boot"); named != bootOn {
		t.Errorf("uninstall with start at boot %v says it turns it off: %v\n%s", bootOn, named, out)
	}
	if !yes {
		return
	}
	if !purge && !strings.Contains(out, "Your data is kept; run 'nestbox uninstall --purge' to delete it.") {
		t.Errorf("uninstall's last line does not say the data stays\n%s", out)
	}
	if strings.Contains(out, "data deleted") && !purge {
		t.Errorf("uninstall says nestbox is removed from the host while its data location stays\n%s", out)
	}
}

// ran records one command line of the install family and holds its output to
// the rules that hold for the output of every command. wantErr says that the
// situation staged is a failure (none is, here); the exit code of a run is 0
// when it returns no error, 1 when it does, as the command line gives it.
// given are the values and places the test gave the command; the host's
// home is its own.
func (c *setupCapture) ran(t *testing.T, m *host, line string, out string, err error, given ...string) {
	t.Helper()
	c.record(t, m, line, out, err, false, given...)
}

// refused records a run the situation staged to fail: it must return an
// error, which the command line prints as an error line, shown here after
// the output.
func (c *setupCapture) refused(t *testing.T, m *host, line string, out string, err error, given ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("nestbox %s: succeeded, want a refusal\n%s", line, out)
		return
	}
	c.record(t, m, line, out+"error: "+err.Error()+"\n", err, true, given...)
}

func (c *setupCapture) record(t *testing.T, m *host, line string, out string, err error, wantErr bool, given ...string) {
	t.Helper()
	code := 0
	if err != nil {
		code = 1
	}
	norm := func(s string) string {
		for _, h := range []string{"/private" + m.home, m.home} {
			s = strings.ReplaceAll(s, h, "<home>")
		}
		// A place the test gave is written <tmp>, and what follows it in a
		// path (a file in it) is kept.
		for _, g := range given {
			if strings.HasPrefix(g, "/tmp/") || strings.HasPrefix(g, "/var/folders/") {
				s = strings.ReplaceAll(strings.ReplaceAll(s, "/private"+g, "<tmp>"), g, "<tmp>")
			}
		}
		return setupTempPath.ReplaceAllStringFunc(s, func(p string) string {
			if strings.Contains(p, "<") {
				return p
			}
			return "<tmp>"
		})
	}
	fmt.Fprintf(&c.text, "$ nestbox %s\n%s", line, norm(strings.TrimRight(strings.ReplaceAll(out, "\r", ""), "\n")))
	if strings.TrimSpace(out) != "" {
		c.text.WriteString("\n")
	}
	fmt.Fprintf(&c.text, "[exit %d]\n\n", code)

	fail := func(format string, a ...any) {
		t.Helper()
		t.Errorf("nestbox %s: %s\n%s", line, fmt.Sprintf(format, a...), out)
	}
	// Rule: the exit code is one the situation allows: the staged runs all
	// succeed, so a returned error fails the run (exit 0 only).
	if err != nil && !wantErr {
		fail("failed: %v", err)
	}
	// Rule: a plain output has no escape codes.
	if setupEscape.MatchString(out) {
		fail("holds an escape code")
	}
	// Rule: no output is empty where the command is declared to print.
	if strings.TrimSpace(out) == "" {
		fail("the output is empty")
	}
	// Rule: no id is cut with "..."; an event id is written evt-<n>.
	if setupCutID.MatchString(out) {
		fail("an id is cut with ...")
	}
	for _, id := range setupEventID.FindAllString(out, -1) {
		if !setupEvtForm.MatchString(id) {
			fail("an event id is %q, not evt-<n>", id)
		}
	}
	// Rule: a duration is in the settings' form, with no zero tail ("3m0s").
	if d := setupDuration.FindString(out); d != "" {
		fail("a duration with a zero tail: %q", d)
	}
	// Rule: one form for one fact (times and durations).
	for _, l := range strings.Split(out, "\n") {
		if setupISOTime.MatchString(l) || setupNoZone.MatchString(l) {
			fail("a time not in the one text form: %q", l)
		}
	}
	for _, mm := range setupWholeUnit.FindAllStringSubmatch(out, -1) {
		if n, _ := strconv.Atoi(mm[1]); n > 0 && n%60 == 0 {
			fail("the duration %s%s has a larger whole unit", mm[1], mm[2])
		}
	}
	// Rule: what a confirmed list says is not printed again as a result: no
	// line names what an item of the list named.
	for _, mm := range setupListItem.FindAllStringSubmatch(out, -1) {
		what := strings.TrimSpace(strings.SplitN(mm[1], " back ", 2)[1])
		what = strings.TrimSuffix(what, " that install wrote")
		if strings.Count(out, what) > 1 {
			fail("the list's item %q is said again", what)
		}
	}
	// Rule: no line ends in a colon with nothing under it, and a [y/N]
	// ends a statement only when the statement is one line; after a list
	// the question is a line of its own.
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i, l := range lines {
		if strings.HasSuffix(strings.TrimRight(l, " "), ":") && (i+1 == len(lines) || !strings.HasPrefix(lines[i+1], "  ")) {
			fail("a line ends in a colon with nothing after it: %q", l)
		}
		if strings.Contains(l, "[y/N]") && i > 0 && strings.HasPrefix(lines[i-1], "  ") && !setupQuestion.MatchString(l) {
			fail("[y/N] ends a statement of several lines: %q", l)
		}
	}
	// Rule: an error is not on standard output as a line of its own kind.
	if setupErrorLine.MatchString(out) && err == nil {
		fail("an error line in the output of a run that succeeded")
	}
	// Rule: no output holds a temporary path of the test, other than under
	// the host's own home and a value the test gave.
	for _, p := range setupTempPath.FindAllString(strings.ReplaceAll(out, textfmt.ShellPath(m.home), "~"), -1) {
		p = strings.TrimPrefix(p, "/private")
		ok := strings.HasPrefix(p, strings.TrimPrefix(m.home, "/private"))
		for _, g := range given {
			ok = ok || (g != "" && strings.HasPrefix(p, strings.TrimPrefix(g, "/private")))
		}
		if !ok {
			fail("the output names a temporary path of the test: %q", p)
		}
	}
}

func (c *setupCapture) finish(t *testing.T) {
	t.Helper()
	path := os.Getenv(captureEnv)
	if path == "" {
		return
	}
	ext := filepath.Ext(path)
	path = strings.TrimSuffix(path, ext) + "-setup" + ext
	head := "nestbox output capture of the install family, run in-process by the setup package's own test\n" +
		"(a fake system service manager that records its calls, a fake release site, a stub Claude Code and a stub warden).\n" +
		"Lines starting '$ nestbox' are command lines, '[exit n]' their exit codes (1 when the step returned an error);\n" +
		"both streams in the order a terminal shows them, a typed answer after its question.\n" +
		"Temporary paths are written <home> and <tmp>.\n\n"
	if err := os.WriteFile(path, []byte(head+c.text.String()), 0o644); err != nil {
		t.Errorf("writing the capture: %v", err)
	}
}

// answered writes a typed answer after the question, as a terminal echoes
// it with its Enter.
func answered(out, answer string) string {
	return strings.Replace(out, "[y/N] ", "[y/N] "+answer+"\n", 1)
}

// captureHost is a macOS host named studio, the name its addresses
// show.
func captureHost(t *testing.T, env layout.Env) *host {
	m := newHost(t, env)
	m.cfg.HostName = "studio"
	return m
}

// TestEveryInstallCommandIsRunAndItsOutputCaptured runs the commands that call
// the system service manager (install, autostart on and off, uninstall) on hosts
// with a fake one, and plugin full and off with a stand-in Claude Code: a
// first install, a rerun, autostart on and off, plugin full and off,
// uninstall answered no and answered yes, uninstall --purge, and install
// --entry with its question, a refused rerun and a purge. The
// integration layer's command scenario counts these commands as covered only
// while this test exists.
//
//gate:slow four hosts installed in one test, each recording and fsyncing its steps; the time follows the host's load
func TestEveryInstallCommandIsRunAndItsOutputCaptured(t *testing.T) {
	t.Parallel()
	var c setupCapture

	m := captureHost(t, layout.MacOS)
	c.ran(t, m, "install", installShown(t, m), nil, m.self)
	again := installShown(t, m)
	c.ran(t, m, "install  (run again)", again, nil, m.self)
	if !strings.HasPrefix(m.out.String(), "nestbox is already installed. ") || strings.Contains(again, "Next:") {
		t.Errorf("a rerun that changes nothing does not say nestbox is already installed\n%s", again)
	}
	out, err := m.autostart(true)
	c.ran(t, m, "autostart on", out, err)
	out, err = m.uninstall(UninstallOptions{}, "n")
	c.ran(t, m, "uninstall  (start at boot on; answered no)", answered(out, "n"), err)
	uninstallRules(t, out, true, false, false)
	out, err = m.autostart(false)
	c.ran(t, m, "autostart off", out, err)
	m.claude.settings = m.lay.UserSettings()
	out, err = m.handPlugin(true, false, "y")
	c.ran(t, m, "plugin full  (answered yes)", answered(out, "y"), err)
	out, err = m.handPlugin(false, false, "y")
	c.ran(t, m, "plugin off  (answered yes)", answered(out, "y"), err)
	out, err = m.uninstall(UninstallOptions{}, "n")
	c.ran(t, m, "uninstall  (answered no)", answered(out, "n"), err)
	uninstallRules(t, out, false, false, false)
	out, err = m.uninstall(UninstallOptions{}, "y")
	c.ran(t, m, "uninstall  (answered yes)", answered(out, "y"), err)
	uninstallRules(t, out, false, false, true)

	p := captureHost(t, layout.MacOS)
	c.ran(t, p, "install", installShown(t, p), nil, p.self)
	out, err = p.uninstall(UninstallOptions{Purge: true}, "y")
	c.ran(t, p, "uninstall --purge  (answered yes)", answered(out, "y"), err)

	// --entry: a folder with files of its own and a CLAUDE.md, answered no;
	// a rerun with another place; uninstall --purge of a folder nestbox did
	// not create. A second such folder answered yes.
	e := captureHost(t, layout.MacOS)
	dir := place(t, map[string]string{"notes.txt": "mine\n", "CLAUDE.md": "mine\n"})
	e.withEntry(dir)
	e.answering("n")
	c.ran(t, e, "install --entry "+dir+"  (not empty, its own CLAUDE.md; answered no)", answered(installShown(t, e), "n"), nil, e.self, dir)
	other := place(t, nil)
	e.cfg.Entry = other
	err = e.run()
	c.refused(t, e, "install --entry "+other+"  (run again with another place)", e.out.String()+e.warn.String(), err, e.self, dir, other)
	out, err = e.uninstall(UninstallOptions{Purge: true}, "y")
	c.ran(t, e, "uninstall --purge  (an entry folder nestbox did not create; answered yes)", answered(out, "y"), err, dir)
	y := captureHost(t, layout.MacOS)
	ydir := place(t, map[string]string{"CLAUDE.md": "mine\n"})
	y.withEntry(ydir)
	y.answering("y")
	c.ran(t, y, "install --entry "+ydir+"  (its own CLAUDE.md; answered yes)", answered(installShown(t, y), "y"), nil, y.self, ydir)

	l := captureHost(t, layout.Linux)
	c.ran(t, l, "install  (Linux)", installShown(t, l), nil, l.self)
	out, err = l.autostart(true)
	c.ran(t, l, "autostart on  (Linux)", out, err)

	c.finish(t)
}
