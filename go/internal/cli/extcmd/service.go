package extcmd

import (
	"fmt"
	"strings"

	"nestbox/internal/cli/console"
	"nestbox/internal/extform"
)

// Start turns the background service of an extension on, and Stop off, until the other is
// typed: the choice that the menu of Set has a row for. The command is the yes.
func Start(r *console.Run, c console.Command, p console.Parsed) int { return runs(r, c, p, true) }

// Stop is the other of the two.
func Stop(r *console.Run, c console.Command, p console.Parsed) int { return runs(r, c, p, false) }

func runs(r *console.Run, c console.Command, p console.Parsed, on bool) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	x, _, e := open(r, p.Args[0])
	switch {
	case e != nil:
		return r.PrintError(e)
	case x.Manifest == nil:
		return cannotBeUsed(r, x.Name, x.Unusable())
	case x.Manifest.Service == nil:
		return r.PrintError(failure("%s has no background service.", x.Name))
	case on && x.ServiceHeld():
		return r.PrintError(failure("%s gained its background service since it was added, and you have not been asked about it; "+
			"run 'nestbox extensions update %s', which shows what it may do and asks.", x.Name, x.Name))
	}
	start, stop := "'nestbox extensions start "+x.Name+"'", "'nestbox extensions stop "+x.Name+"'"
	if on == !x.Record.ServiceOff && !x.ServiceHeld() {
		if !on {
			return r.Result("%s's background service is off already; %s starts it.", x.Name, start)
		}
		state, yet := standsNow(r, x.Name)
		if state != "" {
			state = " (" + state + ")"
		}
		return r.Result("%s's background service is on already%s; it runs whenever nestbox does, until %s.%s", x.Name, state, stop, yet)
	}
	made, e := change(r, extform.KindSet, extform.SetContent{Extension: x.Name, From: x.Revision, ServiceAlone: true,
		Choices: extform.Wanted{Service: &extform.ServiceChoice{On: on}}}, nil)
	if e != nil {
		return r.PrintError(e)
	}
	if made.State != "applied" { // nestbox goes on with it by itself
		return finish(r, x.Name, "", made)
	}
	if on {
		is := "started"
		_, yet := standsNow(r, x.Name)
		if yet != "" {
			is = "on"
		}
		made.said = fmt.Sprintf("%s's background service is %s; it runs whenever nestbox does, until %s.%s", x.Name, is, stop, yet)
	} else {
		without := ""
		if w := x.Manifest.Service.Without; w != "" {
			without = ": " + strings.TrimSuffix(w, ".")
		}
		made.said = fmt.Sprintf("%s's background service is stopped and stays off%s; %s starts it again.", x.Name, without, start)
	}
	return finish(r, x.Name, "", made)
}

// standsNow is the state of the service, "" where that is not known, and what keeps the
// extension from running, as a sentence; "" for nothing.
func standsNow(r *console.Run, name string) (state, yet string) {
	list, e := find(r, name)
	if e != nil || len(list) != 1 {
		return "", ""
	}
	x := list[0]
	if x.Service != nil {
		state = x.Service.State
	}
	if x.State == extform.HealthProblem && x.Reason != "" {
		yet = " Its state is problem: " + strings.TrimSuffix(x.Reason, ".") + "."
	}
	return state, yet
}
