// Package inbox is the feature module of the host's inbox: one inbox per
// host, on disk, that every message enters first through one write path
// (source, target, sending scope, rate and size, de-duplication, capacity).
// A message waits there until a session is given it, by a query or a
// claim, or the user marks it; it is brought into a session only where a subscription of
// its folder, of the entry or of the session itself says so, at the
// start of a turn or of a new session, never as an interruption.
//
// The module keeps the messages (inbox_messages), their status and history
// beside them (inbox_history) and the sessions' own subscription items
// (inbox_subscriptions), and in inbox_progress how far each message for an
// extension is, which the package handover gives to its program, which
// messages the user was asked about, by the package asking, and which a
// session was given in a turn that has not ended. Untargeted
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
	"nestbox/internal/core/installed"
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
	// goneAt is when the next session that ended does not come back any more.
	goneAt *core.Timer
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

// Start registers the handlers, contributors and subscribers, has the messages
// wait again whose sessions do not come back and drops these sessions' own
// items, and arms the expiry of messages.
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
	c.Handle(OpDelivered, m.delivered)
	c.Handle(OpAPISend, m.apiSend)
	m.called = map[string][]string{}
	c.On(core.OnNotify(installed.NotifyCalled, core.Act, m.onExtensionCalled))
	messaging.Start(c, inboxSide{m})
	extapi.Start(c, apiSide{m})
	c.Changes().Register(change.Kind{Name: KindDelete, Plan: m.planDelete, Apply: m.applyDelete, Outcome: deletedOutcome})
	c.On(core.OnSignal(eventTurnStart, core.Act, m.onPrompt))
	c.Contribute(core.TextPart(m.textPart))
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.ImpactPart(m.impact))
	c.Contribute(core.SettingPart(m.settingSays))
	c.Contribute(core.SubscriptionReader(tables.OwnItems))
	c.Contribute(core.DeliveryReader(m.deliveryOf))
	c.On(core.OnFact(facts.FactSession, core.Act, m.onSession))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, m.onFolderRemoved))
	c.On(core.OnNotify(core.NotifySessionArchived, core.Act, func(any) { m.lookForGone() }))
	c.On(core.OnFact(facts.FactAccount, core.Act, func(facts.Change) {
		m.lookForGone()
		m.ask.Look()
	}))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { m.checkRules() }))
	m.checkRules()
	m.lookForGone()
	m.startHandover(c)
	m.startAsking(c)
	m.armExpiry()
	m.startDrop()
	return nil
}

// onSession acts on a session that ended or was archived: unless it can come
// back, what it was given in a turn that had not ended waits again, and its own
// subscription ends.
func (m *Module) onSession(ch facts.Change) {
	if ch.New == nil {
		m.sessionEnded(ch.Key)
	}
	if ch.New == nil || ch.Old == nil {
		m.ask.Look()
	}
}

// sessionEnded forgets what is kept in memory of the session.
func (m *Module) sessionEnded(session string) {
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
	m.lookForGone()
}

// lookForGone ends what is kept for the sessions that do not come back: archived,
// of a removed folder, or ended longer ago than Claude Code resumes a session. The
// messages that such a session was given in a turn that had not ended are unread
// again, unclaimed; its own items are dropped. A restart of a service ends its
// sessions and resumes them, so it looks again when the next one is past that
// time. That a session of another account than the one in use ended counts for
// nothing by the time alone. Without a module that keeps the sessions nothing is
// judged.
func (m *Module) lookForGone() {
	m.goneAt.Stop()
	m.goneAt = nil
	now := m.c.Now()
	var next time.Time
	broken := 0
	err := m.c.Tx(func(tx *store.Tx) error {
		subs, err := tables.Subscribers(tx)
		if err != nil {
			return err
		}
		given, err := tables.InTurn(tx)
		if err != nil || len(subs)+len(given) == 0 {
			return err
		}
		sessions, err := core.Sessions(m.c, tx)
		if err != nil {
			return err
		}
		gone := func(id string) bool {
			i := slices.IndexFunc(sessions, func(s core.SessionRecord) bool { return s.ID == id })
			switch {
			case i < 0 || sessions[i].Gone:
				return true
			case sessions[i].Active || !m.c.Facts().OfAccountInUse(sessions[i].Organization):
				return false
			}
			until := sessions[i].Ended.Add(coredecl.ResumeWindow)
			if until.After(now) && (next.IsZero() || until.Before(next)) {
				next = until
			}
			return !until.After(now)
		}
		for _, id := range subs {
			if gone(id) {
				if err := tables.SetOwnItems(tx, id, nil); err != nil {
					return err
				}
			}
		}
		for _, g := range given {
			if !gone(g.Session) {
				continue
			}
			if err := m.breakOff(tx, g, now); err != nil {
				return err
			}
			broken++
		}
		return nil
	})
	if err != nil {
		if !errors.Is(err, core.ErrNoReader) {
			m.c.Log().WarnErr("inbox.gone", logx.Code(err, "db_write"), "what is kept for sessions that are gone could not be ended")
		}
		return
	}
	if broken > 0 {
		m.c.Log().Info("inbox.gone", "messages of sessions that are gone wait again", "messages", broken)
		m.armExpiry()
	}
	if !next.IsZero() {
		m.goneAt = m.c.At(next, core.Act, "sessions_gone", m.lookForGone)
	}
}

