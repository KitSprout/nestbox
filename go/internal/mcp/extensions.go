package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// codeExtensionFailed is the reason code of an extension's program that failed, for
// the trace.
const codeExtensionFailed = extension.CodeFailed

// begin gives an extension's call a context of its own, which ends when
// Claude Code cancels the call or the session ends.
func (s *server) begin(ctx context.Context, id json.RawMessage) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	key := string(id)
	s.runMu.Lock()
	s.running[key] = cancel
	if s.ended {
		cancel()
	}
	s.runMu.Unlock()
	return ctx, func() {
		s.runMu.Lock()
		delete(s.running, key)
		s.runMu.Unlock()
		cancel()
	}
}

// cancelled ends the call a cancelled notification names.
func (s *server) cancelled(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if cancel := s.running[string(p.RequestID)]; cancel != nil {
		cancel()
	}
}

// endAll ends every extension's call: nobody reads their answers any more.
func (s *server) endAll() {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.ended = true
	for _, cancel := range s.running {
		cancel()
	}
}

// commandOf is the extension and its command that a tool stands for, by the tool's
// name: an extension's has no underscore, and a command's words have none either.
func commandOf(tool string) (name, command string) {
	name, command, _ = strings.Cut(strings.TrimPrefix(tool, manifest.ToolPrefix), "_")
	return name, strings.ReplaceAll(command, "_", " ")
}

// callExtension runs the extension's command a tool stands for and answers
// as its --json does. The warden says whether the session may run it and what is
// run; while it does not answer nothing is.
func (s *server) callExtension(ctx context.Context, cid, tool string, args json.RawMessage) result {
	x, command := commandOf(tool)
	name := fmt.Sprintf("'nestbox %s %s'", x, command)
	dir, _ := os.Getwd()
	environ := os.Environ()
	var run extension.RunReply
	asked := s.relay.ask(ctx, extension.OpRun, cid, extension.RunArgs{Extension: x, Command: command, Input: args}.From(dir, environ, s.env.Clock.Now(), nil), &run)
	over := func() {
		s.relay.ask(context.WithoutCancel(ctx), extension.OpRunEnded, cid, extension.RunEndedArgs{Extension: x, Run: cid}, new(struct{}))
	}
	if asked.isError && (ctx.Err() != nil || asked.code == codeTimeout) {
		over() // it may be noted all the same
	}
	switch {
	case asked.code == api.CodeNotFound:
		return failed(api.CodeNotFound, fmt.Sprintf("There is no tool %q: the extension it belonged to was removed or changed.", tool))
	case asked.isError:
		return asked
	}
	do := run.Start(environ)
	do.Apart, do.Clock = true, s.env.Clock
	res, err := do.Do(ctx)
	over()
	switch {
	case err != nil:
		return failed(codeExtensionFailed, fmt.Sprintf("%s failed: %v.", name, err))
	case res.TimedOut:
		return failed(codeExtensionFailed, fmt.Sprintf("%s did not end within %s and was stopped.", name, do.Timeout))
	case res.Stopped:
		return failed(codeExtensionFailed, name+" was stopped.")
	case res.Code != 0:
		why := res.Reason()
		if why == "" {
			why = name + " failed and gave no reason."
		}
		return failed(codeExtensionFailed, why)
	}
	answer, err := manifest.Command{Output: run.Rows()}.Answer(res.Stdout)
	if err != nil {
		return failed(codeExtensionFailed, fmt.Sprintf("%s printed what its extension does not declare: %v.", name, err))
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return failed(codeExtensionFailed, fmt.Sprintf("%s failed: %v.", name, err))
	}
	return result{text: string(b), structured: b}
}

// isExtensionTool says whether a tool's name is one of an extension's.
func isExtensionTool(name string) bool { return strings.HasPrefix(name, manifest.ToolPrefix) }
