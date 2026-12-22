package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/proc"
	"nestbox/internal/textfmt"
)

// codeExtension is the reason code of an extension's command that failed.
const codeExtension = "extension_failed"

// failure is the error of an extension's command that failed.
func failure(format string, a ...any) *api.Error {
	return &api.Error{Code: codeExtension, Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
}

// unusable is the error of an extension that cannot be installed or run.
func unusable(format string, a ...any) *api.Error {
	return &api.Error{Code: "extension_unusable", Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
}

// installed opens an installed extension and adds its commands to the table,
// so that they are found, parsed and explained like nestbox's own; nil when
// no extension has the name.
func (r *run) installed(name string) *extension.Installed {
	x, err := extension.Open(r.env.Layout, r.extensionHost(), name)
	if err != nil {
		return nil
	}
	r.addExtension(x)
	return x
}

func (r *run) addExtension(x *extension.Installed) {
	if x.Manifest == nil {
		return
	}
	r.t.about[x.Name] = x.Manifest.Brief
	for _, c := range x.Manifest.Commands {
		if c.Name != "" {
			r.t.cmds = append(r.t.cmds, extensionCommand(x, c))
		}
	}
}

// extensions opens every installed extension, for the help.
func (r *run) extensions() []*extension.Installed {
	list := extension.List(r.env.Layout, r.extensionHost())
	for _, x := range list {
		r.addExtension(x)
	}
	return list
}

// extensionCommand is an extension's command as the command line handles a
// declared one. It is made while nestbox runs, so it is no declaration of the
// program and stands in no document.
func extensionCommand(x *extension.Installed, c extension.Command) command {
	var d decl.Command
	d.Name = x.Name + " " + c.Name
	d.Brief, d.Help, d.Group = c.Brief, c.Help, x.Name
	d.Kind = map[string]decl.CommandKind{extension.Query: decl.CommandQuery, extension.Action: decl.CommandAction,
		extension.Change: decl.CommandChange}[c.Kind]
	d.NoFields = c.Output == nil
	docs := map[string]string{}
	form := []string{"nestbox", d.Name}
	for _, a := range c.Args {
		f := "<" + a.Name + ">"
		docs[f] = withChoices(a.Brief, a.Choices)
		if a.Many {
			f += "..."
		}
		if a.Optional {
			f = "[" + f + "]"
		}
		form = append(form, f)
	}
	for _, f := range c.Flags {
		o := decl.Flag{Name: f.Name, Doc: withChoices(f.Brief, f.Choices)}
		switch f.Type {
		case extension.TypeSwitch:
		case extension.TypeNumber:
			o.Value = "n"
		case extension.TypePath:
			o.Value = "path"
		default:
			o.Value = f.Name
		}
		d.Flags = append(d.Flags, o)
		if o.Value == "" {
			form = append(form, "[--"+o.Name+"]")
		} else {
			form = append(form, "[--"+o.Name+" <"+o.Value+">]")
		}
	}
	d.Synopsis = strings.Join(form, " ")
	for _, e := range c.Examples {
		d.Examples = append(d.Examples, decl.Example{Line: "nestbox " + x.Name + " " + e})
	}
	if c.Output != nil {
		d.List = &decl.List{Rows: "rows", Empty: "No rows."}
		for i, col := range c.Output.Columns {
			d.List.Columns = append(d.List.Columns, decl.Column{Head: col.Head, Field: col.Field, Time: col.As == extension.AsTime,
				Bytes: col.As == extension.AsBytes, Seconds: col.As == extension.AsSeconds, Text: i > 0 && col.As == extension.AsText})
		}
	}
	return command{Command: d, words: strings.Fields(d.Name), pos: positionals(d), ext: x, extCommand: c, argDocs: docs}
}

func withChoices(brief string, choices []string) string {
	if len(choices) == 0 {
		return brief
	}
	return brief + ": " + strings.Join(choices, ", ")
}

// dispatchExtension runs a command line whose first word is an installed
// extension's name.
func (r *run) dispatchExtension(x *extension.Installed, args, shared []string) int {
	all := append(append([]string{}, shared...), args...)
	r.json = hasOption(all, "--json")
	if c, rest, ok := r.t.find(args); ok {
		r.json = false
		return r.runCommand(c, append(shared, rest...))
	}
	if x.Manifest == nil {
		return r.extensionProblem(x)
	}
	if len(args) == 1 || strings.HasPrefix(args[1], "-") {
		for _, a := range args[1:] {
			if a != "-h" && a != "--help" && a != "--json" && a != "--plain" {
				return r.usageError(fmt.Sprintf("unknown option %s", a), "nestbox "+x.Name+" <command> [options]")
			}
		}
		r.nounHelp(x.Name, r.t.under([]string{x.Name}))
		return api.ExitOK
	}
	return r.usageError(fmt.Sprintf("unknown command %q", x.Name+" "+args[1]), "nestbox "+x.Name+" <command> [options]")
}

func hasOption(args []string, name string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == name {
			return true
		}
	}
	return false
}

// extensionProblem says why an extension's commands do not run.
func (r *run) extensionProblem(x *extension.Installed) int {
	msg := fmt.Sprintf("%s cannot be used: %s", x.Name, x.Problem)
	if x.Fix != "" {
		msg += "; " + x.Fix
	}
	return r.printError(unusable("%s", msg))
}

// runExtension runs an extension's command for a person at a terminal, a
// script or a session's command.
func (r *run) runExtension(c command, p parsed) int {
	x, name := c.ext, "'nestbox "+c.Name+"'"
	switch {
	case x.Problem != "":
		return r.extensionProblem(x)
	case c.extCommand.Disabled != "":
		return r.printError(unusable("%s is turned off: %s", name, c.extCommand.Disabled))
	}
	flags := map[string]string{}
	for f, v := range p.flags {
		if len(v) > 1 {
			return r.usage(&c, "option --%s is given twice", f)
		}
		if flags[f] = v[0]; flagValue(c, f) == "" {
			flags[f] = extension.On
		}
	}
	dir, err := r.env.Getwd()
	if err != nil {
		return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The current folder cannot be read: " + err.Error() + "."})
	}
	at := extension.Places{Dir: dir, Home: r.env.Layout.Home, Now: r.env.Clock.Now(), Zone: r.zone}
	if _, ok := flags["folder"]; ok && r.env.Folders != nil {
		at.Folders = append([]string{}, r.env.Folders()...)
	}
	values, err := c.extCommand.Bind(flags, p.args, at)
	if err != nil {
		return r.usage(&c, "%v", err)
	}
	session := r.env.FromClaude != nil && r.env.FromClaude()
	if e := r.mayRun(c, session); e != nil {
		return r.printError(e)
	}
	return r.startExtension(c, values, dir, session)
}

// mayRun is who may run an extension's command from the command line: a
// query anyone; an action a person at a terminal, and a session where the
// user allowed it; a change only a person at a terminal.
func (r *run) mayRun(c command, session bool) *api.Error {
	kind := c.extCommand.Kind
	switch {
	case kind == extension.Query:
		return nil
	case session && kind == extension.Action:
		if c.ext.Record.Allowed[c.extCommand.Name].ByHand {
			return nil
		}
		return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed, Message: extension.NotAllowed(c.ext.Name, c.extCommand.Name)}
	}
	return r.ownTerminal()
}