// breakOff has a message wait again whose session is gone before the turn ended
// in which it was given it. One that the user marked or handed over since, or that
// was answered, stays as it is.
func (m *Module) breakOff(tx *store.Tx, g tables.Given, now time.Time) error {
	if err := tables.Settle(tx, g.Session, g.At, g.ID); err != nil {
		return err
	}
	r, err := get(tx, g.ID)
	if errors.Is(err, errNoMessage) || err == nil && (r.State != StateRead || r.Session != g.Session || r.Answered) {
		return nil
	}
	if err != nil {
		return err
	}
	if f := r.Target.Folder; f != "" && f != core.EntryFolder && !m.c.Settings().HasFolder(f) {
		r.TargetRemoved = true
	}
	r.brokenOff(now, "its session was gone before its turn ended")
	return m.saveStatus(tx, r)
}

// armExpiry sets the timer of the next end of validity.
func (m *Module) armExpiry() {
	m.expiry.Stop()
	m.expiry = nil
	var next time.Time
	var ok bool
	if err := m.c.Tx(func(tx *store.Tx) (err error) { next, ok, err = tables.NextExpiry(tx, StateUnread); return }); err != nil || !ok {
		return
	}
	m.expiry = m.c.At(next, core.Act, "expire", m.expire)
}

// expire marks the unread messages whose validity passed expired.
func (m *Module) expire() {
	m.expiry = nil
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		list, err := query(tx, "h.state = ? AND m.expires_at IS NOT NULL AND m.expires_at <= ?", StateUnread, tables.MS(now))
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
// the pass of the sweep that sent the notification; unread ones of any age stay.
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
// sessions target removed (they stay, to be handed over, marked read or
// deleted), drops its sessions' own items, and opens rules_disabled for each
// rule that names it.
func (m *Module) onFolderRemoved(data any) {
	fr, ok := data.(core.FolderRemoved)
	if !ok || fr.Short == "" {
		return
	}
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		list, err := query(tx, "h.state = ? AND m.target_folder = ?", StateUnread, fr.Short)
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
	m.lookForGone()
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
	n := 0
	_ = m.c.Tx(func(tx *store.Tx) error {
		list, err := query(tx, "h.state = ? AND m.target_folder = ?", StateUnread, folder)
		n = len(m.ofAccount(list))
		return err
	})
	rules := m.rulesNaming(folder)
	var out []string
	switch kind {
	case core.ImpactDisable:
		if n > 0 {
			out = append(out, fmt.Sprintf("%d unread inbox %s in the inbox until it is enabled.", n, plural(n, "message for it waits", "messages for it wait")))
		}
	case core.ImpactRemove:
		if n > 0 {
			out = append(out, fmt.Sprintf("%d unread inbox %s in the inbox, marked target removed.", n, plural(n, "message for it stays", "messages for it stay")))
		}
		for _, r := range rules {
			out = append(out, fmt.Sprintf("The inbox's %s names it and is skipped from then on (rules_disabled).", r))
		}
	}
	return out
}

// statusPart gives the host fields of the inbox: messages unread for too long or that
// no session gets by itself, those an extension could not take, those a session has
// for too long in a turn that has not ended, and whether the entry sees senders only.
func (m *Module) statusPart(b *statusdoc.Builder) {
	set := m.c.Settings()
	b.Host("entry_sender_only", keySenderOnly.Get(set), "host.toml")
	now := b.Now()
	var list []record
	var given []tables.Given
	if err := m.c.Tx(func(tx *store.Tx) (err error) {
		w, args := tables.InStates(StateFailed, StateUnread)
		if list, err = query(tx, w, args...); err != nil {
			return err
		}
		list = m.ofAccount(list)
		given, err = tables.InTurn(tx)
		return err
	}); err != nil {
		b.UnknownHost("unread_messages", "the inbox")
		b.UnknownHost("long_claimed_messages", "the inbox")
		return
	}
	unreadAfter, claimAfter := keyUnreadWarn.Get(set), keyClaimWarn.Get(set)
	unread, claimed := 0, 0
	per := map[string]any{}
	for _, r := range list {
		if r.State == StateFailed || r.Unclaimed != nil || now.Sub(r.UnreadSince) >= unreadAfter {
			unread++
			t := form.ToText(r.Message)
			n, _ := per[t].(int)
			per[t] = n + 1
		}
	}
	for _, g := range given {
		if now.Sub(g.At) >= claimAfter && m.c.Facts().OfAccountInUse(g.Organization) {
			claimed++
		}
	}
	b.Host("unread_messages", map[string]any{"count": unread, "per_target": per}, "the inbox")
	b.Host("long_claimed_messages", claimed, "the inbox")
}
