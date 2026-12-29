package inbox

// What comes into the sessions. The package plan decides all of it, from one reading of
// what is stored and of the sessions; here that reading is made, what a plan found to
// have ended is stored, and what it wants done is done: a line written, a question
// asked, an item handed to its extension. Every trigger ends in look, which plans anew,
// so that nothing is decided twice and a restart of the warden comes to the same plan.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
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

// What a session last did not do, as the table of what was told keeps it.
const (
	toldLine = "line" // it did not take the line
	toldBox  = "box"  // it took the line and showed no question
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
	if id, own := question.ID(prompt); own {
		t.own, t.id, t.answered = plan.KindQuestion, id, false
	} else if id, own := question.Delivery(prompt); own {
		t.own, t.id = plan.KindDelivery, id
	} else if id, own := question.Notice(prompt); own {
		t.own, t.id = plan.KindNotice, id
	}
	if t.own != "" && !m.isFirst(s.Session) {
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

// isFirst says whether the turn that begins is the first one of a session that nestbox
// opened. Its line came with the command that opened it, and shows nothing of whether a
// session takes one.
func (m *Module) isFirst(session string) (is bool) {
	_ = m.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(m.c, tx)
		is = slices.ContainsFunc(all, func(s records.SessionRecord) bool {
			return s.ID == session && s.Kind == opened.Kind && len(s.Turns) <= 1
		})
		return err
	})
	return is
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
				version = m.versionOf(s)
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

// versionOf is the Claude Code version that a session runs: its service's, or its own where
// nestbox opened it.
func (m *Module) versionOf(s records.SessionRecord) string {
	if s.Kind == opened.Kind && s.Claude != "" {
		return s.Claude
	}
	return m.c.Facts().ClaudeVersion(ipc.Folder(s.Folder))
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

// view is one reading of the inbox and of the sessions, for one plan.
type view struct {
	*plan.Planner
	in       plan.Input
	messages map[string]stored.Record
	ids      map[string]string // the sessions' ids by their addresses without the host
	rows     []tables.Row
	next     time.Time // when a session is past the time in which it is taken up again
	notices  map[string]notice.Setting
	events   map[string]events.Event // the open ones that need the user, where their notice is on
}

// id is the id of the session at an address, as the tables keep it.
func (v *view) id(address string) string {
	if id := v.ids[address]; id != "" {
		return id
	}
	return address
}

// read makes the reading. open are Claude Code's own records of the sessions, nil while
// nobody read them.
func (m *Module) read(tx *store.Tx, open map[string]claudetext.OpenSession) (*view, error) {
	return m.readWith(tx, open, func(*plan.Input) {})
}

// readWith is read with other lists than those in force, which suppose puts in.
func (m *Module) readWith(tx *store.Tx, open map[string]claudetext.OpenSession, suppose func(*plan.Input)) (*view, error) {
	now := m.c.Now()
	w, err := parties.Look(m.c, tx)
	if err != nil {
		return nil, err
	}
	v := &view{messages: map[string]stored.Record{}, ids: map[string]string{}}
	retry, lost := m.host.Waits()
	v.in = plan.Input{Now: now, Zone: time.Local, Account: m.c.Facts().Account(),
		Waits:   plan.Waits{Ack: coredecl.DeliveryAckWait, Retry: retry, Lost: lost, PassOver: asking.PassOver, Resume: coredecl.ResumeWindow},
		Folders: map[string]plan.Folder{}, WaitingAfter: keyUnreadWarn.Get(m.c.Settings()),
		Handing: plan.Handing{Running: m.hand.Running(), Parallel: handover.Parallel}}
	if n := keyNewSessions.Get(m.c.Settings()); n.Off {
		v.in.NewSessions = math.MaxInt
	} else {
		v.in.NewSessions = n.V
	}
	v.in.Heard = m.from
	for _, a := range core.Opened(m.c).BeingOpened() {
		v.in.Opening = append(v.in.Opening, parties.WithoutHost(a))
	}
	addresses, own := map[string]string{}, map[string]bool{}
	for _, s := range w.Sessions {
		if s.Address != "" {
			own[s.ID] = s.Kind == opened.Kind
			addresses[s.ID] = parties.WithoutHost(s.Address)
			v.ids[parties.WithoutHost(s.Address)] = s.ID
		}
	}
	addressOf := func(id string) string {
		if a := addresses[id]; a != "" {
			return a
		}
		return id
	}
	if v.rows, err = tables.Rows(tx); err != nil {
		return nil, err
	}
	if err = v.known(tx, v.ids); err != nil {
		return nil, err
	}
	list, err := stored.Query(tx, "h.state = ? OR m.id IN (SELECT msg_id FROM inbox_progress)", StateUnread)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		v.messages[r.ID] = r
		v.in.Messages = append(v.in.Messages, messageOf(r, addressOf, func(id string) bool { return own[id] }))
	}
	for _, r := range v.rows {
		if r.Kind == plan.KindQuestion && r.Stage == stageAnswered {
			continue // of an earlier version; what came of it stands with the message
		}
		row := plan.Row{Message: r.Message, Session: addressOf(r.Receiver), Kind: r.Kind, Stage: plan.Stage(r.Stage), At: r.At, Next: r.Next, OneLine: r.OneLine, New: r.New}
		if row.Kind == plan.KindQuestion && r.Stage == "" {
			row.Stage = plan.Sent
		}
		v.in.Rows = append(v.in.Rows, row)
	}
	since, err := tables.Items(tx)
	if err != nil {
		return nil, err
	}
	known := parties.Known(m.c, w)
	h := lists.Host{Set: m.c.Settings(), Known: known, Since: func(list, item string) time.Time { return since[tables.ItemKey{List: list, Item: item}] }}
	v.in.Lists, v.in.Default = h.All()
	suppose(&v.in)
	for _, f := range w.Folders {
		enabled, told := m.c.Facts().Enabled(f)
		v.in.Folders[f] = plan.Folder{OtherAccount: m.c.Facts().OtherAccount(ipc.Folder(f)), Disabled: told && !enabled, NotBefore: m.opening.again[f],
			SenderOnly: f == core.EntryFolder && keySenderOnly.Get(m.c.Settings())}
	}
	if v.notices, v.in.Notices, v.events, err = notice.Read(m.c, tx, w.Hosts, addressOf); err != nil {
		return nil, err
	}
	v.in.Jobs = len(core.Jobs(m.c)) > 0
	if err := m.readSessions(tx, v, w, open); err != nil {
		return nil, err
	}
	v.Planner = plan.New(v.in)
	return v, nil
}

// stageAnswered is a question that an earlier version kept after its answer.
const stageAnswered = "answered"

// messageOf is a message as the plan looks at it; opened says of a session's id whether
// nestbox opened it.
func messageOf(r stored.Record, addressOf func(string) string, opened func(string) bool) plan.Message {
	p := plan.Message{ID: r.ID, Arrived: r.UnreadSince, Account: r.Organization, Read: r.State != StateUnread, Answered: r.Answered,
		LineGiven: len(r.Notices) > 0}
	p.Reply, p.Labels, p.Folder, p.Group = r.Kind == KindReply, r.Labels, r.Target.Folder, r.Group
	switch r.Source.Type {
	case SourceSession:
		p.From = items.Sender{Folder: r.Source.Folder, Session: parties.WithoutHost(r.Source.Address)}
	case SourceFolder:
		p.From = items.Sender{Folder: r.Source.Folder}
	case SourceExtension:
		p.From = items.Sender{Extension: r.Source.ID}
	case SourcePerson:
		p.From = items.Sender{Extension: r.Via, Target: r.Source.Address}
	}
	switch {
	case r.Target.Type == TargetSession:
		p.Session, p.Opened = parties.WithoutHost(r.Target.Address), opened(r.Target.Session)
	case r.State == StateUnread && opened(r.Session): // it was opened for this one, which waits for its text
		p.Session, p.Opened = addressOf(r.Session), true
	}
	p.Extension, _ = receiver(r)
	if r.ExpiresAt != nil {
		p.Expires = *r.ExpiresAt
	}
	if u := r.Unclaimed; u != nil {
		p.Unclaimed = plan.Unclaimed{Reason: plan.Reason(u.Reason), Session: addressOf(u.Session), Since: u.Since}
	}
	return p
}

// readSessions adds the sessions. What only a line to one needs is read for those that
// a message, an item or something begun can be about.
func (m *Module) readSessions(tx *store.Tx, v *view, w parties.World, open map[string]claudetext.OpenSession) error {
	if open != nil {
		v.in.Records = plan.RecordsRead
	}
	wanted, folders := map[string]bool{v.in.Notices.Inbox.ShowIn: true, v.in.Notices.Events.ShowIn: true}, map[string]bool{}
	for _, x := range v.in.Messages {
		wanted[x.Session] = true
	}
	for _, r := range v.in.Rows {
		wanted[r.Session] = true
	}
	for _, l := range append(slices.Collect(mapValues(v.in.Lists)), v.in.Default) {
		for _, it := range l.Items {
			wanted[it.Session.Address] = true
		}
	}
	delete(wanted, "")
	noLine, err := tables.Told(tx, toldLine)
	if err != nil {
		return err
	}
	noBox, err := tables.Told(tx, toldBox)
	if err != nil {
		return err
	}
	for _, s := range w.Sessions {
		folders[s.Folder] = folders[s.Folder] || wanted[parties.WithoutHost(s.Address)] || s.Kind == opened.Kind && s.Active
	}
	talks := map[string]records.Talk{}
	for f, is := range folders {
		if !is {
			continue
		}
		list, err := records.Talks(m.c, tx, f)
		if err != nil && !errors.Is(err, records.ErrNoReader) {
			return err
		}
		for _, t := range list {
			talks[t.ID] = t
		}
	}
	takes := map[lineTo]bool{} // read from files, once for a plan
	var met map[string]plan.Limit
	first := map[string]records.Named{}
	named := func(folder string) records.Named {
		n, known := first[folder]
		if !known {
			n = records.NamedFirst(m.c, folder)
			first[folder] = n
		}
		return n
	}
	v.in.Limit, met = able.Limits(records.UsageLimitOf(m.c, tx), w.Sessions, m.c.Facts().OfAccountInUse)
	v.in.Versions = map[string]plan.Version{}
	for _, s := range w.Sessions {
		address := parties.WithoutHost(s.Address)
		if address == "" {
			continue // opened by hand
		}
		p := plan.Session{Address: address, Folder: s.Folder, Account: s.Organization, Open: s.Active, Archived: s.Gone, Stopped: s.Ended, Limit: met[s.ID], AtStop: s.OpenAtStop,
			Opened: s.Kind == opened.Kind}
		p.AwaitedUntil, p.Awaited = named(s.Folder)[s.ID]
		if n := len(s.Turns); n > 0 {
			p.Turn, p.Before = s.Turns[n-1], s.Turns[:n-1]
		}
		if !s.Active && !s.Gone && !s.Ended.IsZero() {
			until := s.Ended.Add(coredecl.ResumeWindow)
			p.Ended = !until.After(v.in.Now)
			if wanted[address] && !p.Ended && (v.next.IsZero() || until.Before(v.next)) {
				v.next = until
			}
		}
		if t := m.talks[s.ID]; t != nil {
			p.Spoke, p.Looked, p.LookedAtEvents = t.spoke, t.notices.Looked, t.notices.LookedAtEvents
		}
		if t := talks[s.ID]; p.Opened {
			began := ms(p.Turn.Began)
			p.OfUser = ms(t.Said).Equal(began) || ms(p.Spoke).Equal(began)
		}
		if wanted[address] || p.Opened && p.Open {
			t := talks[s.ID]
			p.Version, p.Signalled, p.Waits = m.versionOf(s), t.Signalled, t.Waits
			v.in.Versions[p.Version] = plan.Version{Line: able.Of(m.c, p.Version, able.Line), Question: able.Of(m.c, p.Version, able.Question)}
			p.NoRecord = able.Of(m.c, p.Version, able.Record).No
			p.LineLost, p.BoxLost = noLine[s.ID], noBox[s.ID]
			if run, ok := m.c.Servers().State(s.Folder); ok && !p.Opened { // which no start of the service touches
				p.ServiceStarted = run.Start
			}
			mode := t.Mode
			if mode == "" {
				mode = records.StartMode(m.c, s.Folder)
			}
			k := lineTo{s.Folder, 0, mode}
			if p.Opened {
				k.own = seqOf(address)
			}
			if _, known := takes[k]; !known {
				takes[k] = records.TakesLine(m.c, k.folder, k.own, k.mode)
			}
			p.Takes, p.DontAsk = takes[k], mode == modeDontAsk
			if s.Active {
				o := open[s.LocalID]
				p.Socket, p.Status = o.Socket, plan.Status(o.Status)
			}
		}
		v.in.Sessions = append(v.in.Sessions, p)
	}
	return nil
}

// lineTo is what says whether a session takes a line: its folder and mode, and the number
// of one that nestbox opened, which has settings of its own.
type lineTo struct {
	folder string
	own    int
	mode   string
}

// seqOf is the number in a session's address.
func seqOf(address string) int {
	n, _ := strconv.Atoi(address[strings.LastIndex(address, "/")+1:])
	return n
}

// first is the session that is to be open first after the folder's service starts.
func (m *Module) first(folder string) (session string) {
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			session = v.ids[v.First(folder)]
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.first", logx.Code(err, "db_read"), "which session is to be open first could not be read", "folder", folder)
	}
	return session
}

