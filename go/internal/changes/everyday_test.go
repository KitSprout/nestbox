package changes_test

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/fakeclaude"
)

// terminalOf is the warden of a world as the command line reaches it, from
// a person's terminal.
type terminalOf struct{ w *world }

func (c terminalOf) Call(req api.Request) (api.Response, error) {
	var args any
	if len(req.Args) > 0 {
		args = json.RawMessage(req.Args)
	}
	return c.w.Call(coretest.Terminal(), req.TTY, req.Op, args), nil
}

// atTerminal runs a command line at a person's terminal and returns what it
// shows.
func (w *world) atTerminal(t *testing.T, typed string, args ...string) string {
	t.Helper()
	return clitest.AtTerminal(t, core.Decls(w.o, changes.New()), terminalOf{w}, typed, args...)
}

// The changes waiting for the user, one asked again and confirmed at the
// terminal, and no change waiting print what their expected files hold word
// for word.
func TestTheEverydayChangeCommandsPrintTheirExpectedTexts(t *testing.T) {
	// Both changes are asked from the entry's session at 20:57
	// UTC+08:00.
	// The Claude Code of the example takes --beta.
	help := fakeclaude.DefaultHelp() + "  --beta                           Try the features in beta\n"
	w := newWorldAt(t, "", &others{help: help, sessions: []records.SessionRecord{{ID: "cse_e", Address: "studio/entry/1", Folder: core.EntryFolder}}}, time.Date(2026, 12, 16, 12, 57, 0, 0, time.UTC))
	clitest.Expected(t, "changes-none.txt", w.atTerminal(t, "", "changes"), nil)
	// The list is newest first.
	flags := w.proposed(w.propose(w.entry(), changes.KindSetting,
		map[string]string{"key": "folder.service.extra_flags", "value": `["--beta"]`, "folder": "web"}))
	scope := w.proposed(w.propose(w.entry(), changes.KindSetting, map[string]string{"key": "defaults.messaging.scope", "value": "folder"}))
	ids := map[string]string{scope.ID: "chg-7K3M", flags.ID: "chg-P3QX"}
	clitest.Expected(t, "changes.txt", w.atTerminal(t, "", "changes"), ids)
	clitest.Expected(t, "changes-confirm.txt", w.atTerminal(t, "y\n", "changes", "confirm", scope.ID), ids)
}
