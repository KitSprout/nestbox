// Package inbox is the feature module of the host's inbox: one inbox per
// host, on disk, that every message enters first through one write path
// (source, target, sending scope, rate and size, de-duplication, capacity).
// A message waits there until a session is given it, by a query or a
// claim, or the user marks it; it is brought into a session only as an item of a
// delivery list says, never as an interruption.
//
// The module keeps the messages (inbox_messages), their status and history
// beside them (inbox_history), in inbox_progress how far what was begun with each is (a
// hand-over to an extension, a question to the user, what a session was given in a turn
// that has not ended), since when each item stands in its list (inbox_items), and what
// was told, or not taken (inbox_told). Untargeted
// messages are given a folder by the rules of config/rules.toml. Refused content is handed to the module that keeps
// it, through the core.
package inbox

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"nestbox/internal/claudeway/asking"
	"nestbox/internal/claudeway/waiters"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/listdesk"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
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
	// talks are the turns of the sessions, by the hooks' signals; in memory only.
	talks map[string]*talk
	// noticeIn is where a notice can be shown at the end of a turn; any goroutine reads it.
	noticeIn atomic.Pointer[notice.Places]
	lists    *listdesk.Desk // the delivery lists, what may stand in them and what a change does
	// rulesWarned are the rules (by folder and line) already announced as
	// naming a folder that is not listed.
	rulesWarned map[string]bool
	// timer has a plan made anew at the next time that one said. from is when the first
	// line may be written: what the user said while no warden ran is read by then. again
	// is when something that failed is tried again. planning: a plan is being stored,
	// and stale that something changed by it; reading: the sessions' records are read.
	timer                    *core.Timer
	from, again              time.Time
	planning, stale, reading bool
	opening                  opening
	// called are the open sessions that called each extension's tools, by
	// the extension's name; in memory only.
	called map[string][]string

	// host is Claude Code as a line reaches it, waiters the hooks that wait to wake their
	// sessions, and parentOf, where set, the process above another.
	host     asking.Host
	waiters  *waiters.List
	parentOf func(pid int) int

	// hand gives the messages for extensions to their programs, with runner.
	hand *handover.Service
	// talking are the extensions that are there and have messages.
	talking map[string]bool
	runner  handover.Runner

	drop string // the test build's folder of messages to write
}

// WithRunner replaces what hands an item to an extension's program.
func WithRunner(r handover.Runner) Option { return func(m *Module) { m.runner = r } }

// WithHost replaces how a session is found idle and given a line.
func WithHost(h asking.Host) Option { return func(m *Module) { m.host = h } }

// WithParents replaces how the process above a hook that waits is found.
func WithParents(parentOf func(pid int) int) Option { return func(m *Module) { m.parentOf = parentOf } }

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

