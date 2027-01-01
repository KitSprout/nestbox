package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"nestbox/internal/app"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/fakerelease"
)

// captureEnv names a file the scenario writes every command line it ran, with
// its complete output and exit code, so a reviewer can read all outputs after
// any change. Without it the scenario writes nothing. The setup package's own
// test writes a second file, the same name with "-setup" before its extension.
const captureEnv = "NESTBOX_CAPTURE"

// capRun is one run of a declared command form.
type capRun struct {
	// args are the words after nestbox, worked out when the run starts (an
	// id of the staged host is known only then).
	args func(s *capStage) []string
	// term runs the command on a pseudo-terminal, as a person at the host
	// does: change commands ask for their code there, and the output is
	// laid out as a person sees it.
	term bool
	// exit are the exit codes the situation allows; empty means 0 only.
	exit []int
	// empty says the run may print nothing.
	empty bool
	// settle waits, after the run, until the next warden answers (a run that
	// restarts it).
	settle bool
	// applied waits, after the run, until the change it made is applied: one that waits for
	// an idle folder can outlast the command.
	applied bool
	// columns, when set, is the width of the terminal window of this run.
	columns string
	// answer, when set, is what is typed at the command's questions, a line
	// each; "y" otherwise.
	answer string
}

// capForm is one declared command form with the runs that show its output.
type capForm struct {
	// name is the declared name, "events ack".
	name string
	runs []capRun
	// setup names the test of the setup package that runs this form, for the
	// commands that call the real system service manager and cannot run here.
	setup string
}

func fixed(args ...string) func(*capStage) []string {
	return func(*capStage) []string { return args }
}

func plain(args ...string) capRun { return capRun{args: fixed(args...)} }

func term(args ...string) capRun { return capRun{args: fixed(args...), term: true} }

func failing(codes []int, args ...string) capRun {
	return capRun{args: fixed(args...), exit: codes}
}

func termExit(codes []int, args ...string) capRun {
	return capRun{args: fixed(args...), term: true, exit: codes}
}

// exampleDir is the example extension of the repository.
func exampleDir() string {
	dir, _ := filepath.Abs("../../../../examples/extensions/notes")
	return dir
}

// both is a read-only run in the plain form and in its --json form.
func both(args ...string) []capRun {
	return []capRun{plain(args...), plain(append(slices.Clone(args), "--json")...)}
}

// levels is both, and the --json form with the fields of --verbose too.
func levels(args ...string) []capRun {
	return append(both(args...), plain(append(slices.Clone(args), "--json", "--verbose")...))
}

func lazy(f func(s *capStage) []string, opts ...func(*capRun)) capRun {
	r := capRun{args: f}
	for _, o := range opts {
		o(&r)
	}
	return r
}

func settles(r *capRun) { r.settle = true }

func isApplied(r *capRun) { r.applied = true }

// atWidths runs a read-only form at a terminal 80, 100 and 120 columns wide,
// where a sentence that does not fit goes under its row.
func atWidths(args ...string) []capRun {
	var out []capRun
	for _, w := range []string{"80", "100", "120"} {
		out = append(out, capRun{args: fixed(args...), term: true, columns: w})
	}
	return out
}

// answers are the lines typed at a command's questions; in a menu each
// line ends with Enter, and so does the last.
func answers(lines ...string) func(*capRun) {
	return func(r *capRun) { r.answer = strings.Join(lines, "\n") }
}

// The arrow keys, as a terminal sends them to a menu.
const (
	menuUp   = "\x1b[A"
	menuDown = "\x1b[B"
)

func onTerm(r *capRun)     { r.term = true }
func mayBeEmpty(r *capRun) { r.empty = true }
func exits(c ...int) func(*capRun) {
	return func(r *capRun) { r.exit = c }
}

func join(parts ...[]capRun) []capRun {
	var out []capRun
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// Exit codes of the situations the table names (the exit-code table).
const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitNotHere  = 3
	exitNoWarden = 4
)

// The setup tests that cover the commands that cannot run in this layer.
const setupTest = "TestEveryInstallCommandIsRunAndItsOutputCaptured"

