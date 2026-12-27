package change

import (
	"encoding/json"
	"fmt"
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
	if s.Outcome != "" {
		out.Line(0, 2, s.Outcome)
		return nil
	}
	text := s.ID + " is " + s.State
	if s.State == string(confirm.Applying) {
		text = s.ID + " is confirmed and is being applied"
	}
	if s.Reason != "" {
		text += ": " + strings.Join(strings.Fields(s.Reason), " ")
	}
	out.Line(0, 2, strings.TrimSuffix(text, ".")+".")
	return nil
}

// RenderProposed is the answer to a proposal: what is true now of a change that
// was applied at once, else what the user is to be asked, with what confirming it
// takes.
func RenderProposed(reply json.RawMessage, out decl.Out) error {
	var p Proposed
	if err := json.Unmarshal(reply, &p); err != nil {
		return err
	}
	if !p.NeedsConfirm {
		if p.Outcome == "" {
			p.Outcome = p.ID + " is " + p.State + "."
		}
		out.Line(0, 2, p.Outcome)
		return nil
	}
	expires := "never"
	if !p.Expires.IsZero() {
		expires = textfmt.Time(p.Expires, time.Local)
	}
	out.Fields([][2]string{{"ID", p.ID}, {"State", p.State}, {"Expires", expires}})
	out.Blank()
	out.Verbatim(p.Description)
	out.Do(decl.Hint{Text: fmt.Sprintf("To confirm it once the user agrees: {do} and description, the text above from %q on, word for word.",
		strings.SplitN(p.Description, "\n", 2)[0]), Command: "changes confirm", Args: []decl.HintArg{{Name: "id", Value: p.ID}}})
	return nil
}
