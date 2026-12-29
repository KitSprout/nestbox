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

// Reason codes of an extension's tool call, for the trace.
const (
	codeExtensionFailed = "extension_failed"
	codeExtensionBroken = "extension_unusable"
)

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

// commandOf is the installed extension and its command that a tool stands for, by
// the tool's name: an extension's has no underscore.
func (s *server) commandOf(tool string) (x *extension.Installed, command string, ok bool) {
	name, _, _ := strings.Cut(strings.TrimPrefix(tool, manifest.ToolPrefix), "_")
	x, err := extension.Open(s.env.Layout, manifest.ThisHost(s.env.Version), name)
	if err != nil {
		return nil, "", false
	}
	for _, t := range x.Tools() {
		if t.Name == tool {
			return x, t.Command, true
		}
	}
	return nil, "", false
}

// callExtension runs the extension's command a tool stands for and answers
// as its --json does. The warden says whose session it is, and whether the user let
// its folder run an action; while it does not answer nothing is run.
func (s *server) callExtension(ctx context.Context, cid, tool string, args json.RawMessage) result {
	x, command, ok := s.commandOf(tool)
	if !ok {
		return failed(api.CodeNotFound, fmt.Sprintf("There is no tool %q: the extension it belonged to was removed or changed.", tool))
	}
	name := fmt.Sprintf("'nestbox %s %s'", x.Name, command)
	if x.Problem != "" {
		text := fmt.Sprintf("%s cannot be used: %s", x.Name, x.Problem)
		if x.Fix != "" {
			text += "; " + x.Fix + " in a terminal on the host"
		}
		return failed(codeExtensionBroken, text+".")
	}
	c, _ := x.Manifest.Command(command)
	var who extension.CallerReply
	if asked := s.relay.ask(ctx, extension.OpCaller, cid, extension.CallerArgs{Extension: x.Name, Command: c.Name}, &who); asked.isError {
		return asked
	}
	dir := who.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	flags, words, err := c.FromJSON(args)
	var values manifest.Values
	if err == nil {
		at := manifest.Places{Dir: dir, Home: s.env.Layout.Home, Now: s.env.Clock.Now()}
		if _, ok := flags["folder"]; ok && s.env.Folders != nil {
			at.Folders = append([]string{}, s.env.Folders()...)
		}
		values, err = c.Bind(flags, words, at)
	}
	if err != nil {
		return failed(api.CodeBadArgs, fmt.Sprintf("%s: %v.", name, err))
	}

	if c.Kind != manifest.Query && !who.Allowed {
		return failed(api.CodeNotAllowed, extension.NotAllowed(x.Name, c.Name)+".")
	}
	res, err := extension.Run{Ext: x, Command: c, Values: values, Caller: extension.BySession, Folder: who.Folder, Session: who.Session,
		Dir: dir, Environ: os.Environ(), Apart: true, Timeout: c.Limit(), Clock: s.env.Clock}.Do(ctx)
	switch {
	case err != nil:
		return failed(codeExtensionFailed, fmt.Sprintf("%s failed: %v.", name, err))
	case res.TimedOut:
		return failed(codeExtensionFailed, fmt.Sprintf("%s did not end within %s and was stopped.", name, c.Limit()))
	case res.Stopped:
		return failed(codeExtensionFailed, name+" was stopped.")
	case res.Code != 0:
		why := res.Reason()
		if why == "" {
			why = name + " failed and gave no reason."
		}
		return failed(codeExtensionFailed, why)
	}
	answer, err := c.Answer(res.Stdout)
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
