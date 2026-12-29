package programs

import (
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// RunCaller is who asks for a run, as the warden finds it.
type RunCaller struct {
	// Session: Claude asks, by the tool of a session (Tool) or by a command it runs.
	Session, Tool bool
	// Hand: its session was opened by hand.
	Hand bool
	// Unread: which folder that one is in could not be read.
	Unread bool
	// Folder is the listed folder of the session, "" outside them or when it is not
	// known; Address the session's address, for a tool.
	Folder, Address string
	// OwnTerminal: a person at a real terminal asks.
	OwnTerminal bool
}

// outside refuses more than a question of a session opened by hand in no listed folder.
var outside = api.Error{Code: "scope", Exit: api.ExitNotAllowed,
	Message: "This session was opened outside the folders nestbox lists, so it can only ask, not act.",
	Where:   "Open it in a listed folder, or list this folder with 'nestbox add <path>'."}

// unread refuses the same of one whose folder could not be read.
var unread = api.Error{Code: "scope", Exit: api.ExitNotAllowed,
	Message: "nestbox could not read which folder this session runs in, so it can only ask, not act.",
	Where:   "Try again, or open the session again in a listed folder."}

// May says why who may not run the extension's command of the name; nil when it may: a
// query anyone, an action a person at a terminal and a session in a folder the user
// ticked, a change a person at a terminal alone.
func May(x *extform.Installed, who RunCaller, command string) *api.Error {
	c, there := manifest.Command{}, false
	if x.Manifest != nil {
		c, there = x.Manifest.Command(command)
	}
	switch {
	case !there, who.Tool && c.Kind == manifest.Change: // no tool stands for a change
		return Gone(x.Name, command)
	case c.Kind == manifest.Query, c.Kind == manifest.Action && who.Session && x.Record.Allowed[c.Name].In(who.Folder), !who.Session && who.OwnTerminal:
		return nil
	case c.Kind == manifest.Action && who.Hand && who.Folder == "":
		e := outside
		if who.Unread {
			e = unread
		}
		return &e
	case c.Kind == manifest.Action && who.Session:
		return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed, Message: NotAllowed(x.Name, c.Name) + "."}
	}
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host."}
}

// Gone says that a command is not there any more.
func Gone(name, command string) *api.Error {
	return &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
		Message: fmt.Sprintf("'nestbox %s %s' is gone: the extension was changed meanwhile.", name, command)}
}

// Changing refuses a run while a command changes the extension's files.
func Changing(who RunCaller, name string) *api.Error {
	text := name + " is being changed; try again when that is done"
	if who.Tool {
		text += "."
	}
	return &api.Error{Code: extrun.CodeChanging, Exit: api.ExitError, Message: text}
}

// Order is the run of x that a asks for, or why there is none. h is the host as the
// caller finds programs there, folders are the listed ones. What the program finds in
// its variables is made for it.
func Order(lay layout.Layout, x *extform.Installed, a extrun.RunArgs, who RunCaller, h manifest.Host, now time.Time, folders []string) (extrun.RunReply, *api.Error) {
	name := fmt.Sprintf("'nestbox %s %s'", x.Name, a.Command)
	if x.Manifest == nil || x.Problem != "" {
		return extrun.RunReply{}, cannotRun(x, who, x.Problem, x.Fix)
	}
	if un := x.Manifest.Unmet(h); len(un) > 0 {
		return extrun.RunReply{}, cannotRun(x, who, un[0], "")
	}
	c, there := x.Manifest.Command(a.Command)
	switch {
	case !there, who.Tool && (c.Disabled != "" || c.Kind == manifest.Change):
		return extrun.RunReply{}, Gone(x.Name, a.Command)
	case c.Disabled != "":
		return extrun.RunReply{}, &api.Error{Code: extrun.CodeUnusable, Exit: api.ExitError, Message: name + " is turned off: " + c.Disabled}
	}
	flags, words := map[string]string{}, api.Plain(a.Args)
	for name, v := range a.Flags {
		flags[name] = string(v)
	}
	var err error
	if who.Tool {
		flags, words, err = c.FromJSON(a.Input)
	}
	var values manifest.Values
	if err == nil {
		for name, at := range a.Times {
			if _, given := flags[name]; given {
				flags[name] = at
			}
		}
		values, err = c.Bind(flags, words, manifest.Places{Dir: string(a.Dir), Home: lay.Home, Now: now, Folders: folders})
	}
	if err != nil {
		text := err.Error()
		if who.Tool {
			text = name + ": " + text + "."
		}
		return extrun.RunReply{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: text}
	}
	if e := May(x, who, a.Command); e != nil {
		return extrun.RunReply{}, e
	}
	if err := makeDirs(lay, x); err != nil {
		return extrun.RunReply{}, &api.Error{Code: extrun.CodeFailed, Exit: api.ExitError, Message: name + " failed: " + err.Error() + "."}
	}
	r := Run{Layout: lay, Ext: x, Command: c, Values: values, Caller: ByUser, Dir: string(a.Dir)}
	if who.Session {
		r.Caller = BySession
	}
	if who.Tool {
		r.Folder, r.Session = who.Folder, who.Address
	}
	p := r.program()
	out := extrun.RunReply{Kind: c.Kind, Name: p.Name, Program: api.Texts(p.Args), Dir: api.Text(p.Dir), Variables: map[string]api.Text{}, Path: api.Texts(p.Path),
		TimeoutMS: c.Limit().Milliseconds(), Output: c.Output}
	for name, v := range p.Variables {
		out.Variables[name] = api.Text(v)
	}
	if c.Output != nil {
		out.RowsOf = c.Output.Rows
	}
	return out, nil
}

// cannotRun is the error of an extension none of whose commands runs.
func cannotRun(x *extform.Installed, who RunCaller, problem, fix string) *api.Error {
	text := x.Name + " cannot be used: " + problem
	if fix != "" {
		text += "; " + fix
		if who.Tool {
			text += " in a terminal on the host"
		}
	}
	if who.Tool {
		text += "."
	}
	return &api.Error{Code: extrun.CodeUnusable, Exit: api.ExitError, Message: text}
}
