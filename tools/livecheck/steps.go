package main

import (
	"path/filepath"
	"time"
)

// step is one step of a run: a nestbox command or an action of the run's
// own, and what is checked after it.
type step struct {
	name string
	// args are nestbox's arguments; nil for an action.
	args []string
	// argsNow gives them at the step, where they are known only then.
	argsNow  func(l *live) []string
	terminal bool
	// menu are the choices made in the menu that the command shows.
	menu []choice
	// first: run with the executable under test (nothing is installed yet);
	// otherwise with the installed copy.
	first bool
	// long: the command may run for the install wait (install may download
	// Claude Code; a change follows its result for minutes); otherwise for
	// the command wait.
	long bool
	// stop: a failure ends the run's steps (clean-up still runs).
	stop bool
	// action is a step that is not a nestbox command; plan says what it does.
	action func(l *live) []string
	plan   []string
	// before runs before the command, which a problem it finds keeps from running.
	before func(l *live) []string
	// check runs after the command, with its result.
	check func(l *live, r Result) []string
}

// queries are the query commands run in plain form, each read only.
var queries = [][]string{
	{"status"}, {"status", "-v"}, {"status", entryName}, {"events"}, {"events", "--all"},
	{"sessions"}, {"changes"}, {"changes", "--all"}, {"settings"}, {"settings", "--folder", entryName},
	{"settings", "keys"}, {"folders"}, {"folders", "history"}, {"login"}, {"usage", "history"},
	{"time"}, {"logs", "--limit", "20"}, {"diag", "perf"}, {"backup"}, {"inbox"}, {"blocked"},
	{"version"}, {"help"}, {"help", "all"},
}

// steps is the run, in order.
func (l *live) steps() []step {
	p := l.p
	var s []step
	install := step{name: "install", args: []string{"install", "--entry", p.Entry}, terminal: true, first: true, long: true, stop: true,
		check: (*live).afterInstall}
	add := step{name: "add", args: []string{"add", p.Work}, terminal: true, long: true, stop: true,
		check: func(l *live, _ Result) []string { return l.waitState(workName, "online") }}
	if l.cfg.From != "" {
		s = append(s, l.versionsStep(), install, add)
		s = append(s, l.extensionStart()...)
		s = append(s, l.updateSteps()...)
	} else {
		s = append(s, install)
	}
	for _, q := range queries {
		s = append(s, step{name: "query " + join(q), args: q})
	}
	if l.cfg.From == "" {
		s = append(s, add)
	}
	s = append(s,
		l.addExpiring(),
		step{name: "status after add", args: []string{"status"}},
		l.settingsStep(),
	)
	s = append(s, l.extensionSteps()...)
	if l.cfg.Turns {
		s = append(s, l.mailSteps()...)
		s = append(s, l.turnSteps()...)
		s = append(s, l.arriveStep())
		s = append(s, l.removeMail())
	}
	s = append(s, l.removeExtension())
	s = append(s, l.backupSteps()...)
	s = append(s,
		step{name: "disable", args: []string{"disable", workName, "--now"}, terminal: true, long: true, stop: true,
			check: func(l *live, _ Result) []string { return l.waitState(workName, "disabled") }},
		step{name: "enable", args: []string{"enable", workName}, terminal: true, long: true, stop: true,
			check: func(l *live, _ Result) []string { return l.waitState(workName, "online") }},
		step{name: "restart", args: []string{"restart", workName, "--now"}, terminal: true, long: true, stop: true,
			before: (*live).beforeRestart, check: (*live).afterRestart},
	)
	if l.cfg.From == "" {
		s = append(s, l.updateStep())
	}
	s = append(s,
		l.unattendedStep(),
		step{name: "usage", args: []string{"usage"}, long: true},
		l.reportStep(),
		l.expiryStep(),
		step{name: "install again", args: []string{"install"}, terminal: true, long: true, stop: true,
			check: (*live).afterRerun},
		step{name: "stop and start the system service", stop: true, action: (*live).stopAndStart,
			plan: []string{
				"launchctl bootout " + l.cfg.target(p.Label),
				"wait until launchctl print " + l.cfg.target(p.Label) + " says it is not loaded; the definition file stays",
				"launchctl bootstrap " + l.cfg.domain() + " " + p.Plist,
				"wait until the entry and " + workName + " are online again (the data location kept)",
			}},
		step{name: "status after the system service's start", args: []string{"status"}},
		step{name: "record the Remote Control sessions", action: (*live).recordRC,
			plan: []string{
				l.p.Bin + " sessions --all --limit 0 --json (ids, addresses, titles, folders)",
				"read " + filepath.Join(p.Data, "logs", "services") + "/<kind>/<folder>/debug*.log (environment ids) and the names debug-cse_<id>.log",
				"read " + p.ProjectsDir + "/<each run folder>/bridge-pointer.json and bridge-pointer.host.json (environmentId, sessionId)",
				"the list goes into the capture and, at the end, to standard output; none found is a failure",
			}},
		step{name: "remove", args: []string{"remove", workName}, terminal: true, long: true, stop: true,
			check: func(l *live, _ Result) []string { return l.waitState(workName, "") }},
		step{name: "uninstall", args: []string{"uninstall", "--purge"}, terminal: true, stop: true,
			check: (*live).afterUninstall},
		step{name: "after uninstall, again " + uninstallSettle.String() + " later", action: (*live).settledAfterUninstall,
			plan: []string{
				"wait " + uninstallSettle.String(),
				"check again that " + p.Data + ", " + p.Entry + entryGone(l.cfg) + " and " + p.Plist + " are gone",
				"and that launchctl print " + l.cfg.target(p.Label) + " finds nothing loaded",
				"and that no process (ps -axww, read only) runs from " + p.Root,
			}},
	)
	return s
}

func join(a []string) string {
	out := ""
	for i, s := range a {
		if i > 0 {
			out += " "
		}
		out += s
	}
	return out
}

// statusPoll is how often a wait reads the status.
const statusPoll = 2 * time.Second

// entryGone qualifies the entry folder's check after uninstall.
func entryGone(c Config) string {
	if c.Model != "" {
		return " (but for the run's own .claude/settings.json in it)"
	}
	return ""
}
