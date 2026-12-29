package extcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/proc"
	"nestbox/internal/textfmt"
)

// Run runs an extension's command for a person at a terminal, a
// script or a session's command.
func Run(r *console.Run, c console.Command, p console.Parsed) int {
	name := "'nestbox " + c.Name + "'"
	// What is run is read from its files, once the warden said that it is there.
	x, e := open(r, c.Ext.Name)
	if e != nil {
		return r.PrintError(e)
	}
	if x.Problem != "" {
		return cannotBeUsed(r, x.Name, x.Unusable())
	}
	cmd, there := x.Manifest.Command(c.ExtCommand.Name)
	switch {
	case !there:
		return r.PrintError(failure("%s is gone: the extension was changed meanwhile.", name))
	case c.ExtCommand.Disabled != "":
		return r.PrintError(unusable("%s is turned off: %s", name, c.ExtCommand.Disabled))
	}
	flags := map[string]string{}
	for f, v := range p.Flags {
		if len(v) > 1 {
			return r.Usage(&c, "option --%s is given twice", f)
		}
		if flags[f] = v[0]; console.FlagValue(c, f) == "" {
			flags[f] = manifest.On
		}
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The current folder cannot be read: " + err.Error() + "."})
	}
	at := manifest.Places{Dir: dir, Home: r.Env.Layout.Home, Now: r.Env.Clock.Now(), Zone: r.Zone}
	if _, ok := flags["folder"]; ok && r.Env.Folders != nil {
		at.Folders = append([]string{}, r.Env.Folders()...)
	}
	values, err := cmd.Bind(flags, p.Args, at)
	if err != nil {
		return r.Usage(&c, "%v", err)
	}
	session := r.Env.FromClaude != nil && r.Env.FromClaude()
	if e := mayRun(r, x, cmd, session); e != nil {
		return r.PrintError(e)
	}
	return start(r, c, x, cmd, values, dir, session)
}

// mayRun is who may run an extension's command from the command line: a
// query anyone; an action a person at a terminal, and a session where the
// user allowed it; a change only a person at a terminal.
func mayRun(r *console.Run, x *extension.Installed, c manifest.Command, session bool) *api.Error {
	kind := c.Kind
	switch {
	case kind == manifest.Query:
		return nil
	case session && kind == manifest.Action:
		if x.Record.Allowed[c.Name].ByHand {
			return nil
		}
		return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed, Message: extension.NotAllowed(x.Name, c.Name)}
	}
	return OwnTerminal(r)
}

// OwnTerminal refuses a command that asks a person: run by a session, from a
// script or piped.
func OwnTerminal(r *console.Run) *api.Error {
	if r.Env.Terminal && (r.Env.FromClaude == nil || !r.Env.FromClaude()) {
		return nil
	}
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host."}
}

func start(r *console.Run, c console.Command, x *extension.Installed, cmd manifest.Command, values manifest.Values, dir string, session bool) int {
	do := extension.Run{Ext: x, Command: cmd, Values: values, Caller: extension.ByUser, Dir: dir, Environ: r.Env.Environ(),
		Stdin: r.Env.Stdin, Stderr: r.Env.Stderr, Timeout: cmd.Limit(), Clock: r.Env.Clock,
		Apart: cmd.Kind == manifest.Query || !r.Env.Terminal}
	if session {
		do.Caller = extension.BySession
	}
	if f, ok := r.Env.Stdin.(*os.File); ok && do.Apart && proc.IsTerminal(f.Fd()) {
		do.Stdin = nil // a program outside the terminal's group would stop at reading it
	}
	asText := r.JSON && c.List == nil && cmd.Kind != manifest.Change
	told := &toldWriter{w: r.Env.Stderr}
	switch {
	case c.List == nil && !asText:
		do.Stdout = r.Env.Stdout
	case r.JSON:
		do.Stderr = nil
	default:
		do.Stderr = told
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.Hear()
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
			case <-r.Sig:
				if do.Apart {
					cancel()
				}
			}
		}
	}()
	res, err := do.Do(ctx)
	name := "'nestbox " + c.Name + "'"
	fail := func(code int, format string, a ...any) int {
		return r.PrintError(&api.Error{Code: codeExtension, Exit: code, Message: name + " " + fmt.Sprintf(format, a...)})
	}
	switch {
	case err != nil:
		return fail(api.ExitError, "failed: %v", err)
	case res.TimedOut:
		return fail(api.ExitError, "did not end within %s and was stopped", textfmt.Duration(do.Timeout))
	case res.Code != api.ExitOK:
		if r.JSON && do.Stdout == nil {
			return emitFailure(r, res, name)
		}
		if do.Stderr == io.Writer(told) && !told.any && !res.Stopped {
			fail(res.Code, "failed and gave no reason")
		}
		return res.Code
	case asText:
		return r.EmitOwn(map[string]any{"text": string(res.Stdout)})
	case c.List == nil:
		return api.ExitOK
	}
	rows, err := cmd.Output.Read(res.Stdout)
	if err != nil {
		return fail(api.ExitError, "printed what its extension does not declare: %v", err)
	}
	data, err := json.Marshal(map[string]any{"rows": rows})
	if err != nil {
		return fail(api.ExitError, "failed: %v", err)
	}
	return r.ShowList(c, data)
}

// emitFailure is the JSON error object of a program that failed, with what it
// said on standard error.
func emitFailure(r *console.Run, res extension.Result, name string) int {
	e := &api.Error{Code: codeExtension, Exit: res.Code, Message: res.Reason()}
	if e.Message == "" {
		e.Message = name + " failed and gave no reason"
	}
	r.EmitError(e)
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
