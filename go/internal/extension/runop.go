package extension

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// OpRun is the operation that whoever starts an extension's command asks first: the
// warden alone knows who asks, what the user lets it run, and what is installed.
const OpRun = "extension_run"

// OpRunEnded is what the tool process says once a run is over: its own process goes on,
// so nothing else tells of it.
const OpRunEnded = "extension_run_ended"

// RunEndedArgs name the run.
type RunEndedArgs struct {
	Extension string `json:"extension" doc:"the extension"`
	Run       string `json:"run" doc:"the run, as its answer named it"`
}

// Reason codes of a run that is refused, beside the socket's own.
const (
	CodeFailed   = "extension_failed"   // it, or what it needs, failed
	CodeUnusable = "extension_unusable" // it, or this command of it, cannot be run as it stands
	CodeChanging = "extension_changing" // another command is changing it
)

// RunArgs name the command and what it was given.
type RunArgs struct {
	Extension string `json:"extension" doc:"the installed extension's name"`
	Command   string `json:"command" doc:"the command's name"`
	// A command line gives options and arguments, a tool its fields.
	Flags map[string]Text `json:"flags,omitempty" doc:"the options given, by their names, as they were typed"`
	Args  []Text          `json:"args,omitempty" doc:"the arguments given, in order"`
	Input json.RawMessage `json:"input,omitempty" doc:"for a tool, the object of its fields in place of both"`
	// Times are what the options since and until say, read where they were typed: the
	// caller's zone is not the warden's.
	Times map[string]string `json:"times,omitempty" doc:"the options since and until as times in UTC, where they read as such"`
	Dir   Text              `json:"dir" doc:"the caller's working folder, where the program runs and a relative path starts"`
	Path  Text              `json:"path,omitempty" doc:"the caller's PATH, where the program finds what it needs"`
}

// Text is a text of the system's, which need not be UTF-8: a path, an argument. In
// JSON it is a text, and one that is no UTF-8 an object with its bytes.
type Text string

type textBytes struct {
	Bytes []byte `json:"bytes"`
}

func (t Text) MarshalJSON() ([]byte, error) {
	if utf8.ValidString(string(t)) {
		return json.Marshal(string(t))
	}
	return json.Marshal(textBytes{[]byte(t)})
}

func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	err := json.Unmarshal(b, &s)
	if err != nil {
		var raw textBytes
		if json.Unmarshal(b, &raw) != nil {
			return err
		}
		s = string(raw.Bytes)
	}
	*t = Text(s)
	return nil
}

func texts(in []string) []Text {
	out := make([]Text, len(in))
	for i, s := range in {
		out[i] = Text(s)
	}
	return out
}

func plain(in []Text) []string {
	out := make([]string, len(in))
	for i, t := range in {
		out[i] = string(t)
	}
	return out
}

// Given are the arguments of a command line.
func (a RunArgs) Given(flags map[string]string, args []string) RunArgs {
	a.Flags, a.Args = map[string]Text{}, texts(args)
	for name, v := range flags {
		a.Flags[name] = Text(v)
	}
	return a
}

// From fills in what the caller's process says of itself: its working folder, the PATH
// of its environment, and what the times given mean in its zone at now.
func (a RunArgs) From(dir string, environ []string, now time.Time, zone *time.Location) RunArgs {
	a.Dir = Text(dir)
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			a.Path = Text(v)
		}
	}
	var fields map[string]any
	_ = json.Unmarshal(a.Input, &fields)
	for _, name := range []string{"since", "until"} {
		text := string(a.Flags[name])
		if s, ok := fields[name].(string); ok {
			text = s
		}
		if t, err := textfmt.ReadTime(text, now, zone); text != "" && err == nil {
			if a.Times == nil {
				a.Times = map[string]string{}
			}
			a.Times[name] = t.UTC().Format(time.RFC3339)
		}
	}
	return a
}

