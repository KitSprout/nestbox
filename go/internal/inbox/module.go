// Package inbox is the feature module of the host's inbox: one inbox per
// host, on disk, that every message enters first through one write path
// (source, target, sending scope, rate and size, de-duplication, capacity).
// A message waits there until a session queries, reads, claims and
// marks it; it is brought into a session only where a subscription of
// its folder, of the entry or of the session itself says so, at the
// start of a turn or of a new session, never as an interruption.
//
// The module keeps the messages (inbox_messages), their status and history
// beside them (inbox_history) and the sessions' own subscription items
// (inbox_subscriptions), and in inbox_progress how far each message for an
// extension is, which the package handover gives to its program, and which
// messages the user was asked about, by the package asking. Untargeted
// messages are given a folder by the rules of config/rules.toml. Refused content is handed to the module that keeps
// it, through the core.
package inbox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/events"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Option tunes a Module.
type Option func(*Module)

// Module is the inbox module.
type Module struct {
	c core.Core

	// sent are the times of each session's messages in the last
	// minute, for the rate cap; in memory only.
	sent map[string][]time.Time
	// pending are the messages given in full to each session, waiting
	// for the hook's report.
	pending map[string]*pending
	// eventGiven are the events given to each session at a turn.
	eventGiven map[string]map[int64]bool
	// away are the sessions whose newest prompt is not the user's: that turn
	// brings nothing in. In memory only: a prompt nestbox did not see counts
	// as the user's.
	away map[string]bool
	// rulesWarned are the rules (by folder and line) already announced as
	// naming a folder that is not listed.
	rulesWarned map[string]bool
	expiry      *core.Timer
	// ownEnd is when the next ended session's own items are dropped.
	ownEnd *core.Timer
	// called are the open sessions that called each extension's tools, by
	// the extension's name; in memory only.
	called map[string][]string

	// ask has the user asked about messages that wait, through host; asked is
	// the question whose line began each session's turn, answers what the user
	// answered in each session's turn: whether to bring the messages in.
	ask     *asking.Service
	host    asking.Host
	asked   map[string]string
	answers map[string]bool
	// delivering is the delivery whose line began each session's turn, for
	// messages that come in by themselves.
	delivering map[string]string

	// hand gives the messages for extensions to their programs, with runner.
	hand   *handover.Service
	runner handover.Runner

	drop string // the test build's folder of messages to write
}

// WithRunner replaces what hands an item to an extension's program.
func WithRunner(r handover.Runner) Option { return func(m *Module) { m.runner = r } }

// WithHost replaces how a session is found idle and given a line.
func WithHost(h asking.Host) Option { return func(m *Module) { m.host = h } }

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Start registers the handlers, contributors and subscribers, returns the
// claims of sessions that ended while the warden was down, drops the own
// items of those that do not come back, and arms the expiry of messages.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.sent, m.pending, m.eventGiven = map[string][]time.Time{}, map[string]*pending{}, map[string]map[int64]bool{}
	m.away = map[string]bool{}
	c.Handle(OpList, m.listOp)
	c.Handle(OpRead, m.readOp)
	c.Handle(OpMark, m.markOp)
	c.Handle(OpClaim, m.claimOp)
	c.Handle(OpReassign, m.reassignOp)
	c.Handle(OpSubscribe, m.subscribeOp)
	c.Handle(OpUnsubscribe, m.unsubscribeOp)
	c.Handle(OpDelete, m.deleteOp)
	c.Handle(OpDelivered, m.delivered)
	c.Handle(OpAPISend, m.apiSend)
	m.called = map[string][]string{}
	c.On(core.OnNotify(core.NotifyExtensionCalled, core.Act, m.onExtensionCalled))
	messaging.Start(c, inboxSide{m})
	extapi.Start(c, apiSide{m})
	c.Changes().Register(change.Kind{Name: KindDelete, Content: IDArgs{}, Plan: m.planDelete, Apply: m.applyDelete, Outcome: deletedOutcome})
	c.On(core.OnSignal(eventTurnStart, core.Act, m.onPrompt))
	c.Contribute(core.TextPart(m.textPart))
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.ImpactPart(m.impact))
	c.Contribute(core.SettingPart(m.settingSays))
	c.Contribute(core.SubscriptionReader(tables.OwnItems))
	c.On(core.OnFact(facts.FactSession, core.Act, m.onSession))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, m.onFolderRemoved))
	c.On(core.OnNotify(core.NotifySessionArchived, core.Act, func(any) { m.endOwnItems() }))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.checkRules() }))
	m.checkRules()
	m.releaseEnded()
	m.endOwnItems()
	m.startHandover(c)
	m.startAsking(c)
	m.armExpiry()
	m.startDrop()
	return nil
}

