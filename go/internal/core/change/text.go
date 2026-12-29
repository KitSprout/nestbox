package change

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// RenderState is what became of a change that was answered: what is true now of
// its target or, while it is applied or when it was not, its state by its id.
func RenderState(reply json.RawMessage, out decl.Out) error {
	var s StateReply
	if err := json.Unmarshal(reply, &s); err != nil {
		return err
	}
	text, reason := s.Outcome, s.Reason
	switch {
	case s.Stopped:
		text, reason = fmt.Sprintf("Stopped: change %s; steps already made: %s.", s.ID, cmp.Or(s.Steps, "none")), ""
	case s.WaitsFor != "": // said whole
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
// since Claude Code then asks the user: a session that asked first in its own words would
// have the user say yes twice. A session whose mode denies that question names the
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
	if p.AtTerminal {
		out.Blank()
		out.Line(0, 0, "Nothing is changed yet, and this session cannot confirm it: its permission mode, dontAsk, denies the question. "+
			"Tell the user to run 'nestbox changes confirm "+p.ID+"' in a terminal on the host, which shows this text and asks.")
		return nil
	}
	summary, _ := confirm.Split(p.Statement)
	out.Do(decl.Hint{Text: "Now run {do} and description, the line that begins " + firstWords(summary) + ", alone and word for word. " +
		"Do not ask the user first: Claude Code shows them that line and asks, and nothing changes before the yes.",
		Command: "changes confirm", Args: []decl.HintArg{{Name: "id", Value: p.ID}}})
	return nil
}

// firstWords quotes how a line begins.
func firstWords(line string) string {
	words := strings.Fields(line)
	begins := strings.Join(words[:min(3, len(words))], " ")
	if strings.Contains(begins, `"`) && !strings.Contains(begins, "'") {
		return "'" + begins + "'"
	}
	return strconv.Quote(begins)
}
