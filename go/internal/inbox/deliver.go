package inbox

// Delivery: at the start of a turn of the user's the hook brings in what the
// session's subscriptions match with when turn, at a new session's start what
// they match with when start; a turn that Claude Code starts by itself, such
// as at a subagent's report, brings nothing in. A message given in full waits
// for the hook's report that the text reached Claude Code; it is then read by
// the session, and without the report it is simply unread again after
// asking.DeliveryAckWait (nothing was written meanwhile, so a restart loses
// nothing). A notice leaves the message unread and is given once per message
// and session.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// The hook events whose text the inbox adds to.
const (
	eventSessionStart = decl.HookSessionStart
	eventTurnStart    = decl.HookUserPromptSubmit
)

// pending is a batch of messages given in full to one session, waiting
// for the hook's report.
type pending struct {
	ids []string
	// whole are those of ids whose text was given uncut.
	whole []string
	timer *core.Timer
}

// onPrompt notes whether the turn that begins is the user's. The hook sends
// its signal before it asks for the turn's text.
func (m *Module) onPrompt(s core.Signal) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	ok := json.Unmarshal(s.Payload, &in) == nil
	_, answered := m.answers[s.Session]
	answered = answered || m.ask.Open(s.Session)
	if id, own := question.ID(in.Prompt); own {
		m.asked[s.Session] = id
		delete(m.answers, s.Session)
	} else {
		delete(m.asked, s.Session)
	}
	if id, own := question.Delivery(in.Prompt); own {
		m.delivering[s.Session] = id
	} else {
		delete(m.delivering, s.Session)
	}
	if ok && !hooktext.FromUserAfter(in.Prompt, answered) {
		m.away[s.Session] = true
		return
	}
	delete(m.answers, s.Session)
	delete(m.away, s.Session)
}

// textPart is the inbox's part of the session-start and turn-start text.
func (m *Module) textPart(r hooktext.Request) hooktext.Piece {
	var when string
	budget := api.TurnTextMax
	id, own := m.asked[r.Session]
	delivery, bySelf := m.delivering[r.Session]
	switch r.Event {
	case eventAnswer:
		if !m.answers[r.Session] {
			return hooktext.Piece{}
		}
	case eventTurnStart:
		if m.away[r.Session] && !own && !bySelf {
			return hooktext.Piece{} // nobody is there: what waits stays for the user's next turn
		}
		when = events.WhenTurn
	case eventSessionStart:
		when, budget = events.WhenStart, startMessagesTextMax
	default:
		return hooktext.Piece{}
	}
	if r.Folder == "" || r.Session == "" {
		return hooktext.Piece{} // a session opened by hand: nothing is brought in
	}
	var text string
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		switch {
		case r.Event == eventAnswer:
			text, err = m.answerText(tx, r.Folder, r.Session)
		case r.Event == eventTurnStart && own:
			text, err = m.questionText(tx, r.Folder, r.Session, id)
		case r.Event == eventTurnStart && bySelf:
			text, err = m.deliveryText(tx, r.Folder, r.Session, delivery)
		default:
			text, err = m.compose(tx, r.Folder, r.Session, when, budget, false)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_read"), "the inbox's text for a session could not be made")
		return hooktext.Piece{}
	}
	return hooktext.Piece{Context: text}
}

