package extrun

import (
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/api"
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
	Run       string `json:"run" doc:"the run, by the request that asked for it"`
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
	Flags map[string]api.Text `json:"flags,omitempty" doc:"the options given, by their names, as they were typed"`
	Args  []api.Text          `json:"args,omitempty" doc:"the arguments given, in order"`
	Input json.RawMessage     `json:"input,omitempty" doc:"for a tool, the object of its fields in place of both"`
	// Times are what the options since and until say, read where they were typed: the
	// caller's zone is not the warden's.
	Times map[string]string `json:"times,omitempty" doc:"the options since and until as times in UTC, where they read as such"`
	Dir   api.Text          `json:"dir" doc:"the caller's working folder, where the program runs and a relative path starts"`
	Path  api.Text          `json:"path,omitempty" doc:"the caller's PATH, where the program finds what it needs"`
}

// Given are the arguments of a command line.
func (a RunArgs) Given(flags map[string]string, args []string) RunArgs {
	a.Flags, a.Args = map[string]api.Text{}, api.Texts(args)
	for name, v := range flags {
		a.Flags[name] = api.Text(v)
	}
	return a
}

// From fills in what the caller's process says of itself: its working folder, the PATH
// of its environment, and what the times given mean in its zone at now.
func (a RunArgs) From(dir string, environ []string, now time.Time, zone *time.Location) RunArgs {
	a.Dir = api.Text(dir)
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			a.Path = api.Text(v)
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
	Kind      string              `json:"kind" doc:"the command's kind: query, action or change"`
	Name      string              `json:"name" doc:"what a failure to start the program calls it"`
	Program   []api.Text          `json:"program" doc:"the program and its arguments"`
	Dir       api.Text            `json:"dir" doc:"the folder it runs in"`
	Variables map[string]api.Text `json:"variables" doc:"the variables it gets beside the caller's own"`
	Path      []api.Text          `json:"path" doc:"the folders that come first in its PATH"`
	TimeoutMS int64               `json:"timeout_ms" doc:"after how long it is ended; 0 for never"`
	Output    *manifest.Output    `json:"output" doc:"the form of the rows it prints; null for a command that prints as it likes"`
	RowsOf    string              `json:"rows_of,omitempty" doc:"the member that holds the rows, where it prints a JSON object"`
}

// Start is the run as the caller starts it, in the environment environ.
func (r RunReply) Start(environ []string) Program {
	variables := map[string]string{}
	for name, v := range r.Variables {
		variables[name] = string(v)
	}
	return Program{Name: r.Name, Args: api.Plain(r.Program), Variables: variables, Path: api.Plain(r.Path), Dir: string(r.Dir), Environ: environ,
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
