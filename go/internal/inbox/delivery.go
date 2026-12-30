package inbox

// What comes into the sessions. The package plan decides all of it, from one reading of
// what is stored and of the sessions, which the package reading makes; here what a plan
// found to have ended is stored, and what it wants done is done: a line written, a question
// asked, an item handed to its extension. Every trigger ends in look, which plans anew,
// so that nothing is decided twice and a restart of the warden comes to the same plan.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// The hook events whose text the inbox adds to.
const (
	eventTurnStart = decl.HookUserPromptSubmit
	// eventAnswer is the hook event of an answered question.
	eventAnswer = decl.HookPostToolUse
)

// talk is what is kept in memory of a session's turn, by the hooks' signals.
type talk struct {
	// own is what nestbox began the turn for, a delivery or a question, and id its
	// line's; "" for any other turn. away: the prompt was not the user's.
	own  plan.Kind
	id   string
	away bool
	at   time.Time // when the prompt came
	// texts are when messages were last handed over for which text of the hook's.
	texts map[string]time.Time
	// answered is set from the answer to a question to the end of its turn, brings
	// where it brings the messages in.
	answered, brings bool
	named            []string // the messages that the answered question named
	spoke            time.Time
	// notices are those of the turn that began at began, by the sessions' records; ended
	// late: the turn's end was heard after the next one's prompt, and its hook can still ask.
	notices notice.Turn
	began   time.Time
	late    bool
	// bare are messages of which the session was told in one line and the user was not shown
	// yet; atEnd what no text of a turn that has ended showed; shows what each text for the
	// user holds, until the hook reports it.
	bare  []string
	atEnd []shown
	shows map[string][]shown
	// notGiven is when a line could not be given to the session, for the misses-th time since
	// it last showed itself; again when the next is tried. shut: its socket did not take it.
	notGiven, again time.Time
	misses          int
	shut            bool
}

// talked is what a plan goes by of that.
func (m *Module) talked(session string) (out sessions.Talk) {
	if t := m.talks[session]; t != nil {
		out = sessions.Talk{Spoke: t.spoke, Looked: t.notices.Looked, LookedAtEvents: t.notices.LookedAtEvents, NotGiven: t.notGiven, Again: t.again, Shut: t.shut}
	}
	return out
}

func (m *Module) talkOf(session string) *talk {
	if m.talks[session] == nil {
		m.talks[session] = &talk{}
	}
	return m.talks[session]
}

// ms is a time as the tables keep one, so that both compare.
func ms(t time.Time) time.Time { return t.Truncate(time.Millisecond) }

// onPrompt notes whose turn begins. The hook sends its signal before it asks for the
// turn's text.
func (m *Module) onPrompt(s core.Signal) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	_ = json.Unmarshal(s.Payload, &in)
	prompt := in.Prompt
	t := m.talkOf(s.Session)
	stood := m.asks(s.Session)
	answered := t.answered || stood
	t.own, t.id, t.at = "", "", s.At
	t.notGiven, t.misses = time.Time{}, 0 // it is there
	switch kind, id, _ := question.Of(prompt); kind {
	case question.Asks:
		t.own, t.id, t.answered = plan.KindQuestion, id, false
	case question.Delivers:
		t.own, t.id = plan.KindDelivery, id
	case question.Tells:
		t.own, t.id = plan.KindNotice, id
	}
	if _, woke := claudetext.Woken(prompt); t.own != "" && woke {
		m.sees(s.Session, s.Folder, able.Wake, true)
	} else if t.own != "" {
		m.sees(s.Session, s.Folder, able.Line, true)
	}
	if t.away = !hooktext.FromUserAfter(prompt, answered); !t.away {
		t.answered, t.spoke = false, ms(s.At)
		if stood { // what the user said in its place is stored at once
			m.look()
		}
	}
	m.follow(s.Session, s.Folder)
}

// asks says whether a question that its session took stands there.
func (m *Module) asks(session string) (is bool) {
	_ = m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		is = slices.ContainsFunc(rows, func(r tables.Row) bool { return r.Receiver == session && stands(r) })
		return err
	})
	return is
}

func stands(r tables.Row) bool {
	return r.Kind == plan.KindQuestion && (r.Stage == string(plan.Handed) || r.Stage == string(plan.Shown))
}