// compose makes the session's text and records what it gave. bySelf leaves
// out what waits for the user's turn in a turn nestbox started: replies, and
// messages their senders lowered to information only.
func (m *Module) compose(tx *store.Tx, folder, session, when string, budget int, bySelf bool) (string, error) {
	subs := m.subsOf(tx, folder, session)
	if len(subs) == 0 {
		return "", nil
	}
	list, err := unhandledRecords(tx)
	if err != nil {
		return "", err
	}
	now := m.c.Now()
	senderOnly := folder == core.EntryFolder && keySenderOnly.Get(m.c.Settings())
	var full, notice, senders []record
	for _, r := range list {
		if r.State != StateUnread || r.ExpiresAt != nil && !r.ExpiresAt.After(now) || m.held(r.ID) ||
			bySelf && quiet(r) {
			continue
		}
		cl := classOf(r, folder, session)
		if cl == forFolder && r.Source.Type == SourceSession && r.Source.ID == session {
			continue // its own message to its folder is for the folder's other sessions
		}
		switch takeOf(subs, r, cl, when, now) {
		case takeFull:
			if senderOnly && r.Source.Type != SourceNestbox {
				if !slices.Contains(r.Notices, session) {
					senders = append(senders, r)
				}
				continue
			}
			full = append(full, r)
		case takeNotice:
			if !slices.Contains(r.Notices, session) {
				notice = append(notice, r)
			}
		}
	}
	var parts []string
	room := budget
	// While messages wait to be given, room is kept for the line that counts
	// the ones that do not fit.
	reserve := 0
	if len(full) > 0 {
		reserve = utf8.RuneCountInString(moreLine(len(full))) + 1
	}
	add := func(s string) bool {
		n := utf8.RuneCountInString(s) + 1
		if n > room-reserve {
			return false
		}
		room -= n
		parts = append(parts, s)
		return true
	}
	// Notices and the sender-only lines come first: they are short and
	// fit unless the room is nearly gone.
	for _, group := range []struct {
		rs   []record
		line func([]record) string
	}{{notice, noticeLine}, {senders, senderLine}} {
		if len(group.rs) == 0 || !add(group.line(group.rs)) {
			continue
		}
		for _, r := range group.rs {
			r.Notices = append(r.Notices, session)
			r.step(Step{At: now, What: stepNotice, By: session})
			if err := m.saveStatus(tx, r); err != nil {
				return "", err
			}
		}
	}
	if when == events.WhenTurn {
		if line, ids := m.eventsAtTurn(tx, subs, session); line != "" && add(line) {
			if m.eventGiven[session] == nil {
				m.eventGiven[session] = map[int64]bool{}
			}
			for _, id := range ids {
				m.eventGiven[session][id] = true
			}
		}
	}
	var given, whole []string
	var titles map[string]string
	if len(full) > 0 {
		_, titles = core.SessionNames(m.c, tx)
	}
	for i, r := range full {
		title := titles[r.Source.ID]
		var answers *Message
		if r.Kind == KindReply && r.ReplyTo != "" {
			if orig, err := get(tx, r.ReplyTo); err == nil {
				answers = &orig.Message
			}
		}
		shown := turnTextPerMessage
		s := m.present(r.Message, title, folder, answers, shown)
		tail := 0
		if rest := len(full) - i - 1; rest > 0 {
			tail = utf8.RuneCountInString(moreLine(rest)) + 1
		}
		if over := utf8.RuneCountInString(s) + 1 + tail - room; over > 0 {
			// Cut the body further so the message and the count fit, unless
			// that leaves too little of it to be worth giving.
			max := turnTextPerMessage - over
			if n := utf8.RuneCountInString(r.Body); n <= turnTextPerMessage {
				// The body is whole until now: the cut adds its own line.
				max = n - over - utf8.RuneCountInString(messaging.CutLine(r.ID))
			}
			if max >= minBodyShown {
				shown = max
				s = m.present(r.Message, title, folder, answers, shown)
			}
		}
		if utf8.RuneCountInString(s)+1+tail > room {
			parts = append(parts, moreLine(len(full)-i))
			break
		}
		room -= utf8.RuneCountInString(s) + 1
		parts = append(parts, s)
		given = append(given, r.ID)
		if utf8.RuneCountInString(r.Body) <= shown {
			whole = append(whole, r.ID)
		}
	}
	if len(given) > 0 {
		m.hold(session, given, whole)
	}
	return strings.Join(parts, "\n"), nil
}

// quiet: the message starts neither a turn nor a question by itself and waits
// for the user's turn: a reply, or one its sender lowered to information only.
func quiet(r record) bool { return r.Kind == KindReply || r.Handling == extension.HandlingData }

// moreLine counts the messages that did not fit and wait.
func moreLine(n int) string {
	return fmt.Sprintf("%d more %s for this session %s in the inbox; inbox_list lists them.", n,
		plural(n, "message", "messages"), plural(n, "waits", "wait"))
}

// noticeLine is one line with the count and the senders of the messages.
func noticeLine(rs []record) string {
	return fmt.Sprintf("nestbox inbox: %d unread %s for this session, from %s; inbox_list lists them and inbox_read reads one.",
		len(rs), plural(len(rs), "message", "messages"), sendersOf(rs))
}

// senderLine is the entry's sender-only form: senders and the count, the
// content only when the user asks for it.
func senderLine(rs []record) string {
	return fmt.Sprintf("nestbox inbox: %d %s, from %s; the content is read with inbox_read "+
		"only when the user asks for it.", len(rs), plural(len(rs), "message", "messages"), sendersOf(rs))
}

