package app

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// A tool with a command answers with all that the command prints, but that a
// hint names the tool that does what it says.
//
//gate:slow every module of the program runs through eleven minutes first, a second and more on a slower disk
func TestAToolGivesTheTextOfItsCommand(t *testing.T) {
	h := coretest.New(t, coretest.Options{}, programModules()...)
	h.W.Emit(events.CodeChangeRefused, events.Occurrence{Folder: "entry", Form: "", Fields: map[string]string{"subject": "The tool x"}})
	h.Signal("entry", "cse_1", "SessionStart", nil)
	h.Signal("entry", "cse_1", "UserPromptSubmit", map[string]string{"prompt": "look at the logs"})
	h.Advance(11 * time.Minute)
	h.Tool("entry", "cse_1", "inbox_send", map[string]any{"to": "entry", "text": "a word\tto the entry"})
	h.Settle()
	decls := h.W.Declarations()
	kinds := map[string]decl.OpKind{}
	for _, d := range decls {
		for _, o := range d.Ops() {
			kinds[o.Name] = o.Kind
		}
	}
	args := map[string]struct {
		tool map[string]any
		line []string
	}{
		"events_list":      {map[string]any{"all": true}, []string{"--all"}},
		"inbox_list":       {map[string]any{"folder": "*"}, nil},
		"sessions_history": {map[string]any{"limit": 3}, []string{"--limit", "3"}},
	}
	asked := 0
	for _, d := range decls {
		for _, tool := range d.Tools() {
			if tool.Command == "" || kinds[tool.Op] != decl.Query || tool.Name == "usage_show" || strings.Contains(string(tool.Schema), `"required"`) {
				continue // it does something, asks Claude Code, or is about one item
			}
			asked++
			a := args[tool.Name]
			var got string
			h.Decode(h.Tool("entry", "cse_1", tool.Name, a.tool), &got)
			var out bytes.Buffer
			line := append(strings.Fields(tool.Command), a.line...)
			if code := cli.Run(cli.Env{Version: "1.0.0", Decls: decls, Client: coretest.Wire(decls, harnessTerminal{h}), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out,
				Clock: clock.Real(), Zone: time.Local, Layout: h.Layout}, line); code != api.ExitOK {
				t.Fatalf("nestbox %s: exit %d\n%s", strings.Join(line, " "), code, &out)
			}
			if tool.After != nil { // what only a session is told
				got, _, _ = strings.Cut(got, "\nOffer the user in the same reply")
			}
			if g, w := withoutHints(got), withoutHints(out.String()); g != w || got == "" {
				t.Errorf("%s gives\n%s\nnestbox %s prints\n%s", tool.Name, got, strings.Join(line, " "), &out)
			}
			if tool.Name == "status_show" && !strings.Contains(got, "zone") && !strings.Contains(got, "FOLDER") {
				t.Errorf("%s: %s", tool.Name, got)
			}
		}
	}
	if asked < 9 {
		t.Errorf("only %d tools were asked", asked)
	}
}

// withoutHints is a text without the lines that say what to run next.
func withoutHints(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "nestbox ") && (strings.Contains(l, "un '") || strings.Contains(l, ": nestbox ")) || strings.Contains(l, " with folder ") || strings.Contains(l, " with verbose ") || strings.Contains(l, " with id ") ||
			strings.HasPrefix(l, "What to do:") || strings.HasPrefix(l, "When done:") || strings.HasPrefix(l, "When one is done:") {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