// modeDontAsk is the permission mode in which Claude Code denies a question.
const modeDontAsk = "dontAsk"

func mapValues[K comparable, V any](in map[K]V) func(func(V) bool) {
	return func(yield func(V) bool) {
		for _, v := range in {
			if !yield(v) {
				return
			}
		}
	}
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
	if m.from.After(now) {
		return
	}
	if p.NeedRecords && !m.reading && !m.again.After(now) {
		m.readRecords()
	}
	if len(p.Openings) > 0 && !m.opening.asked {
		m.openNew()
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
		p, next = v.Plan(), v.next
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
			if len(m.plan(open).Lines) == 0 {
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

// writeLine writes a line to its session. Its rows are stored first, so that a restart in between writes
// none twice, and taken back when the line cannot be written.
func (m *Module) writeLine(l plan.Line) {
	at, session, version := ms(m.c.Now()), "", ""
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := parties.Look(m.c, tx)
		if err != nil {
			return err
		}
		for _, s := range v.Sessions {
			if s.Address != "" && parties.WithoutHost(s.Address) == l.Session {
				session, version = s.ID, m.versionOf(s)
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
				err = tables.SetRow(tx, tables.Row{Message: id, Receiver: session, Kind: l.Kind, Stage: string(plan.Sent), At: at})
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
	if !able.Try(m.c, version, l.Kind) {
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
		return struct{}{}, m.host.Write(ctx, socket, text, l.Kind == plan.KindDelivery)
	}, func(_ struct{}, err error) {
		if err == nil {
			m.c.Log().Info("inbox.line", "a session was given a line of nestbox's", "session", session, "kind", string(l.Kind), "messages", len(l.What))
			m.look() // when to look whether it was taken
			return
		}
		m.c.Log().Info("inbox.line", "a line could not be written to a session; it is tried again", "session", session, "kind", string(l.Kind), "reason", err.Error())
		m.unwritten(l, session, at)
		retry, _ := m.host.Waits()
		m.again = m.c.Now().Add(retry)
		m.timer.Stop()
		m.timer = m.c.At(m.again, core.Act, "inbox.plan", m.look)
	})
}

// unwritten drops the rows of a line that was not written.
func (m *Module) unwritten(l plan.Line, session string, at time.Time) {
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		for _, r := range rows {
			if err == nil && r.Kind == l.Kind && r.Receiver == session && r.Stage == string(plan.Sent) && r.At.Equal(at) {
				err = tables.DropRows(tx, l.Kind, session, r.Message)
			}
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
		session := v.id(c.Session)
		drop := func(kind plan.Kind) error { return tables.DropRows(tx, kind, session, c.Messages...) }
		var err error
		switch c.Outcome {
		case plan.HasExpired:
			err = m.each(tx, c.Messages, func(r *stored.Record) bool {
				if r.State != StateUnread {
					return false
				}
				r.SetState(StateExpired, "nestbox", v.in.Now, "its validity passed")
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
			if err = drop(c.Kind); err == nil {
				err = tables.SetTold(tx, toldLine, session, c.At)
			}
			if folder, _, _ := strings.Cut(c.Session, "/"); c.Ran {
				tx.AfterCommit(func() { m.sees(session, folder, able.Line, false) })
			}
		case plan.NoBox:
			if err = drop(plan.KindQuestion); err == nil {
				err = tables.SetTold(tx, toldBox, session, c.At)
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

// nextOf is the step that a plan has for a message, as an answer gives it.
func nextOf(d plan.Decision, ok bool) *extension.Next {
	if !ok || d.Next == nil {
		return nil
	}
	n := &extension.Next{What: string(d.Next.Action)}
	if !d.Next.At.IsZero() {
		at := d.Next.At.UTC()
		n.At = &at
	}
	return n
}

// decisions are what a plan says of the messages as they are stored now.
func (m *Module) decisions(tx *store.Tx) (map[string]plan.Decision, *view, error) {
	v, err := m.read(tx, nil)
	if err != nil {
		return nil, nil, err
	}
	return v.Plan().Decisions, v, nil
}

// shown adds to a message what a plan says of it, for an answer: the session it is for,
// where an item names one, and why nobody has it.
func (v *view) shown(r stored.Record, d plan.Decision) stored.Record {
	if r.State == StateUnread && d.Next != nil && d.Session != "" && (d.Next.Action != plan.NewSession || v.ids[d.Session] != "") {
		r.Target.Session = v.id(d.Session)
	}
	if r.State != StateUnread || d.Next == nil && d.Unclaimed == "" {
		return r
	}
	// What the plan finds goes before what was stored, as a session that was archived since.
	switch {
	case d.Unclaimed == "":
		r.Unclaimed = nil
	case r.Unclaimed == nil || r.Unclaimed.Reason != string(d.Unclaimed):
		u := form.Unclaimed{Reason: string(d.Unclaimed), Since: r.UnreadSince}
		switch d.Unclaimed {
		case plan.Waiting:
			u.Since = u.Since.Add(v.in.WaitingAfter)
		case plan.SessionGone:
			for _, s := range v.in.Sessions {
				if s.Address == d.Session && s.Stopped.After(u.Since) {
					u.Since = s.Stopped
				}
			}
		}
		if d.Session != "" {
			u.Session = v.id(d.Session)
		}
		r.Unclaimed = &u
	}
	return r
}

// why says more of a message's step than the word for it does; "" for nothing.
func (v *view) why(d plan.Decision, ok bool) string {
	switch {
	case !ok || d.Next == nil && d.Unclaimed != plan.NeedsSession:
		return ""
	case d.Next != nil && len(d.Next.Behind) > 0:
		return fmt.Sprintf(able.Behind, strings.Join(d.Next.Behind, ", "))
	case d.Next != nil && d.Next.Why != plan.WhyHeld:
		return able.Whys[d.Next.Why]
	}
	list, there := v.in.Lists[d.List]
	if !there {
		list = v.in.Default
	}
	if d.Item < 0 || d.Item >= len(list.Items) || list.Items[d.Item].Held == "" {
		return ""
	}
	of := "of defaults.deliver"
	if d.List != "" {
		of = "of the delivery list of " + d.List
	}
	return fmt.Sprintf("item %d %s keeps it: %s", d.Item+1, of, list.Items[d.Item].Held)
}

// givenTo is the session that is just being given the message; "" for none.
func (v *view) givenTo(id string) string {
	for _, r := range v.rows {
		if r.Message == id && r.Kind == plan.KindDelivery && r.Stage == string(plan.Handed) {
			return r.Receiver
		}
	}
	return ""
}

// belongs says whether the message is the session's: the one that is certain for it,
// or that it was with.
func (v *view) belongs(r stored.Record, d plan.Decision, session string) bool {
	switch {
	case session == "":
		return false
	case r.State != StateUnread:
		return r.Session == session
	case r.Unclaimed != nil:
		return r.Unclaimed.Session == session
	case r.Target.Type == TargetSession:
		return r.Target.Session == session
	}
	return d.Session != "" && v.id(d.Session) == session
}

// answerTo is the step of an answer to the message, from the one that it is for to the
// one that wrote it; nil where it would wait until somebody takes it.
func (v *view) answerTo(r stored.Record) *extension.Next {
	x := plan.Message{ID: "answer", Account: r.Organization}
	x.Reply, x.Folder = true, r.Source.Folder
	if r.Source.Type == SourceSession {
		x.Session = parties.WithoutHost(r.Source.Address)
	}
	switch r.Target.Type {
	case TargetSession:
		x.From = items.Sender{Folder: r.Target.Folder, Session: parties.WithoutHost(r.Target.Address)}
	case TargetExtension:
		name, _ := extension.Named(r.Target.Address)
		x.From = items.Sender{Extension: name}
	case TargetPerson:
		person, _, _ := strings.Cut(r.Target.Address, "/") // the answer names the person alone
		x.From = items.Sender{Extension: r.Via, Target: person}
	default:
		x.From = items.Sender{Folder: r.Target.Folder}
	}
	d := v.Next(x)
	if n := nextOf(d, true); n != nil && n.What != extension.NextManual {
		return n
	}
	return nil
}

// answerOf is what a write is answered with.
func answerOf(id string, d plan.Decision, ok bool) WriteReply {
	out := WriteReply{ID: id, Delivery: DeliveryWaits, Next: nextOf(d, ok)}
	if ok && d.Next.ComesIn() {
		out.Delivery = DeliverySubscribed
	}
	return out
}

// keepLists has the inbox know since when each item stands in its list.
func (m *Module) keepLists() {
	set := m.c.Settings()
	keys := notice.Timings(set)
	for _, f := range append([]string{"", core.EntryFolder}, set.Folders()...) {
		list, own := lists.Own(set, f)
		if !own {
			continue
		}
		for _, it := range list {
			keys = append(keys, tables.ItemKey{List: f, Item: lists.Text(it)})
		}
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return tables.KeepItems(tx, m.c.Now(), keys) }); err != nil {
		m.c.Log().WarnErr("inbox.lists", logx.Code(err, "db_write"), "since when an item stands in its list could not be recorded")
	}
	was := m.lists
	m.lists = map[string][]any{}
	for _, f := range append([]string{"", core.EntryFolder}, set.Folders()...) {
		m.lists[f] = lists.Effective(set, f)
	}
	if was == nil {
		was = m.lists
	}
	for f := range m.lists { // what a list was before it was changed last
		if m.before == nil {
			m.before = map[string][]any{}
		}
		if !slices.EqualFunc(m.lists[f], was[f], func(a, b any) bool { return lists.Text(a) == lists.Text(b) }) || m.before[f] == nil {
			m.before[f] = was[f]
		}
	}
}

// settingRefused says why a delivery list cannot be set as now.
func (m *Module) settingRefused(key, folder, was, now string) error {
	list, is := lists.Of(key, folder)
	if !is && !notice.IsKey(key) {
		return nil
	}
	k, err := parties.Nameable(m.c)
	if err != nil {
		return err
	}
	if !is {
		return notice.Refused(key, now, k)
	}
	k.New = able.Opens(m.c)
	return lists.Refuse(list, was, now, k)
}

// settingSays tells of a delivery list that was changed what its text does not show.
func (m *Module) settingSays(key, folder string) string {
	list, is := lists.Of(key, folder)
	if !is {
		return notice.Says(m.c.Settings(), key, parties.Hosts(m.c))
	}
	return m.listSays(list, nil)
}

// listSays tells that of a list; isNew, where it is given, says which items a change put in
// that was told of already.
func (m *Module) listSays(list string, isNew func(item any) bool) string {
	c := lists.Changed{Quiet: notice.Off(m.c.Settings()), Data: m.isData, Carriers: m.carriers(), Waiting: map[int]lists.Waiting{}}
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err != nil {
			return err
		}
		c.Now, c.Host = v.in.Default.List, v.in.Default.List
		if own, has := v.in.Lists[list]; has {
			c.Now = own.List
		} else if list != "" {
			return nil // it follows the host's list again
		}
		c.Was = items.Read(list, m.before[list], nil)
		if isNew != nil {
			c.New = map[int]bool{}
			for i, it := range c.Now.Items {
				c.New[i] = isNew(it.Written)
			}
			c.Told = c.New
		}
		for id, d := range v.Plan().Decisions {
			if d.Item < 0 || d.List != c.Now.Folder || !d.Next.ComesIn() {
				continue
			}
			w := c.Waiting[d.Item]
			if at := v.messages[id].CreatedAt; w.Messages == 0 || at.Before(w.Oldest) {
				w.Oldest = at
			}
			w.Messages++
			c.Waiting[d.Item] = w
		}
		modes := map[string]string{}
		for _, it := range c.Now.Items {
			if f := cmp.Or(it.Session.Folder, c.Now.Folder); it.Session.New && f != "" {
				modes[f+"/new"] = records.StartMode(m.c, f)
			}
			if f := it.Session.Folder; it.Session.Address != "" {
				modes[it.Session.Address] = records.StartMode(m.c, f)
				list, err := records.Talks(m.c, tx, f)
				if err != nil && !errors.Is(err, records.ErrNoReader) {
					return err
				}
				for _, t := range list {
					if t.ID == v.id(it.Session.Address) && t.Mode != "" {
						modes[it.Session.Address] = t.Mode
					}
				}
			}
		}
		c.Mode = func(session string) string { return modes[session] }
		return nil
	})
	if err != nil || c.Mode == nil {
		return ""
	}
	return c.Says(time.Local)
}

// isData says whether a session takes the extension's messages as information alone.
func (m *Module) isData(name string) bool {
	how, _ := m.handling(Message{Source: Source{Type: SourceExtension, ID: name}}, "")
	return how == extension.HandlingData
}