// capTable lists, in the order they run, every declared command form with
// its runs. A command added to the program without a form here fails the
// scenario; so does a form here that is no longer declared.
func capTable() []capForm {
	return []capForm{
		// Read-only forms first, on the host as staged.
		{name: "status", runs: join(
			both("status"), both("status", "-v"), both("status", "web"),
			[]capRun{plain("status", "--plain"), plain("status", "--json", "--fields", "folders.folder,folders.state,keeper"), failing([]int{exitError}, "status", "nosuch"),
				failing([]int{exitError}, "status", "nosuch", "--json")}, atWidths("status", "-v"))},
		{name: "events", runs: join(both("events"), levels("events", "--all"), []capRun{plain("events", "-q"),
			failing([]int{exitUsage}, "events", "-q", "--json")}, atWidths("events"), atWidths("events", "--all"))},
		{name: "folders", runs: join(both("folders"), []capRun{plain("folders", "-q")})},
		{name: "folders history", runs: join(levels("folders", "history"), []capRun{plain("folders", "history", "--json", "--fields", "folder,restarts")},
			both("folders", "history", "--folder", "web", "--since", "7d", "--until", "1h"))},
		{name: "folders states", runs: join(both("folders", "states"),
			both("folders", "states", "--folder", "web", "--since", "7d", "--until", "1m"))},
		{name: "sessions", runs: join(both("sessions"), both("sessions", "--folder", "web"),
			levels("sessions", "--all"), both("sessions", "--all", "-v"), []capRun{plain("sessions", "--json", "--fields", "address,context.percent"), failing([]int{exitUsage}, "sessions", "--json", "--fields", "nosuch")},
			both("sessions", "--since", "1d", "--until", "1h", "--title", "hi", "--state", "active"),
			[]capRun{lazy(func(s *capStage) []string { return []string{"sessions", s.entryAddr} }),
				lazy(func(s *capStage) []string { return []string{"sessions", s.entryAddr, "--json"} }),
				plain("sessions", "-q")})},
		// The home is in no listed folder, so it opens nothing; a scenario of
		// its own opens one.
		{name: "claude", runs: []capRun{failing([]int{exitError}, "claude"), failing([]int{exitError}, "--json", "claude"),
			plain("claude", "--help")}},
		{name: "sessions history", runs: join(levels("sessions", "history"), both("sessions", "history", "-v"),
			both("sessions", "history", "--folder", "web", "--since", "1d", "--until", "1m"),
			[]capRun{lazy(func(s *capStage) []string { return []string{"sessions", "history", s.entryAddr} }),
				lazy(func(s *capStage) []string { return []string{"sessions", "history", s.entryAddr, "--json"} }),
				plain("sessions", "history", "-q"), plain("sessions", "history", "--limit", "2")},
			atWidths("sessions", "history"))},
		{name: "inbox", runs: join(both("inbox"), levels("inbox", "--all"),
			both("inbox", "--folder", "web", "--state", "unread"), both("inbox", "--unclaimed"),
			both("inbox", "--since", "1d", "--until", "1h"), both("inbox", "--from", "person:amy"), []capRun{plain("inbox", "-q")})},
		{name: "inbox targets", runs: join(both("inbox", "targets"), []capRun{plain("inbox", "targets", "--json", "--fields", "target,via")})},
		{name: "inbox read", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"inbox", "read", s.msgRead} }),
			lazy(func(s *capStage) []string { return []string{"inbox", "read", s.msgRead, "--json"} }),
			failing([]int{exitError}, "inbox", "read", "msg-nosuch", "--json")}},
		{name: "blocked", runs: join(both("blocked"), both("blocked", "--since", "1d", "--until", "1h"))},
		// No extension of the staged host sends messages, so each is refused.
		{name: "api send", runs: []capRun{
			failing([]int{exitNotHere}, "api", "send", "--extension", "notes", "--text", "the build failed", "--to", "entry",
				"--title", "The build", "--label", "ci", "--handling", "data"),
			failing([]int{exitUsage}, "api", "send", "--from", "notes", "--text", "the build failed"),
			failing([]int{exitNotHere}, "api", "send", "--extension", "notes", "--text", "hi", "--source-msg-id", "build-1", "--expires-at", "1h", "--from", "person:amy",
				"--sender", `{"title": "Amy"}`, "--group", "team"),
			failing([]int{exitNotHere}, "api", "send", "--extension", "notes", "--text", "hi", "--reply-to", "none", "--json")}},
		{name: "api status-of", runs: []capRun{failing([]int{exitNotHere}, "api", "status-of", "--message-id", "msg-nosuch", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "status-of", "--source-msg-id", "build-1", "--extension", "notes", "--json")}},
		{name: "api inbox-list", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-list", "--state", "unread", "--from", "web", "--all", "--since", "1d", "--until", "1h", "--limit", "5", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-list", "--state", "unread", "--from", "web", "--all", "--since", "1d", "--until", "1h", "--limit", "5", "--extension", "notes", "--json")}},
		{name: "api inbox-read", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-read", "--message-id", "msg-nosuch", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-read", "--message-id", "msg-nosuch", "--extension", "notes", "--json")}},
		{name: "api inbox-claim", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-claim", "--message-id", "msg-nosuch", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-claim", "--message-id", "msg-nosuch", "--extension", "notes", "--json")}},
		{name: "api inbox-mark", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-mark", "--message-id", "msg-nosuch", "--state", "read", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-mark", "--message-id", "msg-nosuch", "--state", "read", "--extension", "notes", "--json")}},
		{name: "api inbox-reassign", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-reassign", "--message-id", "msg-nosuch", "--to", "web", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-reassign", "--message-id", "msg-nosuch", "--to", "web", "--extension", "notes", "--json")}},
		{name: "api inbox-reply", runs: []capRun{failing([]int{exitNotHere}, "api", "inbox-reply", "--message-id", "msg-nosuch", "--title", "Re", "--text", "ok", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "inbox-reply", "--message-id", "msg-nosuch", "--title", "Re", "--text", "ok", "--extension", "notes", "--json")}},
		{name: "api config", runs: []capRun{failing([]int{exitNotHere}, "api", "config", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "config", "--extension", "notes", "--json"), failing([]int{exitUsage}, "api", "config", "--colour")}},
		{name: "api ack", runs: []capRun{failing([]int{exitNotHere}, "api", "ack", "--extension", "notes", "--id", "rep-1", "--outcome", "later", "--reason", "no route"),
			failing([]int{exitNotHere}, "api", "ack", "--extension", "notes", "--id", "rep-1", "--outcome", "done", "--json"),
			failing([]int{exitUsage}, "api", "ack", "--extension", "notes", "--id", "rep-1")}},
		{name: "api poll", runs: []capRun{failing([]int{exitNotHere}, "api", "poll", "--extension", "notes"),
			failing([]int{exitNotHere}, "api", "poll", "--extension", "notes", "--wait", "1s", "--limit", "2", "--json"), failing([]int{exitUsage}, "api", "poll", "--limit", "33")}},
		{name: "api targets", runs: []capRun{failing([]int{exitNotHere}, "api", "targets", "--extension", "notes", "--scheme", "person", "--targets", "[]"),
			failing([]int{exitNotHere}, "api", "targets", "--extension", "notes", "--scheme", "person", "--targets", "[]", "--json")}},
		{name: "api progress", runs: []capRun{
			failing([]int{exitNotHere}, "api", "progress", "--extension", "notes", "--message-id", "msg-nosuch", "--state", "delivered", "--note", "seen"),
			failing([]int{exitNotHere}, "api", "progress", "--extension", "notes", "--message-id", "msg-nosuch", "--state", "read", "--json")}},
		{name: "changes", runs: join(both("changes"), levels("changes", "--all"), []capRun{plain("changes", "-q"), plain("changes", "--limit", "1")})},
		{name: "changes show", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"changes", "show", s.chgShow} }),
			lazy(func(s *capStage) []string { return []string{"changes", "show", s.chgShow, "--json"} }),
			failing([]int{exitError}, "changes", "show", "chg-nosuch")}},
		{name: "settings", runs: join(levels("settings"), levels("settings", "--folder", "web"),
			both("settings", "-v"), both("settings", "--folder", "web", "-v"), both("settings", "--folder", "entry"), both("settings", "--effective"),
			levels("settings", "--folder", "entry", "--effective"), atWidths("settings"),
			atWidths("settings", "--folder", "web"), atWidths("settings", "--folder", "entry"))},
		{name: "settings keys", runs: join(levels("settings", "keys"), []capRun{plain("settings", "keys", "-q")})},
		{name: "logs", runs: join(both("logs", "--limit", "20"),
			both("logs", "--comp", "warden", "--level", "info", "--since", "1h", "--limit", "5"),
			both("logs", "--folder", "web", "--limit", "5"),
			[]capRun{lazy(func(s *capStage) []string { return []string{"logs", "--cid", "nosuch"} }, mayBeEmpty),
				plain("logs", "--debug", "online", "--for", "10m")})},
		{name: "diag perf", runs: join(both("diag", "perf"), []capRun{
			lazy(func(s *capStage) []string { return []string{"diag", "perf", "--since", "1h", "--op", s.perfOp} }),
			lazy(func(s *capStage) []string { return []string{"diag", "perf", "--op", s.perfOp, "--json"} })})},
		{name: "diag bundle", runs: []capRun{plain("diag", "bundle"),
			plain("diag", "bundle", "--json")}},
		{name: "login", runs: levels("login")},
		{name: "login renew", runs: []capRun{failing([]int{exitNotHere}, "login", "renew"),
			failing([]int{exitNotHere}, "login", "renew", "--json")}},
		{name: "time", runs: both("time")},
		{name: "usage", runs: levels("usage")},
		{name: "usage history", runs: join(levels("usage", "history"), both("usage", "history", "-v"),
			both("usage", "history", "--since", "1d", "--until", "1h", "--kind", "five_hour"))},
		{name: "update", runs: []capRun{term("update"), term("update", "--json"), failing([]int{exitNotHere}, "update")}},
		{name: "extensions add", runs: []capRun{
			lazy(fixed("extensions", "add", exampleDir()), onTerm, answers("")), // the defaults: Enter on Add
			lazy(fixed("extensions", "add", exampleDir(), "--as", "work-notes"), onTerm,
				answers(menuUp+menuUp, strings.Repeat("\x7f", len("~/notes"))+"~/work", menuDown+menuDown)),
			termExit([]int{exitError}, "extensions", "add", exampleDir()),
			termExit([]int{exitError}, "extensions", "add", "file:///nonexistent/nestbox-notes"),
			termExit([]int{exitError}, "extensions", "add", "weather"),
			failing([]int{exitNotHere}, "extensions", "add", exampleDir(), "--json")}},
		{name: "extensions available", runs: both("extensions", "available")},
		{name: "report", runs: join(both("report"), both("report", "--since", "2d"),
			[]capRun{failing([]int{exitUsage}, "report", "--since", "soon")})},
		// The scenario's extensions ask for no report; report_test.go gives one.
		{name: "report send", runs: []capRun{termExit([]int{exitError}, "report", "send", "notes", "--since", "1d"),
			termExit([]int{exitError}, "report", "send", "notes", "--json"),
			failing([]int{exitNotHere}, "report", "send", "notes")}},
		{name: "extensions", runs: join(levels("extensions"), []capRun{plain("extensions", "-q"), plain("extensions", "-v"), plain("notes", "list"),
			plain("notes", "list", "--json"), plain("help"),
			failing([]int{exitNotHere}, "notes", "add", "x"), term("notes", "add", "x", "--title", "one"),
			plain("notes", "show", "one", "--json"), failing([]int{exitError}, "notes", "show", "two"),
			failing([]int{exitError}, "notes", "show", "two", "--json"), failing([]int{exitUsage}, "notes", "shout")})},
		{name: "extensions update", runs: []capRun{term("extensions", "update"), term("extensions", "update", "notes", "--json"),
			termExit([]int{exitError}, "extensions", "update", "notes", "--back"),
			termExit([]int{exitUsage}, "extensions", "update", "--back"),
			failing([]int{exitNotHere}, "extensions", "update")}},
		{name: "extensions set", runs: []capRun{
			lazy(fixed("extensions", "set", "notes"), onTerm, answers(menuDown, menuDown, menuDown+" "+menuDown+" ", menuDown)),
			failing([]int{exitNotHere}, "extensions", "set", "notes", "--json"),
			termExit([]int{exitError}, "extensions", "set", "nosuch")}},
		{name: "extensions start", runs: []capRun{termExit([]int{exitError}, "extensions", "start", "notes"),
			termExit([]int{exitError}, "extensions", "start", "notes", "--json"),
			failing([]int{exitNotHere}, "extensions", "start", "notes")}},
		{name: "extensions stop", runs: []capRun{termExit([]int{exitError}, "extensions", "stop", "notes"),
			termExit([]int{exitError}, "extensions", "stop", "nosuch"),
			termExit([]int{exitError}, "extensions", "stop", "notes", "--json"),
			failing([]int{exitNotHere}, "extensions", "stop", "notes")}},
		{name: "extensions remove", runs: []capRun{term("extensions", "remove", "notes"),
			term("extensions", "remove", "work-notes", "--json"),
			failing([]int{exitNotHere}, "extensions", "remove", "notes")}},
		{name: "extensions check", runs: join(both("extensions", "check", exampleDir()), []capRun{
			failing([]int{1}, "extensions", "check", "."), failing([]int{1}, "extensions", "check", ".", "--json"),
			failing([]int{2}, "extensions", "check")})},
		{name: "version", runs: append(levels("version"), plain("version", "--check"))},
		{name: "backup", runs: levels("backup")},

		// Forms that change the host, in an order that keeps each one's
		// subject there until it is used. A change, and a command that
		// marks who ran it, is run on a terminal, as a person runs it.
		{name: "events ack", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"events", "ack", s.evtAck} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"events", "ack", s.evtAckJSON, "--json"} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"events", "ack", s.evtAck} }, exits(exitNotHere)),
			termExit([]int{exitError}, "events", "ack", "evt-999"),
			termExit([]int{exitError}, "events", "ack", "evt-999", "--json")}},
		{name: "inbox mark", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"inbox", "mark", s.msgMark, "read"} }),
			lazy(func(s *capStage) []string { return []string{"inbox", "mark", s.msgMark, "unread", "--json"} }),
			failing([]int{exitError}, "inbox", "mark", "msg-nosuch", "read")}},
		{name: "blocked read", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"blocked", "read", s.blk} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"blocked", "read", s.blk, "--json"} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"blocked", "read", s.blk} }, exits(exitNotHere))}},
		{name: "settings set", runs: []capRun{
			term("settings", "set", "usage.interval", "25m"),
			term("settings", "set", "usage.interval", "30m", "--json"),
			term("settings", "set", "folder.deliver", `[{way = "next_turn"}]`, "--folder", "docs"),
			failing([]int{exitNotHere}, "settings", "set", "usage.interval", "20m"),
			failing([]int{exitNotHere}, "settings", "set", "usage.interval", "20m", "--json"),
			termExit([]int{exitError, exitUsage}, "settings", "set", "no.such.key", "1", "--json"),
			term("settings", "set", "env.exclude", "--add", "FOO"),
			term("settings", "set", "env.exclude", "--drop", "FOO", "--json"),
			term("settings", "set", "usage.interval", "--remove"),
			term("settings", "set", "--claude", "user", "cleanupPeriodDays", "30"),
			term("settings", "set", "--claude", "shared", "--folder", "web", "permissions.allow", "--add", `"Bash(ls)"`),
			term("settings", "set", "--claude", "shared", "--folder", "web", "permissions.allow", "--drop", `"Bash(ls)"`),
			term("settings", "set", "--claude", "entry", "outputStyle", `"concise"`),
			term("settings", "set", "--claude", "user", "cleanupPeriodDays", "--remove", "--json"),
			term("settings", "set", "plugin.by_hand", "on"),
			termExit([]int{exitUsage}, "settings", "set", "plugin.by_hand", "on"),
			term("settings", "set", "plugin.by_hand", "off", "--json"),
			failing([]int{exitNotHere}, "settings", "set", "--claude", "user", "model", `"opus"`)}},
		{name: "changes confirm", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"changes", "confirm", s.chgConfirm} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"changes", "confirm", s.chgShow} }, exits(exitNotHere)),
			lazy(func(s *capStage) []string { return []string{"changes", "confirm", s.chgShow, "--json"} }, exits(exitNotHere))}},
		{name: "changes reject", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"changes", "reject", s.chgReject} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"changes", "reject", s.chgShow, "--json"} }, exits(exitNotHere))}},
		{name: "changes revert", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"changes", "revert", s.chgConfirm} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"changes", "revert", s.chgConfirm, "--json"} }, exits(exitNotHere)),
			termExit([]int{exitError}, "changes", "revert", "chg-nosuch")}},
		{name: "inbox delete", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"inbox", "delete", s.msgDelete} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"inbox", "delete", s.msgRead, "--json"} }, exits(exitNotHere))}},
		{name: "blocked delete", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"blocked", "delete", s.blk} }, onTerm),
			lazy(func(s *capStage) []string { return []string{"blocked", "delete", s.blk, "--json"} }, exits(exitNotHere))}},
		{name: "backup run", runs: []capRun{term("backup", "run"), term("backup", "run", "--json")}},
		{name: "backup restore", runs: []capRun{
			lazy(func(s *capStage) []string { return []string{"backup", "restore", "c1", "--to", s.restoreDir} }, onTerm),
			// The original is taken away first, so this one puts it back.
			lazy(func(s *capStage) []string {
				if s.transcript != "" {
					_ = os.Remove(s.transcript)
				}
				return []string{"backup", "restore", "c1", "--json"}
			}, onTerm),
			termExit([]int{exitError}, "backup", "restore", "nosuch")}},
		{name: "add", runs: []capRun{
			lazy(func(s *capStage) []string {
				return []string{"add", s.notesDir, "--name", "notes", "--expires", "48h", "--expire-action", "remove"}
			}, onTerm),
			lazy(func(s *capStage) []string { return []string{"add", s.notesDir, "--json"} }, exits(exitNotHere)),
			lazy(func(s *capStage) []string { return []string{"add", s.notesDir, "--yes"} }, exits(exitNotHere)), // a terminal all the same
			termExit([]int{exitError, exitUsage}, "add", "/nonexistent/folder", "--json")}},
		{name: "expire", runs: []capRun{
			term("expire", "notes", "72h", "disable"),
			term("expire", "notes", "--cancel"),
			term("expire", "notes", "96h", "remove", "--json"),
			termExit([]int{exitUsage}, "expire", "notes", "--json")}},
		{name: "disable", runs: []capRun{term("disable", "docs", "--now"), lazy(fixed("disable", "notes", "--json"), onTerm, isApplied),
			termExit([]int{exitError}, "disable", "nosuch", "--json")}},
		{name: "enable", runs: []capRun{term("enable", "docs"), term("enable", "notes", "--json"),
			termExit([]int{exitError}, "enable", "nosuch")}},
		{name: "restart", runs: []capRun{
			term("restart", "web", "--now"), term("restart", "web", "--now", "--json"),
			failing([]int{exitNotHere}, "restart", "web"),
			termExit([]int{exitError}, "restart", "nosuch"),
			lazy(fixed("restart", "--all", "--now"), onTerm, settles)}},
		{name: "remove", runs: []capRun{term("remove", "notes", "--now"), term("remove", "docs", "--json"),
			termExit([]int{exitError}, "remove", "nosuch")}},

		// The commands that call the real system service manager run in the setup
		// package's own test.
		{name: "install", setup: setupTest},
		{name: "autostart on", setup: setupTest},
		{name: "autostart off", setup: setupTest},
		{name: "uninstall", setup: setupTest},
	}
}