// onTurnEnd has a plan made of how a turn ended, which the sessions' records hold by then.
// The end of one can be heard after the prompt that began the next.
func (m *Module) onTurnEnd(s core.Signal) {
	at := s.At
	t := m.talkOf(s.Session)
	if t.late { // the end before this one, whose hook did not ask for a notice
		m.follow(s.Session, s.Folder)
	}
	if s.Event == decl.HookInterrupt && t.own != "" && turns.Interrupts(at, t.at).Equal(t.at) {
		at = time.Time{} // of the turn before the line's
	}
	if t.late = t.at.After(at); !t.late {
		m.leaves(s.Session, s.Event == decl.HookStop)
		t.own, t.id, t.answered = "", "", false
	} else if s.Event != decl.HookStop { // whose hook asks for none
		m.follow(s.Session, s.Folder)
	}
	m.look()
}

// sees tells what a session showed of what its version of Claude Code can do.
func (m *Module) sees(session, folder, capability string, there bool) {
	version := m.c.Facts().ClaudeVersion(ipc.Folder(folder))
	_ = m.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(m.c, tx)
		for _, s := range all {
			if s.ID == session {
				version = sessions.Version(m.c, s)
			}
		}
		return err
	})
	core.SeeCapability(m.c, core.CapabilitySeen{Version: version,
		Capability: capability, Folder: folder, There: there})
	if !there {
		m.c.Log().Info("inbox.line", "a session did not do what a line of nestbox's asks for", "session", session, "capability", capability)
	}
}

// onBox notes that the question's box is before the user.
func (m *Module) onBox(s core.Signal) {
	box := asking.Shows(s.Event, s.Payload)
	if !box.Is {
		return
	}
	at := ms(s.At)
	was := m.questionTo(s.Session, plan.Shown, at, func(r tables.Row) bool {
		// One that counted as lost can stand again after a restart.
		return !at.Before(r.At) && (r.Stage == string(plan.Handed) || box.Ours && r.Stage == string(plan.Lost))
	})
	if box.Ours || was && s.Event == decl.HookPreToolUse {
		m.sees(s.Session, s.Folder, able.Question, true)
	}
}

// questionTo brings the rows of the session's question that pass to a stage, and says
// whether there were any.
func (m *Module) questionTo(session string, stage plan.Stage, at time.Time, which func(tables.Row) bool) (any bool) {
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		for _, r := range rows {
			if err == nil && r.Kind == plan.KindQuestion && r.Receiver == session && which(r) {
				r.Stage, r.At, any = string(stage), ms(at), true
				err = tables.SetRow(tx, r)
			}
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_write"), "how far a question is could not be recorded", "session", session)
	}
	return any
}

// onAnswer stores what the user answered to nestbox's question before anything counts it:
// the messages are to come in, which the hook's text does next, or they are put off.
func (m *Module) onAnswer(s core.Signal) {
	a := asking.Answer(s.Payload)
	if !a.Is {
		return
	}
	var named []string
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Receiver == s.Session && (stands(r) && !a.Other || a.Ours && r.Kind == plan.KindQuestion && r.Stage == string(plan.Lost)) {
				named = append(named, r.Message)
			}
		}
		if len(named) == 0 {
			return nil
		}
		if a.Brings { // should they not reach the session, they are not asked about anew at once
			for _, id := range named {
				if err == nil {
					err = tables.SetRow(tx, tables.Row{Message: id, Receiver: s.Session, Kind: plan.KindQuestion, Stage: string(plan.Lost), At: ms(s.At)})
				}
			}
			return err
		}
		if err := tables.DropRows(tx, plan.KindQuestion, s.Session); err != nil {
			return err
		}
		return m.putOff(tx, s.Session, ms(s.At), named)
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_write"), "the answer to a question could not be recorded", "session", s.Session)
	}
	t := m.talkOf(s.Session)
	if len(named) == 0 && !a.Ours { // to a question of Claude's own, maybe after nestbox's
		t.brings, t.named = false, nil
		return
	}
	t.answered, t.brings, t.named = true, a.Brings, named
	if !a.Brings {
		m.look()
	}
}

// putOff has the messages wait until the user asks for them.
func (m *Module) putOff(tx *store.Tx, session string, at time.Time, messages []string) error {
	return m.each(tx, messages, func(r *stored.Record) bool {
		if r.State != StateUnread || r.Unclaimed != nil {
			return false
		}
		r.Unclaimed = &form.Unclaimed{Reason: messaging.PutOff, Session: session, Since: at}
		return true
	})
}

// each lets fn change messages and saves those it changed; one that is gone is passed
// over.
func (m *Module) each(tx *store.Tx, messages []string, fn func(*stored.Record) bool) error {
	for _, id := range messages {
		r, err := stored.Get(tx, id)
		if errors.Is(err, stored.ErrNoMessage) {
			continue
		}
		if err != nil {
			return err
		}
		state := r.State
		if !fn(&r) {
			continue
		}
		save := m.saveStatus
		if r.State != state {
			save = m.saveEnding
		}
		if err := save(tx, r); err != nil {
			return err
		}
	}
	return nil
}

