package main

// What a program of the host may do without a terminal: nothing but what the
// setting actions.unattended lets it, which is off, and with it on restart one
// folder, never every one. The work folder is restarted: it has just been, and
// nothing after waits for it.

import (
	"fmt"
	"strings"
	"time"
)

const unattendedKey = "actions.unattended"

func (l *live) unattendedStep() step {
	set := l.p.Bin + " settings set " + unattendedKey
	return step{name: "what a program without a terminal may do", action: (*live).withoutTerminal,
		plan: []string{
			l.p.Bin + " restart " + workName + " --now: exit 3, naming " + unattendedKey,
			set + " true  [terminal, yes typed]",
			l.p.Bin + " restart " + workName + " --now: exit 0, " + workName + " restarted and online again",
			l.p.Bin + " restart --all: exit 3",
			set + " false  [terminal, yes typed], whatever was found",
		}}
}

func (l *live) withoutTerminal() []string {
	r, out := l.refused("restart", workName, "--now")
	if !strings.Contains(r.Stderr, unattendedKey) {
		out = append(out, "the refusal does not name "+unattendedKey)
	}
	out = append(out, l.setUnattended("true")...)
	out = append(out, l.programRestarts()...)
	_, p := l.refused("restart", "--all")
	out = append(out, p...)
	return append(out, l.setUnattended("false")...)
}

// refused runs a command without a terminal that is to end with 3.
func (l *live) refused(args ...string) (Result, []string) {
	r := l.nestbox(l.context(), false, false, false, args...)
	l.record(l.commandLine(step{args: args}), r)
	return r, l.outputProblems(r, false, 3)
}

// setUnattended sets the key at a terminal, which asks, and reads it back.
func (l *live) setUnattended(value string) []string {
	r, out := l.call(true, "settings", "set", unattendedKey, value)
	if ended(r) && r.Answered == 0 {
		out = append(out, "settings set "+unattendedKey+" "+value+" asked no question")
	}
	return append(out, l.pollFor(unattendedKey+" is "+value, func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "settings", "--json")
		v, _ := settingValue(r.Stdout, unattendedKey)
		return v == value, orNone(v)
	})...)
}

// programRestarts: with the setting on the folder is restarted because it was
// asked for, and comes online again.
func (l *live) programRestarts() []string {
	if out := l.beforeRestart(); out != nil {
		return out
	}
	r, out := l.call(false, "restart", workName, "--now")
	if !ended(r) {
		return out
	}
	return append(out, l.restarted()...)
}

// beforeRestart notes the work folder's last restart, before another is ordered. The
// status gives it in whole seconds, so the next one waits until that second is over.
func (l *live) beforeRestart() []string {
	if out := l.pollFor("the last restart of "+workName+" is known", func() (bool, string) {
		d, _, ok := l.status(l.context())
		l.lastRestart, _ = d.lastRestart(workName)
		return ok, "no answer"
	}); out != nil {
		return out
	}
	if at, err := time.Parse(time.RFC3339, l.lastRestart); err == nil {
		if left := at.Add(time.Second).Sub(l.clk.Now()); left > 0 {
			_ = l.clk.Sleep(l.context(), min(left, time.Second)) // an interrupt ends the next wait
		}
	}
	return nil
}

// restarted waits until the work folder has a new process, asked for, and it is online:
// until then the one before still answers, online.
func (l *live) restarted() []string {
	why := ""
	out := l.pollFor(workName+" is restarted", func() (bool, string) {
		d, _, _ := l.status(l.context())
		at := ""
		at, why = d.lastRestart(workName)
		return at != "" && at != l.lastRestart, "restart " + orNone(at)
	})
	if out != nil {
		return out
	}
	if why != "requested" {
		out = append(out, fmt.Sprintf("the last restart of %s is %s, not requested", workName, orNone(why)))
	}
	return append(out, l.waitState(workName, "online")...)
}

// lastRestart is when and why a folder was last restarted, "" for never.
func (d statusDoc) lastRestart(short string) (at, reason string) {
	for _, f := range d.Folders {
		if m, ok := f["last_restart"].(map[string]any); ok && f["folder"] == short {
			at, _ = m["at"].(string)
			reason, _ = m["reason"].(string)
		}
	}
	return at, reason
}