// capFinal are runs that show the host after everything above, beside
// forms that have no declaration of their own: the help forms and the
// refusals of a command line that is not a command.
func capFinal() []capRun {
	return []capRun{
		plain("status"), plain("events", "--all"), plain("changes"), plain("folders"), plain("inbox", "--all"),
		plain("blocked"), plain("sessions", "--all"),
		plain("help"), plain("help", "all"), plain("help", "folders"), plain("help", "install"), plain("--help"), plain("status", "--help"),
		plain("settings", "set", "--help"),
		plain(), failing([]int{exitUsage}, "bogus"), failing([]int{exitUsage}, "bogus", "--json"),
		failing([]int{exitUsage}, "status", "--bogus"), failing([]int{exitUsage}, "status", "--bogus", "--json"),
		failing([]int{exitUsage}, "events", "ack"),
	}
}

// Flags no run of this scenario uses, with the reason.
var capUnusedFlags = map[string]string{
	"settings set --now": "restarts a service for a start option; the same option of disable and restart is run",
	"backup restore --folder": "the folder form needs a backup of that folder, which the staged host does not hold; " +
		"the session form shows the same confirmation",
}

// TestEveryDeclaredCommandFormIsRunAndItsOutputKeepsTheRulesOfAllOutputs runs
// every command form the program declares on one staged host, in the
// plain form and in its --json form where it has one, and checks on every
// output the rules that hold for all of them. A declared form with no run
// here, or a run here for a form that is no longer declared, fails it.
func TestEveryDeclaredCommandFormIsRunAndItsOutputKeepsTheRulesOfAllOutputs(t *testing.T) {
	scenario(t)
	table := capTable()
	declared := declaredForms()
	checkCoverage(t, declared, table)
	if t.Failed() {
		return
	}

	began := realClock.Now()
	s := stageCapture(t)
	staged := realClock.Now()
	cap := newCapture(t, s.m, s.offset)
	defer func() {
		t.Logf("staged in %.1fs, %d command lines run in %.1fs", staged.Sub(began).Seconds(), cap.lines,
			realClock.Now().Sub(staged).Seconds())
	}()
	for _, f := range table {
		if f.setup != "" {
			continue
		}
		dc := declared[f.name]
		for _, r := range f.runs {
			c := &dc
			if args := r.args(s); len(args) > 0 && args[0] != "--json" && args[0] != dc.Name[:min(len(dc.Name), len(args[0]))] {
				c = nil // a command of an extension, or the help, run while it is installed
			}
			s.runChecked(cap, c, r)
		}
		// A list is also seen as a person sees it, laid out for a terminal of
		// 120 columns and of 80, where a column can be cut.
		if dc.List != nil {
			for _, r := range f.runs {
				if args := r.args(s); len(r.exit) == 0 && !slices.Contains(args, "--json") && !slices.Contains(args, "-q") {
					r.term = true
					s.runChecked(cap, &dc, r)
					r.columns = "80"
					s.runChecked(cap, &dc, r)
					break
				}
			}
		}
	}
	// The host after everything above is read once the removals are done
	// and the folders left are online again, so a removed folder's
	// session reads folder_removed.
	s.settleRemovals("docs", "notes")
	for _, r := range capFinal() {
		s.runChecked(cap, nil, r)
	}
	if all := s.m.command("sessions", "--all").stdout; !strings.Contains(all, "folder_removed") {
		t.Errorf("no session of a removed folder reads folder_removed:\n%s", all)
	}
	cap.finish()
}