func (r *run) startExtension(c command, values extension.Values, dir string, session bool) int {
	do := extension.Run{Ext: c.ext, Command: c.extCommand, Values: values, Caller: extension.ByUser, Dir: dir, Environ: r.env.Environ(),
		Stdin: r.env.Stdin, Stderr: r.env.Stderr, Timeout: c.extCommand.Limit(), Clock: r.env.Clock,
		Apart: c.extCommand.Kind == extension.Query || !r.env.Terminal}
	if session {
		do.Caller = extension.BySession
	}
	if f, ok := r.env.Stdin.(*os.File); ok && do.Apart && proc.IsTerminal(f.Fd()) {
		do.Stdin = nil // a program outside the terminal's group would stop at reading it
	}
	asText := r.json && c.List == nil && c.extCommand.Kind != extension.Change
	told := &toldWriter{w: r.env.Stderr}
	switch {
	case c.List == nil && !asText:
		do.Stdout = r.env.Stdout
	case r.json:
		do.Stderr = nil
	default:
		do.Stderr = told
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.hear()
	term := make(chan os.Signal, 1) // as from timeout or cron: the program would outlive nestbox
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	go func() {
		// At a terminal the program hears Ctrl+C itself; nestbox only waits.
		for {
			select {
			case <-ctx.Done():
				return
			case <-term:
				cancel()
			case <-r.sig:
				if do.Apart {
					cancel()
				}
			}
		}
	}()
	res, err := do.Do(ctx)
	name := "'nestbox " + c.Name + "'"
	fail := func(code int, format string, a ...any) int {
		return r.printError(&api.Error{Code: codeExtension, Exit: code, Message: name + " " + fmt.Sprintf(format, a...)})
	}
	switch {
	case err != nil:
		return fail(api.ExitError, "failed: %v", err)
	case res.TimedOut:
		return fail(api.ExitError, "did not end within %s and was stopped", textfmt.Duration(do.Timeout))
	case res.Code != api.ExitOK:
		if r.json && do.Stdout == nil {
			return r.emitFailure(res, name)
		}
		if do.Stderr == io.Writer(told) && !told.any && !res.Stopped {
			fail(res.Code, "failed and gave no reason")
		}
		return res.Code
	case asText:
		return r.emitJSON(map[string]any{"schema": answerSchema, "text": string(res.Stdout)})
	case c.List == nil:
		return api.ExitOK
	}
	rows, err := c.extCommand.Output.Read(res.Stdout)
	if err != nil {
		return fail(api.ExitError, "printed what its extension does not declare: %v", err)
	}
	data, err := json.Marshal(map[string]any{"rows": rows})
	if err != nil {
		return fail(api.ExitError, "failed: %v", err)
	}
	return r.showList(c, data)
}

// emitFailure is the JSON error object of a program that failed, with what it
// said on standard error.
func (r *run) emitFailure(res extension.Result, name string) int {
	e := &api.Error{Code: codeExtension, Exit: res.Code, Message: res.Reason()}
	if e.Message == "" {
		e.Message = name + " failed and gave no reason"
	}
	r.emitJSON(map[string]*api.Error{"error": e})
	return res.Code
}

// toldWriter passes on a program's messages and knows whether there was one.
type toldWriter struct {
	w   io.Writer
	any bool
}

func (t *toldWriter) Write(p []byte) (int, error) {
	t.any = t.any || len(bytes.TrimSpace(p)) > 0
	return t.w.Write(p)
}

// extensionRows are the lines of the help's list of extensions.
func extensionRows(list []*extension.Installed) [][2]string {
	var rows [][2]string
	for _, x := range list {
		brief := "problem; run 'nestbox extensions' to see it"
		if x.Manifest != nil {
			brief = x.Manifest.Brief
		}
		rows = append(rows, [2]string{x.Name, brief})
	}
	return rows
}
