package extcmd

import (
	"fmt"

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
		return r.Result("%s's background service is on already%s; it runs whenever nestbox does, until %s.", x.Name, stateOf(r, x.Name), stop)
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
		made.said = fmt.Sprintf("%s's background service is started; it runs whenever nestbox does, until %s.", x.Name, stop)
	} else {
		without := ""
		if w := x.Manifest.Service.Without; w != "" {
			without = ": " + w
		}
		made.said = fmt.Sprintf("%s's background service is stopped and stays off%s; %s starts it again.", x.Name, without, start)
	}
	return finish(r, x.Name, "", made)
}

// stateOf is how the service stands now, in brackets; "" where that is not known.
func stateOf(r *console.Run, name string) string {
	list, e := find(r, name)
	if e != nil || len(list) != 1 || list[0].Service == nil || list[0].Service.State == "" {
		return ""
	}
	return " (" + string(list[0].Service.State) + ")"
}
