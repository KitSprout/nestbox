package versions

import (
	"fmt"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// relay asks the session to pass the result on, since the app does not show what a hook
// gives the model.
const relay = "Relay this to the user in one line at the start of your first reply."

// notesTold is how many of a conversion's notes come with the result.
const notesTold = 5

// resultPart is the result of the switches that the session of the request asked for, once
// each, in the next text of its start or of a turn, whichever comes first.
func (m *Module) resultPart(c core.Core, r hooktext.Request) hooktext.Piece {
	if r.Event != "SessionStart" && r.Event != "UserPromptSubmit" {
		return hooktext.Piece{}
	}
	address := ""
	if s, ok := c.Facts().Session(r.Session); ok {
		address = s.Address
	}
	mine := func(by *switchlog.Asker) bool {
		return by != nil && by.Type == switchlog.AskedBySession && by.Folder == r.Folder && (by.Address != "" && by.Address == address ||
			by.Session != "" && (by.Session == r.Session || by.Session == r.LocalSession))
	}
	var lines, notes []string
	var tell []func()
	if s, told := m.nestbox.Ended(); s != nil && mine(s.By) {
		lines, tell = append(lines, resultLine(s, "nestbox", "", m.nestbox.Why(s), c.Version())), append(tell, told)
		if s.Outcome != switchlog.OutcomeReturned {
			notes = switchlog.Notes(c.Layout(), s.ID)
		}
	}
	if s, told := m.nestbox.Unbegun(); s != nil && mine(s.By) {
		lines, tell = append(lines, resultLine(s, "nestbox", "", m.nestbox.Why(s), c.Version())), append(tell, told)
	}
	if s, told := m.claude.Ended(); s != nil && mine(s.By) {
		lines, tell = append(lines, resultLine(s, "Claude Code", "Claude Code ", strings.ReplaceAll(s.Code, "_", " "), m.claude.Versions().Version)), append(tell, told)
	}
	if len(lines) == 0 {
		return hooktext.Piece{}
	}
	text := strings.Join(lines, " ") + " " + relay
	if len(notes) > 0 {
		text += "\nTell the user this too, which the update could not keep as it was:"
		for _, n := range notes[:min(len(notes), notesTold)] {
			text += "\n- " + n
		}
		if more := len(notes) - notesTold; more > 0 {
			text += fmt.Sprintf("\n- and %d more, which the tool version_show has", more)
		}
	}
	return hooktext.Piece{Context: text, Fill: func(int) string { // asked once, as the text is given: told is what arrives
		m.given = map[string][]func(){r.ID: tell}
		return ""
	}}
}

// resultLine says how the switch s of program went; of is what stands before the version
// that failed, why the reason and runs the version that runs now.
func resultLine(s *items.Switch, program, of, why, runs string) string {
	if s.Outcome == switchlog.OutcomeDone {
		switch {
		case s.From == "":
			return fmt.Sprintf("%s %s is in use.", program, s.To)
		case releases.Compare(s.To, s.From) < 0:
			return fmt.Sprintf("%s went back from %s to %s.", program, s.From, s.To)
		}
		return fmt.Sprintf("%s was updated from %s to %s.", program, s.From, s.To)
	}
	text := "The update to " + of + s.To + " failed"
	if s.Stage != "" {
		text += " at " + s.Stage
	}
	if why = strings.TrimRight(why, ". \n"); why != "" {
		text += ": " + why
	}
	switch {
	case s.Outcome == switchlog.OutcomeReturned && s.From != "":
		return text + ". " + program + " " + s.From + " runs again."
	case runs == s.To:
		return text + ". " + program + " " + runs + " stays in place."
	case runs == "":
		return text + "."
	}
	return text + ". " + program + " " + runs + " runs on."
}
