// Package reading is one reading of the inbox and of the sessions, from which a plan is made,
// and what an answer says of a message by that plan.
package reading

import (
	"fmt"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/reach"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// Options are what a reading goes by beside what is stored.
type Options struct {
	C core.Core
	// Retry is how soon what waits for a session is looked at again, Lost how long a
	// question that was lost waits until it is asked anew (plan.Waits).
	Retry, Lost time.Duration
	// WaitingAfter is after how long a message that waits counts as one that nobody has.
	WaitingAfter time.Duration
	// SenderOnly: the entry is told only from whom a message is.
	SenderOnly bool
	// Handing hands the messages for extensions over, and knows how each goes.
	Handing *handover.Service
	// NewSessions is how many new sessions work on their messages at a time, NotBefore, by
	// folder, when one can be tried there again.
	NewSessions int
	NotBefore   map[string]time.Time
	// Heard is since when the hooks that ran while no warden did are read (plan.Input).
	Heard time.Time
	// Talk is what the hooks told of a session's turn.
	Talk func(session string) sessions.Talk
}

// settle is how long after a sign of a session its state in the tool's own record can lag
// behind: until then it is looked at often.
//
//nestbox:fixed record_look
const settle = 10 * time.Second

// LostRetry is how long after a question that was lost it is asked again, at the soonest.
//
//nestbox:fixed line_retry
const LostRetry = time.Hour

// View is one reading of the inbox and of the sessions, for one plan.
type View struct {
	c core.Core
	*plan.Planner
	In       plan.Input
	Messages map[string]stored.Record
	ids      map[string]string // the sessions' ids by their addresses without the host
	Rows     []tables.Row
	Again    time.Time // when a session is past the time in which it is taken up again
	notices  map[string]notice.Setting
	events   map[string]events.Event // the open ones that need the user, where their notice is on
}

// ID is the id of the session at an address, as the tables keep it.
func (v *View) ID(address string) string {
	if id := v.ids[address]; id != "" {
		return id
	}
	return address
}

// Session is the id of the session at an address, "" for one that is not known.
func (v *View) Session(address string) string { return v.ids[address] }

// Address is the address of the session of the id, without the host; "" for none.
func (v *View) Address(session string) string {
	for a, id := range v.ids {
		if id == session {
			return a
		}
	}
	return ""
}

// Read makes the reading. open are the tools' own records of the sessions, nil while nobody
// read them. suppose puts in other lists than those in force; it is always given.
func Read(o Options, tx *store.Tx, open []reach.State, suppose func(*plan.Input)) (*View, error) {
	now := o.C.Now()
	w, err := parties.Look(o.C, tx)
	if err != nil {
		return nil, err
	}
	v := &View{c: o.C, Messages: map[string]stored.Record{}, ids: map[string]string{}}
	v.In = plan.Input{Now: now, Zone: time.Local, Account: o.C.Facts().Account(),
		Waits:   plan.Waits{Ack: coredecl.DeliveryAckWait, Retry: o.Retry, Lost: o.Lost, Limit: LostRetry, PassOver: reach.PassOver, Settle: settle, Resume: coredecl.ResumeWindow},
		Folders: map[string]plan.Folder{}, WaitingAfter: o.WaitingAfter,
		Handing: o.Handing.Handing()}
	v.In.NewSessions, v.In.Heard = o.NewSessions, o.Heard
	for _, a := range core.Opened(o.C).BeingOpened() {
		v.In.Opening = append(v.In.Opening, parties.WithoutHost(a))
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
	if v.Rows, err = tables.Rows(tx); err != nil {
		return nil, err
	}
	if err = v.known(tx); err != nil {
		return nil, err
	}
	if v.In.Tried, err = tables.Tried(tx); err != nil {
		return nil, err
	}
	for i, t := range v.In.Tried {
		v.In.Tried[i].Session = addressOf(t.Session)
	}
	list, err := stored.Query(tx, "h.state = ? OR m.id IN (SELECT msg_id FROM inbox_progress)", form.StateUnread)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		v.Messages[r.ID] = r
		p := messageOf(r, addressOf, func(id string) bool { return own[id] })
		if p.Extension != "" {
			if p.Way, v.In.Handing.Room[p.Extension], err = o.Handing.Way(tx, r, p.Extension, w.Hosts); err != nil {
				return nil, err
			}
		}
		v.In.Messages = append(v.In.Messages, p)
	}
	for _, r := range v.Rows {
		if r.Kind == plan.KindQuestion && r.Stage == stageAnswered {
			continue // of an earlier version; what came of it stands with the message
		}
		row := plan.Row{Message: r.Message, Session: addressOf(r.Receiver), Kind: r.Kind, Stage: plan.Stage(r.Stage), At: r.At, Next: r.Next, OneLine: r.OneLine, New: r.New, Unseen: r.Unseen, PutOff: r.PutOff}
		if row.Kind == plan.KindQuestion && r.Stage == "" {
			row.Stage = plan.Sent
		}
		v.In.Rows = append(v.In.Rows, row)
	}
	since, err := tables.Items(tx)
	if err != nil {
		return nil, err
	}
	known := parties.Known(o.C, w)
	h := lists.Host{Set: o.C.Settings(), Known: known, Since: func(list, item string) time.Time { return since[tables.ItemKey{List: list, Item: item}] }}
	v.In.Lists, v.In.Default = h.All()
	suppose(&v.In)
	for _, f := range w.Folders {
		enabled, told := o.C.Facts().Enabled(f)
		v.In.Folders[f] = plan.Folder{OtherAccount: o.C.Facts().OtherAccount(ipc.Folder(f)), Disabled: told && !enabled, Closed: core.WayOf(o.C, f).Closed(f), NotBefore: o.NotBefore[f],
			SenderOnly: f == core.EntryFolder && o.SenderOnly}
	}
	if v.notices, v.In.Notices, v.events, err = notice.Read(o.C, tx, w.Hosts, addressOf); err != nil {
		return nil, err
	}
	v.In.Jobs = len(core.Jobs(o.C)) > 0
	if v.Again, err = sessions.Read(o.C, tx, &v.In, w, open, o.Talk); err != nil {
		return nil, err
	}
	v.Planner = plan.New(v.In)
	return v, nil
}

// stageAnswered is a question that an earlier version kept after its answer.
const stageAnswered = "answered"

// messageOf is a message as the plan looks at it; opened says of a session's id whether
// nestbox opened it.
func messageOf(r stored.Record, addressOf func(string) string, opened func(string) bool) plan.Message {
	p := plan.Message{ID: r.ID, Arrived: r.UnreadSince, Account: r.Organization, Read: r.State != form.StateUnread, Answered: r.Answered,
		LineGiven: len(r.Notices) > 0}
	p.Reply, p.Labels, p.Folder, p.Group = r.Kind == items.KindReply, r.Labels, r.Target.Folder, r.Group
	switch r.Source.Type {
	case parties.SourceSession:
		p.From = items.Sender{Folder: r.Source.Folder, Session: parties.WithoutHost(r.Source.Address)}
	case parties.SourceFolder:
		p.From = items.Sender{Folder: r.Source.Folder}
	case parties.SourceExtension:
		p.From = items.Sender{Extension: r.Source.ID}
	case parties.SourcePerson:
		p.From = items.Sender{Extension: r.Via, Target: r.Source.Address}
	}
	switch {
	case r.Target.Type == parties.TargetSession:
		p.Session, p.Opened = parties.WithoutHost(r.Target.Address), opened(r.Target.Session)
	case r.State == form.StateUnread && opened(r.Session): // it was opened for this one, which waits for its text
		p.Session, p.Opened = addressOf(r.Session), true
	}
	p.Extension, _ = Receiver(r)
	if r.ExpiresAt != nil {
		p.Expires = *r.ExpiresAt
	}
	if u := r.Unclaimed; u != nil {
		p.Unclaimed = plan.Unclaimed{Reason: plan.Reason(u.Reason), Session: addressOf(u.Session), Since: u.Since}
	}
	return p
}

// NextOf is the step that a plan has for a message, as an answer gives it.
func NextOf(d plan.Decision, ok bool) *extform.Next {
	if !ok || d.Next == nil {
		return nil
	}
	n := &extform.Next{What: string(d.Next.Action)}
	if !d.Next.At.IsZero() {
		at := d.Next.At.UTC()
		n.At = &at
	}
	return n
}

// Shown adds to a message what a plan says of it, for an answer: the session it is for,
// where an item names one, and why nobody has it.
func (v *View) Shown(r stored.Record, d plan.Decision) stored.Record {
	if r.State == form.StateUnread && d.Next != nil && d.Session != "" && (d.Next.Action != plan.NewSession || v.ids[d.Session] != "") {
		r.Target.Session = v.ID(d.Session)
	}
	if r.State != form.StateUnread || d.Next == nil && d.Unclaimed == "" {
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
			u.Since = u.Since.Add(v.In.WaitingAfter)
		case plan.SessionGone:
			for _, s := range v.In.Sessions {
				if s.Address == d.Session && s.Stopped.After(u.Since) {
					u.Since = s.Stopped
				}
			}
		}
		if d.Session != "" {
			u.Session = v.ID(d.Session)
		}
		r.Unclaimed = &u
	}
	return r
}