// declaredForms are the program's own command declarations by name.
func declaredForms() map[string]decl.Command {
	out := map[string]decl.Command{}
	for _, d := range app.Declarations() {
		for _, c := range d.Commands() {
			out[c.Name] = c
		}
	}
	return out
}

// checkCoverage fails for a declared form with no run, a form in the table
// that is not declared, a form with no --json run where it has a JSON form, a
// declared option no run uses, and a setup form whose test does not exist.
func checkCoverage(t *testing.T, declared map[string]decl.Command, table []capForm) {
	t.Helper()
	inTable := map[string]capForm{}
	for _, f := range table {
		if _, dup := inTable[f.name]; dup {
			t.Errorf("the command table names %q twice", f.name)
		}
		inTable[f.name] = f
	}
	var names []string
	for n := range declared {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := declared[n]
		f, ok := inTable[n]
		if !ok {
			t.Errorf("the command %q is declared and has no entry in the command table of this scenario", n)
			continue
		}
		if f.setup != "" {
			if !setupTestExists(t, f.setup) {
				t.Errorf("the command %q is run by the setup test %s, which does not exist", n, f.setup)
			}
			continue
		}
		if len(f.runs) == 0 {
			t.Errorf("the command %q has no run in the command table", n)
			continue
		}
		hasJSON := false
		var all []string
		for _, r := range f.runs {
			args := r.args(&capStage{})
			all = append(all, args...)
			hasJSON = hasJSON || slices.Contains(args, "--json")
		}
		if !hasJSON {
			t.Errorf("the command %q has a JSON form and no run of it in the command table", n)
		}
		for _, fl := range c.Flags {
			used := slices.Contains(all, "--"+fl.Name) || (fl.Short && slices.Contains(all, "-"+fl.Name))
			if _, excused := capUnusedFlags[n+" --"+fl.Name]; !used && !excused {
				t.Errorf("the option --%s of %q is used by no run in the command table", fl.Name, n)
			}
			if used && capUnusedFlags[n+" --"+fl.Name] != "" {
				t.Errorf("the option --%s of %q is used, so it needs no excuse in capUnusedFlags", fl.Name, n)
			}
		}
	}
	for n := range inTable {
		if _, ok := declared[n]; !ok {
			t.Errorf("the command table names %q, which is no longer declared", n)
		}
	}
}