// RunReply is a run the caller may start, whole: it reads nothing of the extension
// for it. A secret stands in it by the path of its file alone.
type RunReply struct {
	Run       string           `json:"run" doc:"the run, as a tool process names it once it is over"`
	Kind      string           `json:"kind" doc:"the command's kind: query, action or change"`
	Name      string           `json:"name" doc:"what a failure to start the program calls it"`
	Program   []Text           `json:"program" doc:"the program and its arguments"`
	Dir       Text             `json:"dir" doc:"the folder it runs in"`
	Variables map[string]Text  `json:"variables" doc:"the variables it gets beside the caller's own"`
	Path      []Text           `json:"path" doc:"the folders that come first in its PATH"`
	TimeoutMS int64            `json:"timeout_ms" doc:"after how long it is ended; 0 for never"`
	Output    *manifest.Output `json:"output" doc:"the form of the rows it prints; null for a command that prints as it likes"`
	RowsOf    string           `json:"rows_of,omitempty" doc:"the member that holds the rows, where it prints a JSON object"`
}

// Start is the run as the caller starts it, in the environment environ.
func (r RunReply) Start(environ []string) Program {
	variables := map[string]string{}
	for name, v := range r.Variables {
		variables[name] = string(v)
	}
	return Program{Name: r.Name, Args: plain(r.Program), Variables: variables, Path: plain(r.Path), Dir: string(r.Dir), Environ: environ,
		Timeout: time.Duration(r.TimeoutMS) * time.Millisecond}
}

// Rows is the form of the rows it prints; nil for a command that prints as it likes.
func (r RunReply) Rows() *manifest.Output {
	if r.Output == nil {
		return nil
	}
	o := *r.Output
	o.Rows = r.RowsOf
	return &o
}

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
func (x *Installed) May(who RunCaller, command string) *api.Error {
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
	return &api.Error{Code: CodeChanging, Exit: api.ExitError, Message: text}
}

// Order is the run that a asks for, or why there is none. h is the host as the
// caller finds programs there, folders are the listed ones. What the program finds in
// its variables is made for it.
func (x *Installed) Order(a RunArgs, who RunCaller, h manifest.Host, now time.Time, folders []string) (RunReply, *api.Error) {
	name := fmt.Sprintf("'nestbox %s %s'", x.Name, a.Command)
	if x.Manifest == nil || x.Problem != "" {
		return RunReply{}, x.cannotRun(who, x.Problem, x.Fix)
	}
	if un := x.Manifest.Unmet(h); len(un) > 0 {
		return RunReply{}, x.cannotRun(who, un[0], "")
	}
	c, there := x.Manifest.Command(a.Command)
	switch {
	case !there, who.Tool && (c.Disabled != "" || c.Kind == manifest.Change):
		return RunReply{}, Gone(x.Name, a.Command)
	case c.Disabled != "":
		return RunReply{}, &api.Error{Code: CodeUnusable, Exit: api.ExitError, Message: name + " is turned off: " + c.Disabled}
	}
	flags, words := map[string]string{}, plain(a.Args)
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
		values, err = c.Bind(flags, words, manifest.Places{Dir: string(a.Dir), Home: x.lay.Home, Now: now, Folders: folders})
	}
	if err != nil {
		text := err.Error()
		if who.Tool {
			text = name + ": " + text + "."
		}
		return RunReply{}, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: text}
	}
	if e := x.May(who, a.Command); e != nil {
		return RunReply{}, e
	}
	if err := x.makeDirs(); err != nil {
		return RunReply{}, &api.Error{Code: CodeFailed, Exit: api.ExitError, Message: name + " failed: " + err.Error() + "."}
	}
	r := Run{Ext: x, Command: c, Values: values, Caller: ByUser, Dir: string(a.Dir)}
	if who.Session {
		r.Caller = BySession
	}
	if who.Tool {
		r.Folder, r.Session = who.Folder, who.Address
	}
	p := r.program()
	out := RunReply{Kind: c.Kind, Name: p.Name, Program: texts(p.Args), Dir: Text(p.Dir), Variables: map[string]Text{}, Path: texts(p.Path),
		TimeoutMS: c.Limit().Milliseconds(), Output: c.Output}
	for name, v := range p.Variables {
		out.Variables[name] = Text(v)
	}
	if c.Output != nil {
		out.RowsOf = c.Output.Rows
	}
	return out, nil
}

// cannotRun is the error of an extension none of whose commands runs.
func (x *Installed) cannotRun(who RunCaller, problem, fix string) *api.Error {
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
	return &api.Error{Code: CodeUnusable, Exit: api.ExitError, Message: text}
}
