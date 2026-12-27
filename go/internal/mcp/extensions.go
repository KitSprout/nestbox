package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// extensionsRecheck is how often the tool process looks whether the
// installed extensions, and so its tools, have changed.
const extensionsRecheck = 5 * time.Second

// Reason codes of an extension's tool call, for the trace.
const (
	codeExtensionFailed = "extension_failed"
	codeExtensionBroken = "extension_unusable"
)

// extensionTools are the tools of the installed extensions as they are now.
// What a program needs of the host is not looked at: a tool whose extension
// cannot run says why when it is called.
func (s *server) extensionTools() []extension.Tool {
	var out []extension.Tool
	for _, x := range s.installed() {
		out = append(out, x.Tools()...)
	}
	return out
}

func (s *server) installed() []*extension.Installed {
	host := manifest.ThisHost(s.env.Version)
	host.LookPath = func(name string) (string, error) { return name, nil }
	return extension.List(s.env.Layout, host)
}

// sendTool is the tool that sends a message, whose description names the
// extensions that take messages.
const sendTool = "inbox_send"

// receivers is what the send tool's description says of the extensions that
// take messages; "" when none does.
func receivers(list []*extension.Installed) string {
	var out []string
	for _, x := range list {
		if x.Manifest == nil || !manifest.Takes(x.Record.Sending().Subscribe, manifest.TakesMessage) || x.Record.Sending().Inbox != nil {
			continue // an inbox extension is written to as person:<name>
		}
		if from := x.Record.Sending().From; from.All || len(from.Folders) > 0 {
			out = append(out, fmt.Sprintf("%s (%s)", extension.Address(x.Name), x.Manifest.Brief))
		}
	}
	var people []string
	for _, x := range list {
		if x.Manifest != nil && x.Manifest.Inbox.Carries(manifest.KindPerson) && x.Record.Sending().Inbox != nil {
			people = append(people, x.Name)
		}
	}
	said := ""
	if len(out) > 0 {
		said = " Extensions that take messages, as to: " + strings.Join(out, "; ") + "."
	}
	if len(people) > 0 {
		said += " People elsewhere, through the inbox extension " + strings.Join(people, " or ") + ", as to: person:<name>, " +
			"or person:<name>/<folder> for one of their folders; inbox_targets lists them."
	}
	return said
}

// list is the tools as tools/list shows them now, and its form to compare
// with the next.
func (s *server) list() ([]listed, string) {
	var ext []extension.Tool
	list := s.installed()
	for _, x := range list {
		ext = append(ext, x.Tools()...)
	}
	to := receivers(list)
	b, _ := json.Marshal(ext)
	out := slices.Clone(s.tools)
	for i := range out {
		if out[i].Name == sendTool {
			out[i].Description += to
		}
	}
	for _, t := range ext {
		out = append(out, listed{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
	}
	return out, string(b) + to
}

// watch tells Claude Code when the extensions' tools change, so that an open
// session takes up an extension that was added and loses one that was removed.
// It closes looked once it knows the tools it compares with: one added after
// the session asked for its first list and before that would never be told.
func (s *server) watch(ctx context.Context, looked chan<- struct{}) {
	defer func() { // a panic here would end the whole server
		if r := recover(); r != nil {
			fmt.Fprintf(s.errw, "nestbox mcp: internal error: %v\n", r)
		}
	}()
	last := func() string {
		defer close(looked)
		_, now := s.list()
		return now
	}()
	t := s.env.Clock.NewTicker(extensionsRecheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			if _, now := s.list(); now != last {
				last = now
				s.outMu.Lock()
				_, _ = s.env.Stdout.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
				s.outMu.Unlock()
			}
		}
	}
}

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

// callExtension runs the extension's command a tool stands for and answers
// as its --json does. A query runs whatever the warden says; an action only
// where the user let this session's folder run it.
func (s *server) callExtension(ctx context.Context, cid, tool string, args json.RawMessage) result {
	var found extension.Tool
	for _, t := range s.extensionTools() {
		if t.Name == tool {
			found = t
		}
	}
	x, err := extension.Open(s.env.Layout, manifest.ThisHost(s.env.Version), found.Extension)
	if found.Name == "" || err != nil {
		return failed(api.CodeNotFound, fmt.Sprintf("There is no tool %q: the extension it belonged to was removed or changed.", tool))
	}
	name := fmt.Sprintf("'nestbox %s %s'", x.Name, found.Command)
	if x.Problem != "" {
		text := fmt.Sprintf("%s cannot be used: %s", x.Name, x.Problem)
		if x.Fix != "" {
			text += "; " + x.Fix + " in a terminal on the host"
		}
		return failed(codeExtensionBroken, text+".")
	}
	c, _ := x.Manifest.Command(found.Command)
	dir, _ := os.Getwd()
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

	var who extension.CallerReply
	asked := s.relay.ask(ctx, extension.OpCaller, cid, extension.CallerArgs{Extension: x.Name, Command: c.Name}, &who)
	if c.Kind != manifest.Query {
		if asked.isError {
			return asked
		}
		if !who.Allowed {
			return failed(api.CodeNotAllowed, extension.NotAllowed(x.Name, c.Name)+".")
		}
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
