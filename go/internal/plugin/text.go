package plugin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// eventsTextMax bounds the part of the session-start text that lists events,
// in characters; beyond it the rest are counted, not listed.
const eventsTextMax = hooktext.EventsTextMax

// noticeCodesMax is the most codes the notice line names; a code's name is
// short, so the line stays well inside the events' bound.
const noticeCodesMax = 30

// relay is the sentence on how the events reach the user, who sees neither a
// hook's systemMessage nor its additionalContext in the phone app.
const relay = "nestbox's convention: relay these to the user in one line at the start of your first reply."

const whereToFind = "More: events_list."

func (m *Module) startText() {
	c := m.c
	c.Handle(OpSessionStartText, func(call *core.Call) { m.answer(call, eventSessionStart) })
	c.Handle(OpTurnText, func(call *core.Call) { m.answer(call, eventTurnStart) })
	c.Handle(OpAnswerText, func(call *core.Call) { m.answer(call, eventAnswer) })
	c.Contribute(core.TextPart(m.sessionPart))
	c.Contribute(core.TextPart(m.eventsPart))
}

// answer composes the text of a request from every contributor.
func (m *Module) answer(call *core.Call, event string) {
	var a TextArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	req := hooktext.Request{Event: event, Folder: call.Caller.Folder, Session: call.Caller.Session, LocalSession: a.LocalSession}
	piece := m.c.Text(req)
	call.Reply(TextReply{Context: cut(piece.Context, api.TurnTextMax), Title: piece.Title})
}

// eventsPart is the plugin's own contribution to the session-start text: the
// open action events the session's folder (or the entry) subscribes to, or a
// session that starts again for itself, as a list the model relays or, for a subscription that only notices, one
// line with their count and codes. A folder that subscribes to nothing, the
// default, gets nothing here: its sessions learn of events by status.
func (m *Module) eventsPart(r hooktext.Request) hooktext.Piece {
	if r.Event != eventSessionStart {
		return hooktext.Piece{}
	}
	_, subs, err := events.EffectiveSubscriptions(m.c.Settings(), r.Folder, core.EntryFolder)
	if err != nil {
		m.c.Log().WarnErr("plugin.text", logx.Code(err, "subscribe_invalid"), "the subscriptions of a folder could not be read", "folder", r.Folder)
		return hooktext.Piece{}
	}
	var open []events.Event
	err = m.c.Tx(func(tx *store.Tx) error {
		items, err := core.OwnSubscriptions(m.c, tx, r.Session)
		if err != nil {
			return err
		}
		if own, err := events.ParseSubscriptions(items); err == nil {
			subs = append(subs, own...)
		}
		if len(subs) == 0 {
			return nil
		}
		open, err = m.c.Events().ListTx(context.Background(), tx, false)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("plugin.text", logx.Code(err, "events_unreadable"), "the open events could not be read for the session-start text")
		return hooktext.Piece{}
	}
	at := events.EventsAtStart(subs, open, m.c.Now(), time.Local)
	var parts []string
	// The notice line is made first, so the list leaves room for it and the
	// two stay within the events' bound together.
	notice := ""
	if len(at.Notice) > 0 {
		notice = noticeText(at.Notice)
	}
	if len(at.Full) > 0 {
		parts = append(parts, eventsText(at.Full, len([]rune(notice))+1))
	}
	if notice != "" {
		parts = append(parts, notice)
	}
	return hooktext.Piece{Context: strings.Join(parts, "\n")}
}

// eventsText writes the events as one line each; past eventsTextMax, less the
// size of what follows the list, it lists the events that fit and counts the
// rest.
func eventsText(open []events.Event, following int) string {
	head := fmt.Sprintf("nestbox has %d open %s on this host (%s)", len(open), plural(len(open), "event", "events"), relay)
	tail := whereToFind
	var b strings.Builder
	b.WriteString(head + "\n")
	room := eventsTextMax - following - len([]rune(head)) - len([]rune(tail)) - 100 // the count line
	n := 0
	for _, e := range open {
		line := "- " + e.Line() + "\n"
		size := len([]rune(line))
		if size > room {
			break
		}
		room -= size
		b.WriteString(line)
		n++
	}
	if n < len(open) {
		fmt.Fprintf(&b, "%d more %s not listed.\n", len(open)-n, plural(len(open)-n, "event is", "events are"))
	}
	b.WriteString(tail)
	return b.String()
}

// noticeText is one line: how many events need the user and their codes, the
// code of a repeated one with its count.
func noticeText(open []events.Event) string {
	var codes []string
	count := map[string]int{}
	for _, e := range open {
		if count[e.Code] == 0 {
			codes = append(codes, e.Code)
		}
		count[e.Code]++
	}
	for i, c := range codes {
		if n := count[c]; n > 1 {
			codes[i] = fmt.Sprintf("%s x%d", c, n)
		}
	}
	if len(codes) > noticeCodesMax {
		codes = append(codes[:noticeCodesMax], fmt.Sprintf("and %d more", len(codes)-noticeCodesMax))
	}
	return fmt.Sprintf("nestbox has %d open %s that %s the user: %s (%s) %s", len(open),
		plural(len(open), "event", "events"), plural(len(open), "needs", "need"), strings.Join(codes, ", "), relay,
		"See them with the tool status_show, or by running nestbox status on this host.")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// cut returns s cut to at most n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// sessionPart is the session's own part of the text, from what the
// sessions module published of it: its address at the start, and its title:
// the one the answer gives Claude Code, or, for a Claude Code that takes no
// title from a hook, the sentence that asks the session to set it.
func (m *Module) sessionPart(r hooktext.Request) hooktext.Piece {
	cv, ok := m.c.Facts().Session(r.Session)
	if !ok || r.Event == eventAnswer { // no title is taken after a tool call
		return hooktext.Piece{}
	}
	piece := hooktext.Piece{Title: cv.HookTitle}
	if r.Event != eventSessionStart || cv.Address == "" {
		return piece
	}
	piece.Context = "This session's address in nestbox is " + cv.Address + "."
	if cv.AskTitle {
		_, short, _ := strings.Cut(cv.Address, "/")
		piece.Context += " nestbox's convention: after your first reply, set this session's title with your " +
			"title tool to \"" + short + " <topic>\", <topic> being a few words on what it is about."
	}
	return piece
}