func sendersOf(rs []record) string {
	var names []string
	count := map[string]int{}
	for _, r := range rs {
		f := form.FromText(r.Message)
		if count[f] == 0 {
			names = append(names, f)
		}
		count[f]++
	}
	for i, n := range names {
		if c := count[n]; c > 1 {
			names[i] = fmt.Sprintf("%s x%d", n, c)
		}
	}
	return strings.Join(names, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// eventsAtTurn is the line of the open action events that the
// subscriptions acting at a turn match and that this session was not
// given yet: in full, or as a count with codes, with the ids of the events
// the line carries. Which events a session was given is kept in memory
// by the caller once the line fits the text: after a restart they may be
// given once more.
func (m *Module) eventsAtTurn(tx *store.Tx, subs []events.Subscription, session string) (string, []int64) {
	var turn []events.Subscription
	for _, s := range subs {
		if s.AtTurn() {
			turn = append(turn, s)
		}
	}
	if len(turn) == 0 {
		return "", nil
	}
	open, err := m.c.Events().ListTx(context.Background(), tx, false)
	if err != nil {
		return "", nil
	}
	var full, notice []events.Event
	var ids []int64
	for _, e := range open {
		held := events.HeldUntil(subs, func(s events.Subscription) bool { return s.MatchesEvent(e) }, e.Started, time.Local)
		if m.eventGiven[session][e.ID] || held.After(m.c.Now()) {
			continue
		}
		f, n := false, false
		for _, s := range turn {
			if s.MatchesEvent(e) {
				if s.Do == events.DoDeliver {
					f = true
				} else {
					n = true
				}
			}
		}
		switch {
		case f:
			full = append(full, e)
		case n:
			notice = append(notice, e)
		default:
			continue
		}
		ids = append(ids, e.ID)
	}
	var lines []string
	if len(notice) > 0 {
		var codes []string
		for _, e := range notice {
			if !slices.Contains(codes, e.Code) {
				codes = append(codes, e.Code)
			}
		}
		lines = append(lines, fmt.Sprintf("nestbox has %d open %s that %s the user: %s. See them with the tool events_list.",
			len(notice), plural(len(notice), "event", "events"), plural(len(notice), "needs", "need"), strings.Join(codes, ", ")))
	}
	for _, e := range full {
		lines = append(lines, "nestbox event: "+e.Line())
	}
	return strings.Join(lines, "\n"), ids
}

// held reports whether a message was given in full and waits for its
// session's report.
func (m *Module) held(id string) bool {
	for _, p := range m.pending {
		if slices.Contains(p.ids, id) {
			return true
		}
	}
	return false
}

// hold keeps the messages given to session until the hook reports the text
// delivered, or asking.DeliveryAckWait passes.
func (m *Module) hold(session string, ids, whole []string) {
	if old, ok := m.pending[session]; ok {
		old.timer.Stop()
	}
	p := &pending{ids: ids, whole: whole}
	p.timer = m.c.At(m.c.Now().Add(asking.DeliveryAckWait), core.Act, "deliver.unacknowledged", func() {
		if m.pending[session] == p {
			delete(m.pending, session)
			m.c.Log().Info("inbox.deliver", "the hook did not report the text delivered; the messages stay unread",
				"session", session, "messages", len(ids))
		}
	})
	m.pending[session] = p
}

// delivered marks what was given to the session read by it.
func (m *Module) delivered(call *core.Call) {
	session := call.Caller.Session
	p, ok := m.pending[session]
	if !ok {
		call.Reply(struct{}{})
		return
	}
	p.timer.Stop()
	delete(m.pending, session)
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		for _, id := range p.ids {
			r, err := get(tx, id)
			if err == errNoMessage {
				continue
			}
			if err != nil {
				return err
			}
			if r.State != StateUnread {
				continue
			}
			r.step(Step{At: now, What: stepDelivered, By: session})
			if slices.Contains(p.whole, id) && m.closesWhenHad(r.Message, call.Caller.Folder) {
				hadWhole(&r, session, now)
			} else {
				markRead(&r, session, now)
			}
			if err := m.saveEnding(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_write"), "delivered messages could not be marked read")
	}
	call.Reply(struct{}{})
}

// hadWhole marks a message done that session has whole and that asks for
// nothing more: a reply, or a message that is data.
func hadWhole(r *record, session string, at time.Time) {
	r.setState(StateDone, session, at, "had whole")
	if !slices.Contains(r.ReadBy, session) {
		r.ReadBy = append(r.ReadBy, session)
	}
}

// markRead marks a message read by session.
func markRead(r *record, session string, at time.Time) {
	r.setState(StateRead, session, at, "")
	if !slices.Contains(r.ReadBy, session) {
		r.ReadBy = append(r.ReadBy, session)
	}
}
