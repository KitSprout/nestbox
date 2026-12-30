package decl

import "testing"

func TestAHintNamesTheCommandToATerminalAndTheToolToASession(t *testing.T) {
	id := []HintArg{{Name: "id", Value: "<id>"}}
	two := Hint{Text: "To answer: {do}", Command: "changes confirm", Args: id, Or: &Hint{Text: ", or: {do}", Command: "changes reject", Args: id}}
	if of := two.HintAt("chg-1"); of.Or.Line("") != ", or: nestbox changes reject chg-1" || two.Or.Args[0].Value != "<id>" {
		t.Errorf("the second command: %q, the hint itself %+v", of.Or.Line(""), two.Or)
	}
	for _, x := range []struct {
		h                 Hint
		tool              string
		terminal, session string
	}{
		{Hint{Text: "When done: {do}", Command: "events ack", Args: id}.HintAt("evt-1"), "events_ack",
			"When done: nestbox events ack evt-1", "When done: events_ack with id evt-1"},
		{Hint{Text: "2 pending changes; run {do} to answer them.", Command: "changes"}, "",
			"2 pending changes; run 'nestbox changes' to answer them.", "2 pending changes; run 'nestbox changes' to answer them."},
		{Hint{Text: "Run {do} for one folder.", Command: "settings", Args: []HintArg{{Name: "folder", Value: "<name>", Flag: true}, {Name: "effective", Flag: true}}},
			"settings_show", "Run 'nestbox settings --folder <name> --effective' for one folder.", "Use settings_show with folder <name>, effective true for one folder."},
		{Hint{Text: "3 limits apply; run {do} to list them.", Command: "status", Options: "--json --verbose"}, "status_show",
			"3 limits apply; run 'nestbox status --json --verbose' to list them.", "3 limits apply; run 'nestbox status --json --verbose' to list them."},
	} {
		if got := x.h.Line(""); got != x.terminal {
			t.Errorf("terminal: %q, want %q", got, x.terminal)
		}
		if got := x.h.Line(x.tool); got != x.session {
			t.Errorf("session: %q, want %q", got, x.session)
		}
	}
}