// view is one reading of the inbox and of the sessions.
type view = reading.View

// read reads the inbox and the sessions as they are. open are Claude Code's own records of
// the sessions, nil while nobody read them.
func (m *Module) read(tx *store.Tx, open map[string]claudetext.OpenSession) (*view, error) {
	return m.readWith(tx, open, func(*plan.Input) {})
}

// readWith is read with other lists than those in force, which suppose puts in.
func (m *Module) readWith(tx *store.Tx, open map[string]claudetext.OpenSession, suppose func(*plan.Input)) (*view, error) {
	set := m.c.Settings()
	o := reading.Options{C: m.c, WaitingAfter: keyUnreadWarn.Get(set), SenderOnly: keySenderOnly.Get(set), Handing: m.hand.Running(),
		NewSessions: math.MaxInt, NotBefore: m.opening.again, Heard: m.from, Talk: m.talked, Hook: m.waiters.In}
	if n := keyNewSessions.Get(set); !n.Off {
		o.NewSessions = n.V
	}
	o.Retry, o.Lost = m.host.Waits()
	return reading.Read(o, tx, open, suppose)
}

// first is the session that is to be open first after the folder's service starts.
func (m *Module) first(folder string) (session string) {
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			session = v.Session(v.First(folder))
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.first", logx.Code(err, "db_read"), "which session is to be open first could not be read", "folder", folder)
	}
	return session
}

// look plans anew and does what is due. It is called whenever something changed that a
// plan rests on.
func (m *Module) look() {
	if m.hand == nil { // starting
		return
	}
	if m.planning { // what a plan stores tells of a change
		m.stale = true
		return
	}
	m.act(m.plan(nil))
}

// act does what a plan that knew nothing of Claude Code's own records wants done.
func (m *Module) act(p plan.Plan) {
	now := m.c.Now()
	if retry, _ := m.host.Waits(); m.from.After(now.Add(retry)) { // the clock was set back since
		m.from = now.Add(retry)
		m.look()
		return
	}
	if m.from.After(now) {
		return
	}
	if p.NeedRecords && !m.reading && !m.again.After(now) {
		m.readRecords()
	}
	if len(p.Openings) > 0 && !m.opening.asked {
		m.openNew()
	}
	for _, l := range p.Lines { // a new session's needs nothing of the records
		m.writeLine(l)
	}
}