// Start registers the handlers, contributors and subscribers, and makes the first
// plan.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.sent, m.talks = map[string][]time.Time{}, map[string]*talk{}
	m.host = m.host.Of(c.Layout().ConfigDir)
	m.waiters = waiters.New(c, m.parentOf, m.look)
	retry, _ := m.host.Waits()
	m.from, m.again, m.reading, m.opening = c.Now().Add(retry), time.Time{}, false, opening{again: map[string]time.Time{}}
	m.lists = listdesk.New(listdesk.Options{C: c, Read: func(tx *store.Tx, suppose func(*plan.Input)) (*view, error) { return m.readWith(tx, nil, suppose) },
		Handling: func(extension string) string {
			how, _ := m.handling(Message{Source: Source{Type: SourceExtension, ID: extension}}, "")
			return how
		}})
	c.Handle(OpList, m.listOp)
	c.Handle(OpRead, m.readOp)
	c.Handle(OpMark, m.markOp)
	c.Handle(OpClaim, m.claimOp)
	c.Handle(OpReassign, m.reassignOp)
	c.Handle(OpSubscribe, func(call *core.Call) { m.subscribeOp(call, true) })
	c.Handle(OpUnsubscribe, func(call *core.Call) { m.subscribeOp(call, false) })
	c.Handle(OpDelivered, m.delivered)
	c.Handle(notice.Op, m.noticeOp)
	c.Handle(lists.OpPage, m.lists.Page)
	c.Handle(OpAPISend, m.apiSend)
	m.called = map[string][]string{}
	c.On(core.OnNotify(installed.NotifyCalled, core.Act, m.onExtensionCalled))
	messaging.Start(c, inboxSide{m})
	extapi.Start(c, apiSide{m})
	c.Changes().Register(change.Kind{Name: KindDelete, Plan: m.planDelete, Apply: m.applyDelete, Outcome: deletedOutcome})
	c.On(core.OnSignal(eventTurnStart, core.Act, m.onPrompt))
	c.On(core.OnSignal(eventAnswer, core.Act, m.onAnswer))
	c.On(core.OnSignal(decl.HookSessionStart, core.Act, func(s core.Signal) { m.waiters.Begins(s.Session) }))
	for _, ev := range []string{decl.HookPreToolUse, decl.HookNotification} {
		c.On(core.OnSignal(ev, core.Act, m.onBox))
	}
	for _, ev := range []string{decl.HookStop, decl.HookStopFailure, decl.HookInterrupt} {
		c.On(core.OnSignal(ev, core.Act, m.onTurnEnd))
	}
	c.Contribute(core.TextPart(m.textPart))
	c.Contribute(core.PromptReader(func(session string) bool {
		t := m.talks[session]
		return t != nil && !t.away && !t.at.IsZero()
	}))
	c.Contribute(core.StatusPart(m.statusPart))
	c.Contribute(core.ImpactPart(m.impact))
	c.Contribute(core.SettingPart(m.lists.Says))
	c.Contribute(core.SettingCheck(m.lists.Refused))
	c.Contribute(core.ListKeeper(m.lists.Keeper()))
	c.Contribute(core.DeliveryReader(func(folder string) records.Delivery {
		d := records.Delivery{Items: lists.Effective(c.Settings(), folder)}
		d.Turns, d.NewOnly = lists.Turns(c.Settings(), folder, parties.Hosts(m.c))
		if notice.Turns(c.Settings(), folder, parties.Hosts(c)) {
			d.Turns, d.NewOnly = true, false
		}
		_, d.Below = notice.In(c.Settings(), folder)
		d.Below = d.Below || lists.BringsIn(c.Settings(), folder, parties.Hosts(m.c))
		return d
	}))
	c.Contribute(core.FirstChooser(m.first))
	keepNotices := func() {
		m.noticeIn.Store(notice.PlacesOf(c, func(folder string) bool { return lists.BringsIn(c.Settings(), folder, parties.Hosts(c)) }))
	}
	c.Contribute(core.TurnTeller(func(folder string, opened bool) bool { return m.noticeIn.Load().At(folder, opened) }))
	c.On(core.OnFact(facts.FactSession, core.Act, m.onSession))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, m.onFolderRemoved))
	for _, name := range []string{core.NotifySessionArchived, core.NotifyTurnEnded, core.NotifyUsageLimit, core.NotifyFirstNamed} {
		c.On(core.OnNotify(name, core.Act, func(any) { m.look() }))
	}
	c.On(core.OnNotify(core.NotifySessionGone, core.Act, m.onSessionGone))
	c.On(core.OnFact(facts.FactAccount, core.Act, func(facts.Change) { m.look() }))
	c.On(core.OnFact(facts.FactEnabled, core.Act, func(facts.Change) { m.look() }))
	c.On(core.OnService(facts.FactStartedUnder, decl.HoldsSessions, core.Act, func(facts.Change) { m.look() }))
	c.Contribute(core.NextSettings(func(next *settings.Set, keys []string) (string, error) {
		k, _ := parties.Nameable(c)
		return notice.Next(next, keys, k)
	}))
	c.On(core.OnNotify(core.NotifyEventOpened, core.Act, func(any) {
		if notice.Of(c.Settings(), plan.NoticeEvents, nil).Automatic {
			m.look()
		}
	}))
	c.On(core.OnNotify(jobs.Notify, core.Act, func(any) { m.look() })) // a notice waits for their end
	c.On(core.OnNotify(core.NotifyEventsListed, core.Act, m.onEventsListed))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) {
		m.checkRules()
		m.lists.Keep()
		keepNotices()
		m.look()
	}))
	m.checkRules()
	m.lists.Keep()
	keepNotices()
	m.startHandover(c)
	m.look()
	m.startDrop()
	return nil
}

// onSession has a plan made anew when a session opens or ends, and forgets what is kept
// in memory of one that ended.
func (m *Module) onSession(ch facts.Change) {
	if ch.New == nil {
		delete(m.talks, ch.Key)
		m.waiters.Forget(ch.Key)
		for ext, list := range m.called {
			m.called[ext] = slices.DeleteFunc(list, func(s string) bool { return s == ch.Key })
		}
	}
	if ch.New == nil || ch.Old == nil {
		m.look()
	}
}