// setupTestExists says whether the setup package has the named test.
func setupTestExists(t *testing.T, name string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "setup", "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the setup package's tests were not found: %v", err)
	}
	re := regexp.MustCompile(`(?m)^func ` + regexp.QuoteMeta(name) + `\(t \*testing\.T\)`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil && re.Match(b) {
			return true
		}
	}
	return false
}

// capStage is the host the runs are made on and the ids and paths of what
// was staged on it.
type capStage struct {
	m *host
	// offset is that of its zone.
	offset string

	webDir, docsDir, notesDir string
	restoreDir, transcript    string
	entryAddr, webAddr        string

	chgConfirm, chgReject, chgShow string

	msgRead, msgMark, msgDelete string
	blk                         string
	evtAck, evtAckJSON          string
	perfOp                      string

	// given are the paths and values the test itself gave the host.
	given []string

	// declared and placeholders are the program's command forms and their
	// argument names; plainOut is each plain output by its command line, for
	// its --json run to be held to.
	declared     map[string]decl.Command
	placeholders map[string]bool
	plainOut     map[string]string
	// heads is the header line of each table a command printed, by the
	// command's name and the table's first column, for the rule that a
	// command's table has one header in every run.
	heads map[string]string
	// ops are the operation names a person never reads.
	ops []string
}

