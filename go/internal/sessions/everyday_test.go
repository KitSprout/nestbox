package sessions_test

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions"
)

// terminal is a harness's warden as the command line reaches it from a
// person's terminal.
type terminal struct{ h *coretest.Harness }

func (c terminal) Call(req api.Request) (api.Response, error) {
	var args any
	if len(req.Args) > 0 {
		args = json.RawMessage(req.Args)
	}
	return c.h.Call(coretest.Terminal(), req.TTY, req.Op, args), nil
}

// The sessions print what their expected file holds word for word: on
// the host studio, journal's opened at 20:41 UTC+08:00 and idle after a
// turn on a model whose window is not known, the entry's opened at 20:57
// and working on its second turn, its context from its first reply against its
// model's window.
func TestTheSessionsListPrintsItsExpectedText(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 16, 12, 41, 0, 0, time.UTC)
	v := &versions{v: map[string]string{core.EntryFolder: "2.1.345", "journal": "2.1.345"}}
	mods := []core.Module{v, sessions.New(sessions.WithProc(coretest.NewFakeProc()))}
	h := coretest.New(t, coretest.Options{Host: "studio", Folders: []string{"journal"}, Start: start}, mods...)
	for i, f := range []string{core.EntryFolder, "journal"} {
		h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder(f), State: ipc.StateRunning, PID: 500 + i, Start: start.Add(-time.Hour)})
	}
	h.Settle()
	w := &world{Harness: h, t: t, c: v.c}
	h.Signal("journal", "cse_l", "SessionStart", nil)
	// journal's model has no known window: its context is the tokens only.
	tr := w.transcript("cse_l", userLine, replyLine("claude-test-model", h.Clock.Now(), 1, 2000, 43000, ""))
	h.Signal("journal", "cse_l", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	h.Signal("journal", "cse_l", "Stop", map[string]any{"background_tasks": []any{}})
	h.Advance(16 * time.Minute)
	h.Signal(core.EntryFolder, "cse_e", "SessionStart", nil)
	tr = w.transcript("cse_e", userLine, replyLine("claude-opus-4-6", h.Clock.Now(), 1, 2000, 100200, ""))
	h.Signal(core.EntryFolder, "cse_e", "UserPromptSubmit", map[string]string{"prompt": "hello", "transcript_path": tr})
	h.Signal(core.EntryFolder, "cse_e", "Stop", map[string]any{"background_tasks": []any{}})
	h.Signal(core.EntryFolder, "cse_e", "UserPromptSubmit", map[string]string{"prompt": "and then", "transcript_path": tr})
	clitest.Expected(t, "sessions.txt", clitest.AtTerminal(t, core.Decls(mods...), terminal{h}, "", "sessions"), nil)
	// -q prints the column a later command takes back: the addresses.
	if got := clitest.AtTerminal(t, core.Decls(mods...), terminal{h}, "", "sessions", "-q"); got != "$ nestbox sessions -q\nstudio/entry/1\nstudio/journal/1\n" {
		t.Errorf("sessions -q prints\n%s", got)
	}
}
