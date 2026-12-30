package claudeway

// What the hooks of a session tell, in the inbox's words, and what they are given of it.

import (
	"encoding/json"

	"nestbox/internal/claudetext"
	"nestbox/internal/claudeway/asking"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/core/reach"
	"nestbox/internal/decl"
)

var kinds = map[question.Kind]reach.Kind{question.Asks: reach.Question, question.Delivers: reach.Delivery, question.Tells: reach.Notice}

// onPrompt tells whose turn begins. The hook sends its signal before it asks for the turn's
// text.
func (m *Module) onPrompt(s core.Signal) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	_ = json.Unmarshal(s.Payload, &in)
	kind, id, own := question.Of(in.Prompt)
	if own {
		way := capLine
		if _, woke := claudetext.Woken(in.Prompt); woke {
			way = capWake
		}
		m.sees(s.Session, s.Folder, way, true)
	}
	inbox := core.Inbox(m.c)
	inbox.Began(reach.Turn{Session: s.Session, Folder: s.Folder, At: s.At, User: hooktext.FromUserAfter(in.Prompt, inbox.Asked(s.Session)), Kind: kinds[kind], ID: id})
}

func (m *Module) onTurnEnd(s core.Signal) {
	core.Inbox(m.c).Ended(reach.End{Session: s.Session, Folder: s.Folder, At: s.At, Usual: s.Event == decl.HookStop, BrokenOff: s.Event == decl.HookInterrupt})
}

// onBox tells that a question's box is before the user.
func (m *Module) onBox(s core.Signal) {
	box := asking.Shows(s.Event, s.Payload)
	if !box.Is {
		return
	}
	was := core.Inbox(m.c).Boxed(reach.Box{Session: s.Session, At: s.At, Ours: box.Ours})
	if box.Ours || was && s.Event == decl.HookPreToolUse {
		m.sees(s.Session, s.Folder, capQuestion, true)
	}
}

func (m *Module) onAnswer(s core.Signal) {
	if a, is := asking.Answer(s.Payload); is {
		a.Session, a.At = s.Session, s.At
		core.Inbox(m.c).Answered(a)
	}
}

// textPart is the inbox's part of what a hook brings into a session: at a turn's beginning,
// and at the answer to a question.
func (m *Module) textPart(r hooktext.Request) hooktext.Piece {
	after := r.Event == decl.HookPostToolUse
	if r.Folder == "" || r.Session == "" || !after && r.Event != decl.HookUserPromptSubmit { // without either it was opened by hand
		return hooktext.Piece{}
	}
	g := core.Inbox(m.c).Give(reach.Moment{Session: r.Session, Folder: r.Folder, ID: r.ID, After: after, Login: r.Login})
	return hooktext.Piece{Login: g.Login, Fill: g.Fill}
}