var (
	reMsg = regexp.MustCompile(`msg-\w+`)
	reBlk = regexp.MustCompile(`blk-\w+`)
)

// stageCapture makes the host: open events of the program's own codes, two
// listed folders with a session each, messages between sessions, a
// refused message with its record and its kept content, three pending
// changes, a session record and a backup.
func stageCapture(t *testing.T) *capStage {
	t.Helper()
	plant := func(m *host) {
		// The hook program of the running version, where the warden's
		// self-test of the plugin looks for it.
		var v struct{ Version string }
		if err := json.Unmarshal([]byte(m.command("version", "--json").stdout), &v); err != nil || v.Version == "" {
			t.Fatalf("the version: %v", err)
		}
		exe := under.layout(m.home).NestboxExe(v.Version)
		b, err := os.ReadFile(m.p.executable())
		if err != nil || os.MkdirAll(filepath.Dir(exe), 0o700) != nil || os.WriteFile(exe, b, 0o755) != nil {
			t.Fatalf("placing the hook program: %v", err)
		}
		// The disk and the memory of the computer the test runs on raise no event.
		f := m.data("config", "host.toml")
		b, _ = os.ReadFile(f)
		if err := os.WriteFile(f, append([]byte("limits.disk_free_pct = \"off\"\nlimits.memory_free_pct = \"off\"\n"), b...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	zone, offset := stagedZone(realClock.Now())
	m, records, session := sessionHostWith(t, plant, noNewClaude(t, zone)...)
	m.cmdEnv = []string{"TZ=" + zone}
	m.waitEntryOnline("online", isOnline)
	// The first update check is done before any form runs, so every view
	// shows its outcome.
	if !eventually(func() bool {
		r := m.command("version", "--json", "--fields", "claude_code.last_check_at")
		var doc map[string]any
		return r.code == 0 && json.Unmarshal([]byte(r.stdout), &doc) == nil && path(doc, "claude_code", "last_check_at") != nil
	}) {
		t.Fatalf("the first update check of Claude Code did not end\n%s", m.systemServiceOutput())
	}
	s := &capStage{m: m, offset: offset}
	m.termDelay = "0.1"
	// A window of 120 columns, as a person's terminal often is.
	m.termEnv = []string{"COLUMNS=120"}
	_, services := folderServices(t, m, records, "web", "docs")
	entryPID := 0
	for _, r := range m.services(records) {
		if !strings.HasSuffix(r.Cwd, "/web") && !strings.HasSuffix(r.Cwd, "/docs") {
			entryPID = r.PID
		}
	}
	webPID, docsPID := services["web"], services["docs"]
	s.webDir, s.docsDir = filepath.Join(m.home, "web"), filepath.Join(m.home, "docs")
	s.notesDir = filepath.Join(m.home, "notes")
	if err := os.MkdirAll(s.notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s.restoreDir = filepath.Join(m.home, "restored")
	s.given = []string{s.webDir, s.docsDir, s.notesDir, s.restoreDir}

	hookAs(t, session, entryPID, "SessionStart", "s-entry")
	hookAs(t, session, webPID, "SessionStart", "s-web")
	hookAs(t, session, docsPID, "SessionStart", "s-docs")
	s.entryAddr = addressOf(t, session, entryPID, "who-entry")
	s.webAddr = addressOf(t, session, webPID, "who-web")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "next_turn"}]`)

	send := func(pid int, name string, args map[string]any, tool string) string {
		text, isErr := toolText(t, ask(t, session, pid, name, call(1, tool, args))[1])
		if isErr {
			t.Fatalf("%s: %s", tool, text)
		}
		return reMsg.FindString(text)
	}
	first := send(webPID, "send-1", map[string]any{"to": s.entryAddr, "text": "please look at the logs of the web build"}, "inbox_send")
	hookAs(t, session, entryPID, "UserPromptSubmit", "s-entry")
	send(entryPID, "reply-1", map[string]any{"id": first, "text": "the logs are clean"}, "inbox_reply")
	send(docsPID, "send-2", map[string]any{"to": s.webAddr, "text": "a second message, for the inbox"}, "inbox_send")
	send(docsPID, "send-3", map[string]any{"to": s.webAddr, "text": "a third message, to delete"}, "inbox_send")

	// Claude Code settings at several levels, which the settings screens
	// combine: the user settings, web's local and shared files (a mode
	// Claude Code ignores there among them) and docs's shared file, each
	// written as Claude Code writes them.
	lay := under.layout(m.home)
	for path, v := range map[string]any{
		lay.UserSettings(): map[string]any{"model": "opus",
			"permissions":    map[string]any{"defaultMode": "bypassPermissions", "allow": []string{"Read"}},
			"enabledPlugins": map[string]bool{"a@m": true, "b@m": true}, "env": map[string]string{"EDITOR": "vi"},
			// Keys a real user file holds that the screens only count.
			"theme": "dark", "statusLine": map[string]string{"type": "command", "command": "status.sh"},
			"agentPushNotifEnabled": true, "autoMemoryEnabled": true, "autoUpdatesChannel": "stable",
			"minimumVersion": "2.1.340", "pluginConfigs": map[string]any{"a@m": map[string]int{"level": 1}},
			"modelSettings": map[string]any{"opus": map[string]string{"effort": "high"}}},
		filepath.Join(s.webDir, ".claude", "settings.local.json"): map[string]any{"model": "claude-sonnet-5-5",
			"permissions":         map[string]any{"defaultMode": "auto", "allow": []string{"Bash(go test *)"}},
			"crossSessionInbound": "accept"},
		filepath.Join(s.webDir, ".claude", "settings.json"): map[string]any{
			"permissions": map[string]any{"deny": []string{"Bash(rm *)"}},
			"hooks":       map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]string{"type": "command", "command": "true"}}}}}},
		// docs's sandbox is on: its block counts the bypass mark as a value
		// at its normal state.
		filepath.Join(s.docsDir, ".claude", "settings.json"): map[string]any{"model": "claude-haiku-4-5", "effortLevel": "high",
			"sandbox": map[string]any{"enabled": true}},
	} {
		b, _ := json.MarshalIndent(v, "", "  ")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A message the scope refuses: a record, and its content kept.
	m.confirmAtTerminal("settings", "set", "folder.messaging.scope", `"folder"`, "--folder", "web")
	text, isErr := toolText(t, ask(t, session, webPID, "send-4", call(1, "inbox_send", map[string]any{"to": "docs", "text": "hello docs"}))[1])
	if !isErr {
		t.Fatalf("the scope did not refuse the message: %q", text)
	}
	s.blk = reBlk.FindString(m.command("blocked", "--json").stdout)
	if s.blk == "" {
		t.Fatalf("no kept blocked item\n%s", m.command("blocked", "--json"))
	}

	// Inbox rows: the reply to web, the second and the third message.
	rows := reMsg.FindAllString(m.command("inbox", "--all", "-q").stdout, -1)
	if len(rows) < 4 {
		t.Fatalf("the inbox holds %v, want four messages", rows)
	}
	s.msgRead, s.msgMark, s.msgDelete = rows[0], rows[1], rows[2]

	// Three pending changes proposed from the entry's session.
	propose := func(name, key, value string) string {
		var content any
		_ = json.Unmarshal([]byte(fmt.Sprintf(`{"key":%q,"value":%q}`, key, value)), &content)
		text, isErr := toolText(t, ask(t, session, entryPID, name, call(1, "changes_propose", map[string]any{"kind": "setting", "content": content}))[1])
		p := readProposal(text)
		if isErr || p.ID == "" {
			t.Fatalf("changes_propose: %q (error %v)", text, isErr)
		}
		return p.ID
	}
	s.chgConfirm, s.chgReject, s.chgShow = propose("p1", "blacklist.settings", `["alpha.one"]`),
		propose("p2", "blacklist.flags", `["--beta"]`), propose("p3", "defaults.messaging.scope", `"folder"`)

	// A session record to back up and restore, and the backup.
	s.transcript = entryTranscript(t, m, "c1", `{"type":"user","message":{"content":"hello"}}`+"\n")
	m.withDestination(false)
	s.given = append(s.given, filepath.Join(m.home, "backups"))

	// Open events of the program's own codes and texts, as a person meets
	// them: a folder whose session could not start, quoting the
	// service's line; a folder down, quoting its service's last output; a
	// backup run under the home folder, its path in the ~ form; and one of
	// the host. The refused message above is a record.
	s.evtAck, s.evtAckJSON = stageEvents(t, s)
	stageHistory(t, s)
	ev := m.command("events", "--all").stdout
	for _, want := range []string{s.evtAck, s.evtAckJSON, "session_open_failed", "message_rejected"} {
		if !strings.Contains(ev, want) {
			t.Fatalf("the staged events lack %s:\n%s", want, ev)
		}
	}
	// An operation of the timing records for diag perf --op.
	for _, l := range strings.Split(m.command("diag", "perf").stdout, "\n")[1:] {
		if f := strings.Fields(l); len(f) > 0 {
			s.perfOp = f[0]
			break
		}
	}
	if s.perfOp == "" {
		s.perfOp = "status_show"
	}
	return s
}

// stageEvents stores the open events the event views show, each of a code
// the program declares and in its own words, and returns the ids of the
// host's event and the down folder's, which events ack takes.
func stageEvents(t *testing.T, s *capStage) (hostEvent, folderEvent string) {
	t.Helper()
	b := under
	lay := b.layout(s.m.home)
	now := realClock.Now().UTC()
	b.plantEvent(t, s.m.home, "session_open_failed", events.Occurrence{Folder: "web", Key: "cannot_start",
		Fields: map[string]string{"reason": "cannot_start", "line": "Bridge session failed: Process exited with error",
			"cause": "Bridge session failed: Process exited with error",
			"idle":  "", "state": "cannot start a session",
			"log": filepath.Join(lay.ServiceLogs("folder", "web"), "debug-cse_01ABCDEFGHJKMNPQRSTVWXYZ.log")}})
	folderEvent = b.plantEvent(t, s.m.home, "folder_down", events.Occurrence{Folder: "docs", Form: "output",
		Fields: map[string]string{"state": "starting", "reason": "", "how": "exit 1",
			"since": now.Add(-20 * time.Minute).Format(time.RFC3339), "log": lay.ServiceLog("folder", "docs"),
			"output": "Error: Remote Control could not reach the service host"}})
	// A to-do that names a command, which a wrap keeps on one line.
	b.plantEvent(t, s.m.home, "hook_broken", events.Occurrence{Folder: "docs",
		Fields: map[string]string{"why": "its self-test failed 3 times"}})
	// A backup run under the home folder, written in its ~ form.
	dest := filepath.Join(s.m.home, "backups")
	run := filepath.Join(dest, "nestbox-2026-12-17-080000")
	b.plantEvent(t, s.m.home, "backup_retention_failed", events.Occurrence{Key: run,
		Fields: map[string]string{"destination": dest, "run_folder": run, "error": "manifest.json: unexpected end of JSON input"}})
	hostEvent = b.plantEvent(t, s.m.home, "nestbox_check_failed", events.Occurrence{
		Fields: map[string]string{"since": now.Add(-74 * time.Hour).Format(time.RFC3339)}})
	return hostEvent, folderEvent
}

// stageHistory plants the sessions history of the entry's session and
// web's over the last hour: three rows each, a turn more and the context
// grown at each, the cache's end five minutes after the newest reply.
func stageHistory(t *testing.T, s *capStage) {
	t.Helper()
	var list struct {
		Sessions []struct{ ID, Address, Folder string } `json:"rows"`
	}
	if err := json.Unmarshal([]byte(s.m.command("sessions", "--json").stdout), &list); err != nil {
		t.Fatal(err)
	}
	now := realClock.Now().Truncate(time.Minute)
	var rows []historyRow
	for _, e := range list.Sessions {
		if !strings.HasSuffix(e.Address, "/"+s.entryAddr) && !strings.HasSuffix(e.Address, "/"+s.webAddr) {
			continue
		}
		title := e.Folder + " build notes"
		for i, ago := range []time.Duration{50 * time.Minute, 30 * time.Minute, 10 * time.Minute} {
			at := now.Add(-ago)
			rows = append(rows, historyRow{at: at, session: e.ID, address: e.Address, folder: e.Folder, title: title,
				turns: i + 1, used: int64(20000 * (i + 1)), window: 200000, responseAt: at.Add(-2 * time.Minute),
				cacheTTL: 5 * time.Minute})
		}
	}
	if len(rows) != 6 {
		t.Fatalf("the sessions of the entry and web were not found:\n%s", s.m.command("sessions", "--json").stdout)
	}
	under.plantHistory(t, s.m.home, rows)
}

// settleRemovals waits until the removed folders are off the list and every
// folder left is online.
func (s *capStage) settleRemovals(removed ...string) {
	t := s.m.t
	t.Helper()
	var left []string
	if !eventually(func() bool {
		r := s.m.command("folders", "-q")
		left = strings.Fields(r.stdout)
		return r.code == 0 && !slices.ContainsFunc(left, func(f string) bool { return slices.Contains(removed, f) })
	}) {
		t.Fatalf("the removed folders %v are still listed: %v\n%s\n%s", removed, left, s.m.command("status", "--json").stdout, s.m.command("status", "-v").stdout)
	}
	for _, f := range left {
		s.m.waitFolderOnline(f)
	}
}

// noNewClaude is quietClaudeSite and the staged host's zone.
func noNewClaude(t *testing.T, zone string) []string {
	t.Helper()
	if _, err := download.Platform(); err != nil {
		t.Skipf("no Claude Code release for this platform: %v", err)
	}
	return append([]string{"TZ=" + zone}, quietClaudeSite(t, activeClaude)...)
}

// quietClaudeSite is the environment of a stand-in Claude Code release site
// whose latest version is inUse: an update check finds nothing new,
// the same on every host, and nothing is fetched from the network. Every
// host's system service gets one unless its scenario gives its own; without it the
// test build reaches the real site, and a real Claude Code taken up mid-scenario
// is logged out in the temporary home. Empty on a platform with no release.
func quietClaudeSite(t *testing.T, inUse string) []string {
	t.Helper()
	plat, err := download.Platform()
	if err != nil {
		return []string{}
	}
	exe, err := os.ReadFile(fakeClaude)
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewClaude(t)
	site.AddVersion(t, inUse, plat, exe)
	site.SetChannel("latest", inUse)
	site.SetChannel("stable", inUse)
	keyFile := filepath.Join(t.TempDir(), "claude-key.asc")
	if err := os.WriteFile(keyFile, fakerelease.ArmoredPublicKey(t, site.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"NESTBOX_TEST_CLAUDE_SITE=" + site.URL, "NESTBOX_TEST_CLAUDE_KEY_FILE=" + keyFile,
		"NESTBOX_TEST_CLAUDE_FINGERPRINT=" + fakerelease.Fingerprint(site.Key)}
}

// The staged host's zone, given to the system service and to every command. The expected
// files are written in viewZone; the other one lies twelve hours away.
const (
	viewZone   = "Asia/Taipei"
	viewOffset = "+08:00"
	farZone    = "Etc/GMT+4"
	farOffset  = "-04:00"
)

// stagedZone is the one of the two zones in which it is day at now, and its offset: what
// is done by the hour, the daily backup and the change of the day, then lies hours away
// from the run.
func stagedZone(now time.Time) (zone, offset string) {
	if h := now.UTC().Add(8 * time.Hour).Hour(); h < 6 || h >= 18 {
		return farZone, farOffset
	}
	return viewZone, viewOffset
}

func TestTheStagedHostRunsByDay(t *testing.T) {
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	for end := at.Add(24 * time.Hour); at.Before(end); at = at.Add(time.Minute) {
		zone, offset := stagedZone(at)
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		local := at.In(loc)
		if h := local.Hour(); h < 6 || h >= 18 || local.Format("-07:00") != offset {
			t.Fatalf("at %s: %s, offset %s", at.Format(time.RFC3339), local, offset)
		}
	}
}