// onSession acts on a session that ended or was archived: its
// claims return to unread, and its own subscription ends unless it can come
// back.
func (m *Module) onSession(ch facts.Change) {
	if ch.New == nil {
		m.sessionEnded(ch.Key)
	}
	if ch.New == nil || ch.Old == nil {
		m.ask.Look()
	}
}

// sessionEnded returns the session's claims.
func (m *Module) sessionEnded(session string) {
	now := m.c.Now()
	delete(m.eventGiven, session)
	delete(m.away, session)
	delete(m.asked, session)
	delete(m.answers, session)
	delete(m.delivering, session)
	for ext, list := range m.called {
		m.called[ext] = slices.DeleteFunc(list, func(s string) bool { return s == session })
	}
	if p, ok := m.pending[session]; ok {
		p.timer.Stop()
		delete(m.pending, session)
	}
	returned := 0
	err := m.c.Tx(func(tx *store.Tx) error {
		w, args := tables.InStates(StateInProgress)
		claimed, err := query(tx, w+" AND h.claimed_by = ?", append(args, session)...)
		if err != nil {
			return err
		}
		for _, r := range claimed {
			r.setState(StateUnread, "nestbox", now, "the claiming session ended unfinished")
			if err := m.saveStatus(tx, r); err != nil {
				return err
			}
			returned++
		}
		return nil
	})
	m.endOwnItems()
	if err != nil {
		m.c.Log().WarnErr("inbox.claim", logx.Code(err, "db_write"), "an ended session's claims could not be returned")
		return
	}
	if returned > 0 {
		m.c.Log().Info("inbox.claim", "an ended session's claimed messages are unread again", "session", session, "messages", returned)
	}
}

// releaseEnded returns the claims of the sessions the records show as no
// longer running (they ended while the warden was down). Without a module
// that keeps the sessions nothing is judged.
func (m *Module) releaseEnded() {
	var ended []string
	err := m.c.Tx(func(tx *store.Tx) error {
		sessions, err := core.Sessions(m.c, tx)
		if err != nil {
			return err
		}
		active := map[string]bool{}
		for _, cv := range sessions {
			if cv.Active {
				active[cv.ID] = true
			}
		}
		w, args := tables.InStates(StateInProgress)
		claimed, err := query(tx, w, args...)
		if err != nil {
			return err
		}
		for _, r := range claimed {
			if !active[r.ClaimedBy] && !slices.Contains(ended, r.ClaimedBy) {
				ended = append(ended, r.ClaimedBy)
			}
		}
		return nil
	})
	if err != nil {
		return
	}
	for _, session := range ended {
		m.sessionEnded(session)
	}
}