// sweep deletes the messages that ended before inbox.finished_retention, in
// the pass of the sweep that sent the notification; unread ones of any age stay.
func (m *Module) sweep(data any) {
	s, ok := data.(core.Sweep)
	if !ok {
		return
	}
	defer m.settleFailures()
	defer notice.Forget(m.c) // once those past their retention are gone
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
// deleted), and opens rules_disabled for each
// rule that names it.
func (m *Module) onFolderRemoved(data any) {
	fr, ok := data.(core.FolderRemoved)
	if !ok || fr.Short == "" {
		return
	}
	now := m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error {
		list, err := stored.Query(tx, "h.state = ? AND m.target_folder = ?", StateUnread, fr.Short)
		if err != nil {
			return err
		}
		for _, r := range list {
			r.TargetRemoved = true
			r.Step(Step{At: now, What: stepRemoved, Note: "folder " + fr.Short + " was removed"})
			if err := m.saveStatus(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.folder_removed", logx.Code(err, "db_write"), "messages of a removed folder could not be marked")
	}
	m.checkRules()
	m.look()
}

// checkRules opens rules_disabled for each rule that names a folder that is
// not listed, whether it was removed or never added. A rule is announced
// once while it stays as it is, and again if it was fixed and broken again
// (also after an acknowledgement, see whole).
func (m *Module) checkRules() {
	listed := append([]string{core.EntryFolder}, m.c.Settings().Folders()...)
	now := map[string]bool{}
	for _, r := range parties.Rules(m.c.Settings()) {
		key := r.Folder + ":" + r.Line
		if r.Folder == "" || slices.Contains(listed, r.Folder) {
			continue
		}
		now[key] = true
		if !m.rulesWarned[key] {
			m.c.Emit(codeRulesDisabled, events.Occurrence{Key: key,
				Fields: map[string]string{"folder": r.Folder, "rule": r.Line}})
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
	for _, r := range parties.Rules(m.c.Settings()) {
		if r.Folder == folder {
			out = append(out, r.Line)
		}
	}
	return out
}

// impact says what disabling or removing a folder does to the inbox.
func (m *Module) impact(folder string, kind core.ImpactKind) []string {
	n := 0
	_ = m.c.Tx(func(tx *store.Tx) error {
		list, err := stored.Query(tx, "h.state = ? AND m.target_folder = ?", StateUnread, folder)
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

// statusPart gives the host fields of the inbox: how many messages nobody has and how
// many failed, by the same reading as the list, with what the full status adds, and
// whether the entry sees senders only.
func (m *Module) statusPart(b *statusdoc.Builder) {
	b.Host("inbox.entry_sender_only", keySenderOnly.Get(m.c.Settings()), "host.toml")
	var list []stored.Record
	var v *view
	if err := m.c.Tx(func(tx *store.Tx) (err error) {
		w, args := tables.InStates(StateFailed, StateUnread)
		if list, err = stored.Query(tx, w, args...); err != nil {
			return err
		}
		list = m.ofAccount(list)
		var decided map[string]plan.Decision
		if decided, v, err = m.decisions(tx); err != nil {
			return err
		}
		for i, r := range list {
			list[i] = v.Shown(r, decided[r.ID])
		}
		return nil
	}); err != nil {
		for _, name := range []string{"unclaimed", "failed", "unread", "unclaimed_by_reason", "unread_per_target", "items_without_session", "new_sessions"} {
			b.UnreadHost("inbox."+name, "the inbox", b.Now())
		}
		return
	}
	unread, unclaimed, failed := 0, 0, 0
	reasons, targets := map[string]int{}, map[string]int{}
	for _, r := range list {
		if r.State == StateFailed {
			failed++
			continue
		}
		unread++
		targets[form.ToText(r.Message)]++
		if r.Unclaimed != nil {
			unclaimed++
			reasons[r.Unclaimed.Reason]++
		}
	}
	working, waiting := v.NewSessions()
	b.Host("inbox", map[string]any{"unclaimed": unclaimed, "failed": failed, "unread": unread, "unclaimed_by_reason": reasons,
		"unread_per_target": targets, "items_without_session": v.ItemsWithoutSession(), "new_sessions": map[string]any{"working": working, "waiting": waiting}}, "the inbox")
}