// plan makes a plan, stores what it found to have ended, hands over what is due and sets
// the time to look again. The lines are the caller's.
func (m *Module) plan(open map[string]claudetext.OpenSession) plan.Plan {
	m.timer.Stop()
	m.timer = nil
	m.planning, m.stale = true, false
	var p plan.Plan
	var next time.Time
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, open)
		if err != nil {
			return err
		}
		p, next = v.Plan(), v.Again
		return m.keep(tx, v, p.Changes)
	})
	m.planning = false
	now := m.c.Now()
	if m.stale {
		next = now
	}
	if err != nil {
		m.c.Log().WarnErr("inbox.plan", logx.Code(err, "db_write"), "what comes into the sessions could not be planned; it is tried again")
		p, next = plan.Plan{}, now.Add(asking.Retry)
	}
	for _, t := range []time.Time{p.Look, m.again, m.from} {
		if t.After(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	if !next.IsZero() {
		m.timer = m.c.At(next, core.Act, "inbox.plan", m.look)
	}
	m.hand.Hand(p.Hand)
	return p
}

// readRecords reads Claude Code's own records of the open sessions and the login, and
// writes the lines that are due by then.
func (m *Module) readRecords() {
	m.reading = true
	core.Go(m.c, "inbox.sessions", coredecl.DeliveryAckWait, m.host.Open,
		func(_ context.Context, read func() map[string]claudetext.OpenSession) (map[string]claudetext.OpenSession, error) {
			return read(), nil
		},
		func(open map[string]claudetext.OpenSession, err error) {
			if open == nil {
				open = map[string]claudetext.OpenSession{}
			}
			if err != nil {
				m.reading, m.again = false, m.c.Now().Add(asking.Retry)
				m.look()
				return
			}
			p := m.plan(open)
			m.stop(p.Stops)
			if len(p.Lines) == 0 {
				m.reading = false
				return
			}
			records.AfterLogin(m.c, func() {
				m.reading = false
				for _, l := range m.plan(open).Lines {
					m.writeLine(l)
				}
			})
		})
}

// writeLine gives a line to its session, by the hook that waits there or by its socket. Its rows are stored
// first, so that a restart in between writes none twice, and taken back when the line cannot be given.
func (m *Module) writeLine(l plan.Line) {
	if l.New {
		m.begin(l)
		return
	}
	at, session, version, before := ms(m.c.Now()), "", "", 0
	local := "" // the session's id as Claude Code has it
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := parties.Look(m.c, tx)
		if err != nil {
			return err
		}
		for _, s := range v.Sessions {
			if s.Address != "" && parties.WithoutHost(s.Address) == l.Session {
				session, local, version = s.ID, s.LocalID, sessions.Version(m.c, s)
			}
		}
		if l.Kind == plan.KindQuestion { // one that was lost is asked anew
			err = tables.DropRows(tx, l.Kind, session)
		}
		about := l.What
		if l.Kind == plan.KindNotice { // what it tells of is seen when its text is given
			about = []string{""}
		}
		for _, id := range about {
			if err == nil {
				err = tables.SetRow(tx, tables.Row{Message: id, Receiver: session, Kind: l.Kind, Stage: string(plan.Sent), At: at, Woke: l.Woke})
			}
		}
		if err == nil {
			err = tables.SetTried(tx, l.Kind, session, at, l.Tries()...)
		}
		if list, e := tables.Tried(tx); err == nil && e == nil {
			for _, t := range list {
				if t.Kind == l.Kind && t.Session == session && slices.Contains(l.Tries(), t.What) {
					before = max(before, t.Times-1)
				}
			}
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.line", logx.Code(err, "db_write"), "a line could not be recorded, so it is not written")
		m.again = m.c.Now().Add(asking.Retry)
		m.look()
		return
	}
	if before > 1 { // which nothing should lead to
		m.c.Log().Warn("inbox.line", "line_again", "a line is written once more for what earlier ones did not end; each comes later than the one before", "session", session, "kind", string(l.Kind), "before", before)
	}
	if !able.Try(m.c, version, l.Kind, l.Woke) {
		m.unwritten(l, session, at)
		return
	}
	text := question.DeliveryLine(len(l.What), asking.ID(at))
	switch l.Kind {
	case plan.KindQuestion:
		text = question.Line(len(l.What), asking.ID(at))
	case plan.KindNotice:
		text = question.NoticeLine(asking.ID(at))
	}
	core.Go(m.c, "inbox.line", coredecl.DeliveryAckWait, l.Socket, func(ctx context.Context, socket string) (struct{}, error) {
		if l.Woke {
			return struct{}{}, m.host.Ready(local, l.Kind == plan.KindDelivery)
		}
		return struct{}{}, m.host.Write(ctx, socket, text, l.Kind == plan.KindDelivery)
	}, func(_ struct{}, err error) {
		if err == nil && l.Woke && !m.waiters.Wake(session, question.ForWake(text)) {
			err = errNoHook
		}
		if err == nil {
			m.c.Log().Info("inbox.line", "a session was given a line of nestbox's", "session", session, "kind", string(l.Kind), "messages", len(l.What), "woken", l.Woke)
			m.look() // when to look whether it was taken
			return
		}
		m.c.Log().Info("inbox.line", "a line could not be written to a session; it is tried again", "session", session, "kind", string(l.Kind), "reason", err.Error())
		m.unwritten(l, session, at)
		m.holdBack(session, l.Session, !l.Woke && !errors.Is(err, asking.ErrNotIdle))
		m.look()
	})
}

// holdBack has a session to which a line could not be given wait for the next one, each time
// four times as long, and it alone: a process can be gone while Claude Code's record still has
// it idle.
func (m *Module) holdBack(session, address string, shut bool) {
	t, now := m.talkOf(session), m.c.Now()
	folder, _, _ := strings.Cut(address, "/")
	if run, ok := m.c.Servers().State(folder); ok && run.Start.After(t.notGiven) {
		t.misses = 0
	}
	wait, _ := m.host.Waits()
	for range t.misses {
		wait = min(4*wait, asking.PassOver)
	}
	t.misses++
	t.notGiven, t.again, t.shut = now, now.Add(wait), shut
}

// errNoHook: the hook that waited in the session is gone.
var errNoHook = errors.New("no hook waits in the session any more")

// unwritten drops the rows of a line that was not written.
func (m *Module) unwritten(l plan.Line, session string, at time.Time) {
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		for _, r := range rows {
			if err == nil && r.Kind == l.Kind && r.Receiver == session && r.Stage == string(plan.Sent) && r.At.Equal(at) {
				err = tables.DropRows(tx, l.Kind, session, r.Message)
			}
		}
		if err == nil {
			err = tables.Untry(tx, l.Kind, session, l.Tries()...)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.line", logx.Code(err, "db_write"), "a line that was not written could not be taken back", "session", session)
	}
}

// keep stores what a plan found to have ended, which the plan has counted already.
func (m *Module) keep(tx *store.Tx, v *view, changes []plan.Change) error {
	for _, c := range changes {
		session := v.ID(c.Session)
		drop := func(kind plan.Kind) error { return tables.DropRows(tx, kind, session, c.Messages...) }
		var err error
		switch c.Outcome {
		case plan.WaitsAgain:
			err = m.each(tx, c.Messages, func(r *stored.Record) bool {
				if r.State != StateUnread || r.Unclaimed == nil || r.Unclaimed.Reason != string(plan.OpenFailed) {
					return false
				}
				r.Unclaimed = nil
				return true
			})
		case plan.HasExpired:
			err = m.each(tx, c.Messages, func(r *stored.Record) bool {
				if r.State != StateUnread {
					return false
				}
				r.SetState(StateExpired, "nestbox", v.In.Now, "its validity passed")
				return true
			})
		case plan.Settled:
			err = drop(plan.KindDelivery)
		case plan.WasBrokenOff:
			if err = drop(plan.KindDelivery); err == nil {
				err = m.each(tx, c.Messages, func(r *stored.Record) bool {
					if r.State != StateRead || r.Session != session {
						return false // the user marked it since
					}
					if f := r.Target.Folder; f != "" && f != core.EntryFolder && !m.c.Settings().HasFolder(f) {
						r.TargetRemoved = true
					}
					r.BrokenOff(c.At, "the turn in which it was given ended early")
					return true
				})
			}
		case plan.WasUnreported:
			if err = drop(plan.KindDelivery); err == nil {
				err = m.each(tx, c.Messages, func(r *stored.Record) bool {
					if r.State != StateUnread {
						return false
					}
					r.Unclaimed = &form.Unclaimed{Reason: messaging.MaybeReceived, Session: session, Since: c.At}
					return true
				})
			}
		case plan.NotOpened:
			if err = drop(plan.KindDelivery); err == nil {
				err = m.notOpened(tx, c.Messages, c.At)
			}
		case plan.WasPutOff:
			if err = tables.DropRows(tx, plan.KindQuestion, session); err == nil {
				err = m.putOff(tx, session, c.At, c.Messages)
			}
		case plan.NotTaken:
			// A session that lost a wake is not passed over: its line goes to its socket.
			if err = drop(c.Kind); err == nil && !c.Woke {
				err = tables.SetTold(tx, sessions.ToldLine, session, c.At)
			}
			if folder, _, _ := strings.Cut(c.Session, "/"); c.Ran {
				way := able.Line
				if c.Woke {
					way = able.Wake
				}
				tx.AfterCommit(func() { m.sees(session, folder, way, false) })
			}
		case plan.NoBox:
			if err = drop(plan.KindQuestion); err == nil {
				err = tables.SetTold(tx, sessions.ToldBox, session, c.At)
			}
			if folder, _, _ := strings.Cut(c.Session, "/"); c.Ran {
				tx.AfterCommit(func() { m.sees(session, folder, able.Question, false) })
			}
		case plan.WasLost:
			for _, id := range c.Messages {
				if err == nil {
					err = tables.SetRow(tx, tables.Row{Message: id, Receiver: session, Kind: plan.KindQuestion, Stage: string(plan.Lost), At: c.At})
				}
			}
		case plan.Over:
			err = drop(plan.KindQuestion)
		case plan.TimePassed, plan.TimeWaits:
			err = notice.SetTime(tx, c.Outcome, c.Messages[0], c.At)
		}
		if err != nil {
			return err
		}
		m.c.Log().Info("inbox.plan", "what was begun with messages has ended", "how", string(c.Outcome), "kind", string(c.Kind), "session", session, "messages", len(c.Messages))
	}
	return nil
}

// decisions are what a plan says of the messages as they are stored now.
func (m *Module) decisions(tx *store.Tx) (map[string]plan.Decision, *view, error) {
	v, err := m.read(tx, nil)
	if err != nil {
		return nil, nil, err
	}
	return v.Plan().Decisions, v, nil
}

// answerOf is what a write is answered with.
func answerOf(id string, d plan.Decision, ok bool) WriteReply {
	out := WriteReply{ID: id, Delivery: DeliveryWaits, Next: reading.NextOf(d, ok)}
	if ok && d.Next.ComesIn() {
		out.Delivery = DeliverySubscribed
	}
	return out
}