// endOwnItems drops the own items of the sessions that do not come back:
// archived, of a removed folder, or ended longer ago than Claude Code resumes
// a session. A restart of a service ends its sessions and resumes them, so
// the items of the others stay, and it looks again when the next one is past
// that time. Without a module that keeps the sessions nothing is judged.
func (m *Module) endOwnItems() {
	m.ownEnd.Stop()
	m.ownEnd = nil
	now := m.c.Now()
	var next time.Time
	err := m.c.Tx(func(tx *store.Tx) error {
		subs, err := tables.Subscribers(tx)
		if err != nil || len(subs) == 0 {
			return err
		}
		sessions, err := core.Sessions(m.c, tx)
		if err != nil {
			return err
		}
		for _, id := range subs {
			i := slices.IndexFunc(sessions, func(s core.SessionRecord) bool { return s.ID == id })
			if i >= 0 && sessions[i].Active {
				continue
			}
			if i >= 0 && !sessions[i].Gone {
				if until := sessions[i].Ended.Add(coredecl.ResumeWindow); until.After(now) {
					if next.IsZero() || until.Before(next) {
						next = until
					}
					continue
				}
			}
			if err := tables.SetOwnItems(tx, id, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if !errors.Is(err, core.ErrNoReader) {
			m.c.Log().WarnErr("inbox.subscribe", logx.Code(err, "db_write"), "the subscriptions of ended sessions could not be dropped")
		}
		return
	}
	if !next.IsZero() {
		m.ownEnd = m.c.At(next, core.Act, "own_items", m.endOwnItems)
	}
}

// armExpiry sets the timer of the next end of validity.
func (m *Module) armExpiry() {
	m.expiry.Stop()
	m.expiry = nil
	var next time.Time
	var ok bool
	if err := m.c.Tx(func(tx *store.Tx) (err error) { next, ok, err = tables.NextExpiry(tx, unhandled...); return }); err != nil || !ok {
		return
	}
	m.expiry = m.c.At(next, core.Act, "expire", m.expire)
}

// expire marks the unhandled messages whose validity passed expired.
func (m *Module) expire() {
	m.expiry = nil
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		w, args := tables.InStates(unhandled...)
		list, err := query(tx, w+" AND m.expires_at IS NOT NULL AND m.expires_at <= ?", append(args, tables.MS(now))...)
		if err != nil {
			return err
		}
		for _, r := range list {
			r.setState(StateExpired, "nestbox", now, "its validity passed")
			if err := m.saveEnding(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.expire", logx.Code(err, "db_write"), "expired messages could not be marked")
	}
	m.armExpiry()
	m.hand.Look() // those behind an expired item are next
}

// sweep deletes the messages that ended before inbox.finished_retention, in
// the pass of the sweep that sent the notification; unhandled ones of any
// age stay.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	if !ok {
		return
	}
	defer m.settleFailures()
	cutoff := s.At.Add(-keyFinishedRetention.Get(m.c.Settings()))
	var n int
	err := m.c.Tx(func(tx *store.Tx) (err error) { n, err = tables.DeleteEnded(tx, -1, cutoff, ended...); return })
	if err != nil {
		m.c.Log().WarnErr("inbox.sweep", logx.Code(err, "db_write"), "ended messages could not be deleted")
		return
	}
	if n > 0 {
		m.c.Log().Info("inbox.sweep", "ended messages past their retention were deleted", "deleted", n)
	}
	m.closeFullIfRoom()
}

// onFolderRemoved marks the messages for a removed folder and its
// sessions target removed (they stay, to be handed over, skipped or
// deleted), drops its sessions' own items, and opens rules_disabled for each
// rule that names it.
func (m *Module) onFolderRemoved(data any) {
	fr, ok := data.(core.FolderRemoved)
	if !ok || fr.Short == "" {
		return
	}
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		w, args := tables.InStates(unhandled...)
		list, err := query(tx, w+" AND m.target_folder = ?", append(args, fr.Short)...)
		if err != nil {
			return err
		}
		for _, r := range list {
			r.TargetRemoved = true
			r.step(Step{At: now, What: stepRemoved, Note: "folder " + fr.Short + " was removed"})
			if err := m.saveStatus(tx, r); err != nil {
				return err
			}
		}
		sessions, err := core.Sessions(m.c, tx)
		if errors.Is(err, core.ErrNoReader) {
			return nil
		}
		for _, s := range sessions {
			if s.Folder != fr.Short {
				continue
			}
			if err := tables.SetOwnItems(tx, s.ID, nil); err != nil {
				return err
			}
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.folder_removed", logx.Code(err, "db_write"), "messages of a removed folder could not be marked")
	}
	m.checkRules()
}

// ruleLine is one rule of the rules file and the folder it names.
type ruleLine struct{ line, folder string }

// ruleLines are the default handler and the dispatch rules, as "default
// handler" and "dispatch rule <n>".
func (m *Module) ruleLines() []ruleLine {
	set := m.c.Settings()
	out := []ruleLine{{"default handler", keyUntargeted.Get(set)}}
	list, _ := rules.Parse(keyDispatch.Get(set))
	for i, r := range list {
		out = append(out, ruleLine{"dispatch rule " + itoa(i+1), r.To})
	}
	return out
}

// checkRules opens rules_disabled for each rule that names a folder that is
// not listed, whether it was removed or never added. A rule is announced
// once while it stays as it is, and again if it was fixed and broken again
// (also after an acknowledgement, see whole).
func (m *Module) checkRules() {
	listed := append([]string{core.EntryFolder}, m.c.Settings().Folders()...)
	now := map[string]bool{}
	for _, r := range m.ruleLines() {
		key := r.folder + ":" + r.line
		if r.folder == "" || slices.Contains(listed, r.folder) {
			continue
		}
		now[key] = true
		if !m.rulesWarned[key] {
			m.c.Emit(codeRulesDisabled, events.Occurrence{Key: key,
				Fields: map[string]string{"folder": r.folder, "rule": r.line}})
		}
	}
	m.whole(now)
	m.rulesWarned = now
}

// whole ends the hold of an acknowledged rules_disabled whose rule is whole
// again, so the same rule broken later is announced again. An event not yet
// acknowledged stays open: only an acknowledgement closes it.
func (m *Module) whole(now map[string]bool) {
	var fixed []string
	for key := range m.rulesWarned {
		if !now[key] {
			fixed = append(fixed, key)
		}
	}
	if len(fixed) == 0 {
		return
	}
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		m.c.Log().WarnErr("inbox.rules", err, "the open events could not be read; an acknowledged rule event keeps its hold")
		return
	}
	for _, key := range fixed {
		if !slices.ContainsFunc(open, func(e events.Event) bool { return e.Code == codeRulesDisabled.Name() && e.Key == key }) {
			m.c.Resolve(codeRulesDisabled, "", key)
		}
	}
}

// rulesNaming lists the rules that name folder.
func (m *Module) rulesNaming(folder string) []string {
	var out []string
	for _, r := range m.ruleLines() {
		if r.folder == folder {
			out = append(out, r.line)
		}
	}
	return out
}

// impact says what disabling or removing a folder does to the inbox.
func (m *Module) impact(folder string, kind core.ImpactKind) []string {
	var n int
	err := m.c.Tx(func(tx *store.Tx) error {
		w, args := tables.InStates(unhandled...)
		return tx.QueryRow(`SELECT count(*) FROM inbox_messages m JOIN inbox_history h ON h.msg_id = m.id WHERE `+w+
			` AND m.target_folder = ?`, append(args, folder)...).Scan(&n)
	})
	if err != nil {
		n = 0
	}
	rules := m.rulesNaming(folder)
	var out []string
	switch kind {
	case core.ImpactDisable:
		if n > 0 {
			out = append(out, fmt.Sprintf("%d unhandled inbox %s in the inbox until it is enabled.", n, plural(n, "message for it waits", "messages for it wait")))
		}
	case core.ImpactRemove:
		if n > 0 {
			out = append(out, fmt.Sprintf("%d unhandled inbox %s in the inbox, marked target removed.", n, plural(n, "message for it stays", "messages for it stay")))
		}
		for _, r := range rules {
			out = append(out, fmt.Sprintf("The inbox's %s names it and is skipped from then on (rules_disabled).", r))
		}
	}
	return out
}

// statusPart gives the host fields of the inbox: messages unread or
// claimed too long, those an extension could not take, and whether the entry sees senders only.
func (m *Module) statusPart(b *statusdoc.Builder) {
	set := m.c.Settings()
	b.Host("entry_sender_only", keySenderOnly.Get(set), "host.toml")
	now := b.Now()
	var list []record
	if err := m.c.Tx(func(tx *store.Tx) (err error) {
		w, args := tables.InStates(append([]string{StateFailed}, unhandled...)...)
		list, err = query(tx, w, args...)
		return
	}); err != nil {
		b.UnknownHost("unread_messages", "the inbox")
		b.UnknownHost("long_claimed_messages", "the inbox")
		return
	}
	unreadAfter, claimAfter := keyUnreadWarn.Get(set), keyClaimWarn.Get(set)
	unread, claimed := 0, 0
	per := map[string]any{}
	for _, r := range list {
		switch {
		case r.State == StateUnread && now.Sub(r.UnreadSince) >= unreadAfter,
			r.State == StateRead && now.Sub(r.StateChangedAt) >= unreadAfter,
			r.State == StateFailed:
			unread++
			t := form.ToText(r.Message)
			n, _ := per[t].(int)
			per[t] = n + 1
		case r.State == StateInProgress && now.Sub(r.ClaimedAt) >= claimAfter:
			claimed++
		}
	}
	b.Host("unread_messages", map[string]any{"count": unread, "per_target": per}, "the inbox")
	b.Host("long_claimed_messages", claimed, "the inbox")
}