// Rests is why the extension that the message waits for cannot be given it now; "" for one
// that can, and for a message to somebody else.
func (v *View) Rests(r stored.Record) string {
	x := core.Extensions(v.c)
	name, is := Receiver(r)
	if x == nil || r.State != form.StateUnread || !is {
		return ""
	}
	if why := x.Unusable(name); why != "" {
		return fmt.Sprintf("%s cannot be used now: %s.", name, strings.TrimSuffix(why, "."))
	}
	return ""
}

// Why says more of a message's step than the word for it does; "" for nothing.
func (v *View) Why(r stored.Record, d plan.Decision, ok bool) string {
	if why := v.Rests(r); why != "" {
		return why
	}
	if r.State == form.StateFailed {
		return messaging.FailedText(r.FailedNote())
	}
	switch {
	case !ok || d.Next == nil && d.Unclaimed != plan.NeedsSession:
		return ""
	case d.Next != nil && len(d.Next.Behind) > 0:
		return fmt.Sprintf(able.Behind, strings.Join(d.Next.Behind, ", "))
	case d.Next != nil && d.Next.Why == plan.WhyVain && d.Next.Action == plan.NextTurn:
		return able.Ended
	case d.Next != nil && d.Next.Why == plan.WhyVain && d.Session != "":
		return able.Says(v.c, d.Folder(), d.Next.Why) + ". It also comes in with your next message in its session"
	case d.Next != nil && d.Next.Why != plan.WhyHeld:
		return able.Says(v.c, d.Folder(), d.Next.Why)
	}
	list, there := v.In.Lists[d.List]
	if !there {
		list = v.In.Default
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

// GivenTo is the session that is just being given the message; "" for none.
func (v *View) GivenTo(id string) string {
	for _, r := range v.Rows {
		if r.Message == id && r.Kind == plan.KindDelivery && r.Stage == string(plan.Handed) {
			return r.Receiver
		}
	}
	return ""
}

// Belongs says whether the message is the session's: the one that is certain for it,
// or that it was with.
func (v *View) Belongs(r stored.Record, d plan.Decision, session string) bool {
	switch {
	case session == "":
		return false
	case r.State != form.StateUnread:
		return r.Session == session
	case r.Unclaimed != nil:
		return r.Unclaimed.Session == session
	case r.Target.Type == parties.TargetSession:
		return r.Target.Session == session
	}
	return d.Session != "" && v.ID(d.Session) == session
}

// AnswerTo is the step of an answer to the message, from the one that it is for to the
// one that wrote it; nil where it would wait until somebody takes it.
func (v *View) AnswerTo(r stored.Record) *extform.Next {
	x := plan.Message{ID: "answer", Account: r.Organization}
	x.Reply, x.Folder = true, r.Source.Folder
	if r.Source.Type == parties.SourceSession {
		x.Session = parties.WithoutHost(r.Source.Address)
	}
	switch r.Target.Type {
	case parties.TargetSession:
		x.From = items.Sender{Folder: r.Target.Folder, Session: parties.WithoutHost(r.Target.Address)}
	case parties.TargetExtension:
		name, _ := extform.Named(r.Target.Address)
		x.From = items.Sender{Extension: name}
	case parties.TargetPerson:
		person, _, _ := strings.Cut(r.Target.Address, "/") // the answer names the person alone
		x.From = items.Sender{Extension: r.Target.Via, Target: person}
	default:
		x.From = items.Sender{Folder: r.Target.Folder}
	}
	d := v.Next(x)
	if n := NextOf(d, true); n != nil && n.What != extform.NextManual {
		return n
	}
	return nil
}

// Source is what a notice is made of.
func (v *View) Source() notice.Source {
	return notice.Source{Settings: v.notices, Events: v.events, Message: func(id string) form.Message { return v.Messages[id].Message }}
}

// Receiver is the extension a message is handed to; false for one that is
// handed to none.
func Receiver(r stored.Record) (string, bool) {
	switch r.Target.Type {
	case parties.TargetExtension:
		return extform.Named(r.Target.Address)
	case parties.TargetPerson:
		return r.Target.Via, r.Target.Via != ""
	}
	return "", false
}

// known puts the ids of the sessions that lines opened into the rows and the messages, once
// they are known.
func (v *View) known(tx *store.Tx) error {
	for i, r := range v.Rows {
		id := v.ids[r.Receiver]
		if !r.New || id == "" {
			continue
		}
		if err := tables.SessionKnown(tx, r.Message, r.Receiver, id); err != nil {
			return err
		}
		v.Rows[i].Receiver = id
	}
	return nil
}
