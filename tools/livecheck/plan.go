package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// plan prints what a run would do, and runs nothing: every command, every
// path it would create or write, and the system service name it works out.
func (l *live) plan(w io.Writer) {
	c, p := l.cfg, l.p
	say := func(format string, a ...any) { fmt.Fprintf(w, format+"\n", a...) }
	say("nestbox live check: the plan (nothing is run)")
	say("")
	for _, d := range c.describe(p) {
		say("%s", d)
	}
	say("capture file:          %s", c.Capture)
	say("")
	say("Read before and after, never written by the run except as said below:")
	say("  %s (the keys under projects, remoteDialogSeen, each folder's hasTrustDialogAccepted)", p.ClaudeJSON)
	say("  %s/nestbox* (the names)", p.Agents)
	say("  %s (its kind and target, or its SHA-256)", p.Shortcut)
	say("  %s (its SHA-256 only)", p.Credentials)
	say("  launchctl print %s (state and pid; read only)", c.target(defaultKeeperLabel))
	say("  %s (the names, sizes and times of its entries)", p.ChildLogs)
	say("")
	say("Pre-checks (the run stops before anything if one fails):")
	for _, s := range []string{
		"the executable under test, and with --from the older one, is an executable file given by its full path",
		"HOME is the account's home, and CLAUDE_CONFIG_DIR is not set",
		"the run folder is new, of the form /tmp/nblive-<letters and digits>",
		"the data location " + realPath(p.Data) + " is not the account's default data location " + p.DefaultData + ", inside it or around it",
		"the system service name " + p.Label + " is not " + defaultKeeperLabel,
		"launchctl print " + c.target(p.Label) + " finds nothing loaded",
		p.Plist + " does not exist",
		fmt.Sprintf("the warden's socket path %s is at most %d bytes (it is %d)", p.Socket, socketMax, len(p.Socket)),
		"the owner's " + defaultKeeperLabel + " is loaded and running",
		p.Shortcut + " is there (install then leaves it alone and warns)",
		"~/.claude.json reads, and has no key under projects for the run's folders",
		"the capture file is outside the run folder",
	} {
		say("  - %s", s)
	}
	say("")
	say("Created or written outside the run folder:")
	say("  %s (install writes it; uninstall removes it)", p.Plist)
	say("  the launchd service %s in %s (install loads it; uninstall boots it out)", p.Label, c.domain())
	say("  keys under projects in %s for %s (install, add; Claude Code adds its own fields there)", p.ClaudeJSON, realPath(p.Entry))
	say("    and %s, %s%s; the clean-up removes those absent before", realPath(p.Work), realPath(p.Expire), mailKey(c, p))
	say("  %s/%s* (Claude Code's per-folder data, written by the services; the clean-up removes it)", p.ProjectsDir,
		projectDirName(realPath(p.Root)))
	say("  %s/%s<session id>%s (Claude Code's transcript copy of each session a service starts; the clean-up removes", p.ChildLogs,
		copyPrefix, copySuffix)
	say("    those of the sessions the run recorded)")
	say("  Remote Control sessions in the Claude app under the host name %s", c.HostName)
	if c.Turns {
		say("  with --turns: one turn in a session of the entry for each of turns 1 to 3, one in a session of %s for each of", workName)
		say("    turns 4, 5 and 7 and one in a session of %s; they spend usage and stay in those sessions; their transcripts are", mailName)
		say("    Claude Code's data above, removed with it")
	}
	say("")
	say("Created inside the run folder:")
	made := []string{p.Root, p.DataHome, p.HostTOML + " (" + strings.Join(strings.Fields(c.hostText()), " ") + ")", p.Work, p.Expire,
		p.Backup + " (the backup destination; the backup writes under it)", p.Restored + " (by the restore)",
		p.Ext + " (the run's own extension, written before install)", p.Items + " (by its program)",
		p.IO + " (each command's output files)", p.Data + " (by install)", p.Entry + entryMaker(c)}
	if c.Turns {
		made = append(made, p.Mail)
	}
	if c.From != "" {
		made = append(made, filepath.Join(p.Versions, "<new>")+" (the build under test, and two files that start it at the right moment)",
			p.KeeperFile+", or "+filepath.Base(p.KeeperState)+" beside it before 0.5.0 (written by the keeper; the run adds the update's trial to it while the keeper is stopped)")
	}
	for _, d := range made {
		say("  %s", d)
	}
	files := []string{l.workSettings()}
	if c.Model != "" {
		files = l.modelFiles()
	}
	for _, f := range files {
		say("  %s (%s, written before install)", f, flatJSON(l.settingsText(f)))
	}
	say("  %s (written before install; the memory folder the work folder's settings name, which the backup copies)", p.Probe)
	if c.Model != "" {
		say("  (install takes the entry folder as one that was there, so uninstall --purge leaves it and that file;")
		say("   the checks after uninstall expect only that file in it, and the clean-up removes it with the run folder)")
	}
	say("")
	say("Every nestbox call: the run's environment without NESTBOX_*, CLAUDECODE, CLAUDE_CODE_*, AI_AGENT and COLUMNS, plus")
	say("  %s=%s, started detached from this process (no Claude Code among its ancestors).", dataHomeVar, p.DataHome)
	say("")
	say("Steps:")
	for i, s := range l.steps() {
		if s.action != nil {
			say("%2d. %s", i+1, s.name)
			for _, ln := range s.plan {
				say("      %s", ln)
			}
			continue
		}
		say("%2d. %s", i+1, s.name)
		say("      %s", l.commandLine(s))
	}
	say("")
	say("Waits poll: %s --json every %s.", l.p.Bin+" status", statusPoll)
	if c.Turns {
		say("Turn steps: each PAUSE prints its prompt and waits for whoever runs the tool to give it to the session;")
		say("  the run cannot give a Remote Control session input itself. The prompts, word for word:")
		for i, pr := range turnPrompts {
			say("  %d. %s", i+1, pr)
		}
	} else {
		say("Turn steps: off; no step gives a session a prompt (--turns adds %d, which spend usage).", len(turnPrompts))
	}
	say("")
	say("Clean-up, run always, acting only on what the run started:")
	say("  %s uninstall --purge  [terminal] when the data location is still there", p.Bin)
	say("  launchctl bootout %s when it is still loaded; remove %s when it is still there", c.target(p.Label), p.Plist)
	say("  launchctl bootout waits up to %s for the service to be gone", bootoutWait)
	say("  remove %s/%s* (Claude Code's data for the run's folders; nothing of the owner's)", p.ProjectsDir,
		projectDirName(realPath(p.Root)))
	say("  after uninstall, remove %s/%s<id>%s for each session the run recorded (cse_<id>), nothing else there", p.ChildLogs,
		copyPrefix, copySuffix)
	say("  remove the keys under projects in %s that the run's folders got: %s", p.ClaudeJSON, strings.Join(l.runKeys(), ", "))
	say("  remove %s", p.Root)
	say("  compare the owner's state with the state before; every difference is a failure, but in %s, where the owner's", p.ChildLogs)
	say("    own sessions write while the run goes on: there a copy of the run's left, or another entry gone or smaller, is one")
}

// mailKey names the mail folder's key when the turn steps add it.
func mailKey(c Config, p Paths) string {
	if c.Turns {
		return " and " + realPath(p.Mail)
	}
	return ""
}

// entryMaker says who makes the entry folder.
func entryMaker(c Config) string {
	if c.Model != "" {
		return " (by the run, before install, for its settings file)"
	}
	return " (by install)"
}
