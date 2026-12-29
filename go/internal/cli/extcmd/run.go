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

// Run runs an extension's command for a person at a terminal, a script or a
// session's command. The warden says whether that may be, and what is run.
func Run(r *console.Run, c console.Command, p console.Parsed) int {
	if opens(c.Ext, c.ExtCommand) {
		if len(p.Args) > 0 {
			return r.Usage(&c, "unexpected argument %q", p.Args[0])
		}
		return openPage(r, c.Ext)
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
	args := extension.RunArgs{Extension: c.Ext.Name, Command: c.ExtCommand.Name}.Given(flags, p.Args).
		From(dir, r.Env.Environ(), r.Env.Clock.Now(), r.Zone)
	var run extension.RunReply
	switch e := ask(r, extension.OpRun, args, &run); {
	case e != nil && e.Code == api.CodeBadArgs:
		return r.Usage(&c, "%s", e.Message)
	case e != nil:
		return r.PrintError(e)
	}
	// It is shown as it is declared now, which the list may have been too early for.
	now := c.ExtCommand
	now.Kind, now.Output = run.Kind, run.Rows()
	return start(r, commandOf(c.Ext, now), run)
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

func start(r *console.Run, c console.Command, run extension.RunReply) int {
	do := run.Start(r.Env.Environ())
	do.Stdin, do.Stderr, do.Clock = r.Env.Stdin, r.Env.Stderr, r.Env.Clock
	do.Apart = run.Kind == manifest.Query || !r.Env.Terminal
	if f, ok := r.Env.Stdin.(*os.File); ok && do.Apart && proc.IsTerminal(f.Fd()) {
		do.Stdin = nil // a program outside the terminal's group would stop at reading it
	}
	asText := r.JSON && c.List == nil && run.Kind != manifest.Change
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
	rows, err := c.ExtCommand.Output.Read(res.Stdout)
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
