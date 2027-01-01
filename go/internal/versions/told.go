package versions

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/decl"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
	"nestbox/internal/versions/items"
)

// shownBefore stands before the lines in the text for Claude, which does not pass them on:
// the user has them.
const shownBefore = "nestbox has shown the user this: "

// notesTold is how many of a conversion's notes come with the result.
const notesTold = 5

// resultPart is the result of the switches that the session of the request asked for, once
// each: nestbox shows it to the user in the next turn that they begin there.
func (m *Module) resultPart(c core.Core, r hooktext.Request) hooktext.Piece {
	if r.Event != decl.HookUserPromptSubmit || !r.User {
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
	a := core.Extensions(c).AfterSwitch()
	if s, told := m.nestbox.ExtensionsAfter(a.Switch); a.Over && len(a.Rows) > 0 && s != nil && mine(s.By) {
		for _, x := range a.Rows {
			lines = append(lines, x.Text)
		}
		tell = append(tell, told)
	}
	if len(lines) == 0 {
		return hooktext.Piece{}
	}
	shown := slices.Clone(lines)
	if len(notes) > 0 {
		shown = append(shown, "The update could not keep this as it was:")
		for _, n := range notes[:min(len(notes), notesTold)] {
			shown = append(shown, "- "+n)
		}
		if more := len(notes) - notesTold; more > 0 {
			shown = append(shown, fmt.Sprintf("- and %d more, which 'nestbox version' shows", more))
		}
	}
	return hooktext.Piece{Context: shownBefore + strings.Join(lines, " "), Shown: strings.Join(shown, "\n"), Fill: func(int) string { // asked once, as the text is given: told is what arrives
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
	text := "The " + textfmt.SwitchWord(s.From, s.To) + " to " + of + s.To + " failed"
	if s.Stage != "" {
		text += " " + textfmt.SwitchFailed(s.Stage, s.From, s.To)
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
