package inbox

// The inbox as the package that asks about waiting messages sees it: which
// messages wait and into which sessions they would come in full, and what a
// session is given at the question's turn and at its answer.

import (
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/question"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/store"
)

// eventAnswer is the hook event of an answered question.
const eventAnswer = decl.HookPostToolUse

type askSide struct{ m *Module }

// Waiting are the messages that a subscription brings in full into a session
// at the user's next turn there, by their folder. The entry is left out while
// it is shown senders only.
func (a askSide) Waiting(tx *store.Tx) (map[string][]asking.Message, error) {
	m := a.m
	list, err := m.bringable(tx)
	if err != nil {
		return nil, err
	}
	accounts, err := m.accounts(tx)
	if err != nil {
		return nil, err
	}
	subs := map[string][]events.Subscription{}
	subsOf := func(folder, session string) []events.Subscription {
		key := folder + "\x00" + session
		if _, ok := subs[key]; !ok {
			subs[key] = m.subsOf(tx, folder, session)
		}
		return subs[key]
	}
	out := map[string][]asking.Message{}
	for _, r := range list {
		folder := r.Target.Folder
		if folder == "" ||
			folder == core.EntryFolder && keySenderOnly.Get(m.c.Settings()) {
			continue
		}
		w := asking.Message{ID: r.ID, Session: r.Target.Session, Quiet: quiet(r)}
		for _, s := range m.c.Facts().Sessions(folder) {
			if !sameAccount(r.Organization, accounts[s]) {
				continue
			}
			cl := classOf(r, folder, s)
			if cl == forFolder && r.Source.Type == SourceSession && r.Source.ID == s {
				continue
			}
			all := subsOf(folder, s)
			full := func(s events.Subscription) bool {
				return s.AtTurn() && s.Do == events.DoDeliver && matchesMessage(s, r, cl)
			}
			if slices.ContainsFunc(all, full) {
				t := asking.Taker{Session: s, From: heldUntil(all, r, cl),
					Own: slices.ContainsFunc(all[len(subsOf(folder, "")):], full)}
				t.Auto, t.Ask = moments(all, r, cl, t.From)
				w.Takers = append(w.Takers, t)
			}
		}
		if len(w.Takers) > 0 {
			out[folder] = append(out[folder], w)
		}
	}
	return out, nil
}

// moments are when the items with when auto, and ask, that bring the message
// in full let it in by itself: the earliest of their moments, not before from;
// zero where none matches.
func moments(subs []events.Subscription, r record, cl class, from time.Time) (auto, ask time.Time) {
	for _, s := range subs {
		if s.Do != events.DoDeliver || !matchesMessage(s, r, cl) {
			continue
		}
		var at *time.Time
		switch s.When {
		case events.WhenAuto:
			at = &auto
		case events.WhenAsk:
			at = &ask
		default:
			continue
		}
		t := s.Moment(r.arrived(), time.Local)
		if from.After(t) {
			t = from
		}
		if at.IsZero() || t.Before(*at) {
			*at = t
		}
	}
	return auto, ask
}

func (a askSide) Senders(tx *store.Tx, ids []string) (string, error) {
	var rs []record
	for _, id := range ids {
		r, err := get(tx, id)
		if err != nil {
			return "", err
		}
		rs = append(rs, r)
	}
	return sendersOf(rs), nil
}

// onAnswer notes what the user answered to a question in the session.
func (m *Module) onAnswer(s core.Signal) {
	m.answers[s.Session] = asking.Brings(s.Payload)
	m.ask.Signal(s)
}

// askSignals are the other signals a question is followed by.
var askSignals = []string{decl.HookPreToolUse, decl.HookNotification, decl.HookStop, decl.HookStopFailure, decl.HookInterrupt}

// onAskSignal follows a question and ends what is kept of an answer with the
// turn.
func (m *Module) onAskSignal(s core.Signal) {
	if s.Event != "PreToolUse" && s.Event != "Notification" {
		delete(m.answers, s.Session)
		delete(m.asked, s.Session)
		delete(m.delivering, s.Session)
		m.settle(s.Session, s.At)
	}
	m.ask.Signal(s)
}

// questionText is the text of the turn that nestbox's line started, for the
// question id.
func (m *Module) questionText(tx *store.Tx, folder, session, id string) (string, error) {
	return m.ask.Asked(tx, folder, session, id)
}

// answerText is what follows the answer "Bring it in": the text a turn of the
// user's would have had, or that nothing is left.
func (m *Module) answerText(tx *store.Tx, folder, session string) (string, error) {
	text, err := m.compose(tx, folder, session, events.WhenTurn, api.TurnTextMax, false)
	if err == nil && text == "" {
		text = asking.Elsewhere
	}
	return text, err
}

// deliveryText is the text of the turn that nestbox's line for the delivery
// id started: what a turn of the user's would have had, but replies and what
// was lowered to information only, with a note that the user is not there; or
// that there is nothing to do, when the line is not the one nestbox sent
// there last or nothing waits any more.
func (m *Module) deliveryText(tx *store.Tx, folder, session, id string) (string, error) {
	if !m.ask.Delivering(session, id) {
		return asking.NoDelivery, nil
	}
	text, err := m.compose(tx, folder, session, events.WhenTurn, api.TurnTextMax, true)
	if err != nil || text == "" {
		return asking.NoDelivery, err
	}
	return asking.Delivered + "\n" + text, nil
}

// startAsking starts the questions about waiting messages.
func (m *Module) startAsking(c core.Core) {
	m.asked, m.answers, m.delivering = map[string]string{}, map[string]bool{}, map[string]string{}
	m.ask = asking.New(c, askSide{m}, m.host)
	c.On(core.OnSignal(eventAnswer, core.Act, m.onAnswer))
	for _, ev := range askSignals {
		c.On(core.OnSignal(ev, core.Act, m.onAskSignal))
	}
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.ask.Look() }))
	m.ask.Look()
}

// askingSays tells, once inbox.waiting_notice_after was turned on, that no folder's
// list subscribes to messages.
func (m *Module) askingSays() string {
	set := m.c.Settings()
	if question.After.Get(set).Off {
		return ""
	}
	for _, f := range append(set.Folders(), core.EntryFolder) {
		if f == core.EntryFolder && keySenderOnly.Get(set) {
			continue
		}
		_, subs, err := events.EffectiveSubscriptions(set, f, core.EntryFolder)
		if err == nil && slices.ContainsFunc(subs, asksOf) {
			return ""
		}
	}
	return "No folder subscribes to messages, so only a conversation that subscribed for itself is asked: set folder.subscribe."
}

// asksOf: the item brings messages in full at a turn, which the user can be
// asked about.
func asksOf(s events.Subscription) bool {
	return s.AtTurn() && s.Do == events.DoDeliver &&
		(s.Meets(events.Subscription{Kinds: []string{KindMessage}, From: s.From}) || s.Meets(events.Subscription{Kinds: []string{KindReply}, From: s.From}))
}
