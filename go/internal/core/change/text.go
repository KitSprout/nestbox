package change

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// RenderState is what became of a change that was answered: what is true now of
// its target or, while it is applied or when it was not, its state by its id. A
// session is told first what the user said yes to.
func RenderState(reply json.RawMessage, out decl.Out) error {
	var s StateReply
	if err := json.Unmarshal(reply, &s); err != nil {
		return err
	}
	if s.Said != "" {
		out.Verbatim("The user said yes to: " + s.Said)
	}
	text, reason := s.Outcome, s.Reason
	switch {
	case s.Stopped:
		text, reason = fmt.Sprintf("Stopped: change %s; steps already made: %s.", s.ID, cmp.Or(s.Steps, "none")), ""
	case s.WaitsFor != "", reason == ReasonFellBack: // said whole
		reason = ""
	case text != "":
	case s.State == string(confirm.Rejected):
		text = "Rejected; nothing is changed."
	case s.State == string(confirm.Applying):
		text = s.ID + " is confirmed and is being applied."
	default:
		text = s.ID + " is " + s.State + "."
	}
	if s.State == string(confirm.Applying) && s.Failures > 0 && s.WaitsFor == "" {
		text += " It failed to apply " + timesText(s.Failures) + " and is tried again."
	}
	if reason != "" {
		text += " Reason: " + strings.TrimSuffix(strings.Join(strings.Fields(reason), " "), ".") + "."
	}
	out.Line(0, 4, text)
	return nil
}

// RenderProposed is the answer to a session's proposal, which always waits for the
// user's yes: what they are to be asked, and how. The change is to be confirmed at once,
// since Claude Code then asks the user, with this text, which nestbox's hook puts into
// the question: a session that asked first in its own words would have the user say yes
// twice. A session whose mode denies that question, or whose hooks do not run, names the
// command that asks it at a terminal.
func RenderProposed(reply json.RawMessage, out decl.Out) error {
	var p Proposed
	if err := json.Unmarshal(reply, &p); err != nil {
		return err
	}
	expires := "never"
	if !p.Expires.IsZero() {
		expires = textfmt.Time(p.Expires, time.Local)
	}
	out.Fields([][2]string{{"ID", p.ID}, {"State", p.State}, {"Expires", expires}})
	out.Blank()
	out.Verbatim(p.Statement)
	why := ""
	switch {
	case p.AtTerminal:
		why = "its permission mode, dontAsk, denies the question"
	case p.HooksBroken:
		why = "nestbox's hooks do not run in it, so the question would not show this text"
	}
	if why != "" {
		out.Blank()
		out.Line(0, 0, "Nothing is changed yet, and this session cannot confirm it: "+why+". "+
			"Tell the user to run 'nestbox changes confirm "+p.ID+"' in a terminal on the host, which shows this text and asks.")
		return nil
	}
	out.Do(decl.Hint{Text: "Nothing is changed yet, and the user has not been asked. " +
		"Now run {do}: this call is what asks them. Claude Code then shows them this text with the question, " +
		"and nothing changes before the yes. Do not ask them yourself, and do not tell them to confirm before this call.",
		Command: "changes confirm", Args: []decl.HintArg{{Name: "id", Value: p.ID}}})
	return nil
}
