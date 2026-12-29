package plugin

import (
	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/records"
)

func (m *Module) startText() {
	c := m.c
	c.Handle(OpSessionStartText, func(call *core.Call) { m.answer(call, eventSessionStart) })
	c.Handle(OpTurnText, func(call *core.Call) { m.answer(call, eventTurnStart) })
	c.Handle(OpAnswerText, func(call *core.Call) { m.answer(call, eventAnswer) })
	c.Contribute(core.TextPart(m.sessionPart))
}

// answer composes the text of a request from every contributor.
func (m *Module) answer(call *core.Call, event string) {
	var a TextArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	req := hooktext.Request{Event: event, Folder: call.Caller.Folder, Session: call.Caller.Session, LocalSession: a.LocalSession, ID: a.ID,
		User: event == eventTurnStart && core.UserBegan(m.c, call.Caller.Session)}
	reply := func(p hooktext.Piece) {
		call.Reply(TextReply{Context: cut(p.Context, api.TurnTextMax), Title: p.Title, Shown: cut(p.Shown, api.TurnTextMax)})
	}
	piece := m.c.Text(req)
	if !piece.Login {
		reply(piece)
		return
	}
	records.WithLogin(m.c, call, func() {
		req.Login = true
		reply(m.c.Text(req))
	})
}

// cut returns s cut to at most n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// sessionPart is the session's own part of the text, from what the
// sessions module published of it: its address at the start, and the title
// that the answer gives Claude Code.
func (m *Module) sessionPart(r hooktext.Request) hooktext.Piece {
	cv, ok := m.c.Facts().Session(r.Session)
	if !ok || r.Event == eventAnswer { // no title is taken after a tool call
		return hooktext.Piece{}
	}
	piece := hooktext.Piece{Title: cv.HookTitle}
	if r.Event != eventSessionStart || cv.Address == "" {
		return piece
	}
	piece.Context = "This session's address in nestbox is " + core.Address(m.c, cv.Address) + "."
	return piece
}
