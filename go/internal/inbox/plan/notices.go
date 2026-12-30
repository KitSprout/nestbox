package plan

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/inbox/items"
	"nestbox/internal/schedule"
)

// The names of the notices.
const (
	NoticeInbox  = "inbox"
	NoticeEvents = "events"
)

// Each notice's own repeat, where none is set: with the user's turns always,
// else after a day.
const repeatAlone = 24 * time.Hour

// Telling is what a notice shows at the end of a turn the user began.
type Telling struct {
	What []string // the messages, or the events, the newest first
	// First says that something of it is new to the session.
	First bool
	// NeedsSession says that it is shown here since the session that was to tell
	// of it is archived, gone or of another account, NeedsTiming since no time is set
	// for it.
	NeedsSession, NeedsTiming bool
	At                        time.Time // when it counts as told, as Own's
	// SendersOnly says that no first words are shown.
	SendersOnly bool
}

// WhicheverAccount reads the input as though the account in use were everything's own.
func WhicheverAccount(in Input) *Planner {
	in.Account, in.Folders = "", maps.Clone(in.Folders)
	for f, x := range in.Folders {
		x.OtherAccount = false
		in.Folders[f] = x
	}
	return New(in)
}

// thing is what a notice can tell of.
type thing struct {
	id string
	at time.Time
	// since is when it came to be so: what was told before is told as new.
	since time.Time
	// putOff is when the user put it off; zero for never.
	putOff time.Time
}

type toldKey struct{ what, way, session string }

func (p *Planner) notice(name string) Notice {
	if name == NoticeEvents {
		return p.in.Notices.Events
	}
	return p.in.Notices.Inbox
}

// things are what the notice tells of, the newest first.
func (p *Planner) things(name string) []thing {
	n := p.notice(name)
	var out []thing
	if name == NoticeEvents {
		for _, e := range p.in.Notices.Open {
			if !n.Codes.Given || slices.Contains(n.Codes.Values, e.Code) {
				out = append(out, thing{id: e.ID, at: e.Opened, since: e.Opened})
			}
		}
	} else {
		from := items.Item{From: n.From}
		for _, m := range p.msgs {
			why := p.decisions[m.ID].Unclaimed
			if m.Extension == "" && why != "" && from.Matches(m.Message) {
				t := thing{id: m.ID, at: m.Arrived, since: m.Arrived} // it arrives anew when it is marked unread
				if why == m.Unclaimed.Reason && m.Unclaimed.Since.After(t.since) {
					t.since = m.Unclaimed.Since
				}
				if m.Unclaimed.Reason == PutOff {
					t.putOff = m.Unclaimed.Since
				}
				out = append(out, t)
			}
		}
	}
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b thing) int { return b.at.Compare(a.at) })
	return out
}

// tellings are when each thing was last told.
type tellings map[toldKey]time.Time

// of says when the thing was told by the way, as it is now.
func (t tellings) of(x thing, way, session string) (at time.Time, told bool) {
	at, told = t[toldKey{x.id, way, session}]
	return at, told && !at.Before(x.since)
}

func (p *Planner) told() tellings {
	out := tellings{}
	for _, t := range p.in.Notices.Told {
		k := toldKey{t.What, t.Way, t.Session}
		if t.At.After(out[k]) {
			out[k] = t.At
		}
	}
	return out
}

// tells says that the session of the notice can tell of it.
func (p *Planner) tells(n Notice) bool {
	s := p.sessions[n.ShowIn]
	return s != nil && !p.other(s.Account) && !p.gone(n.ShowIn) && !p.in.Folders[s.Folder].OtherAccount
}

// ForNotice is what the notice shows at the end of a turn that the user began in
// the session, everything that it tells of as soon as one thing is due; nothing of it where it is not to be shown there.
func (p *Planner) ForNotice(name, session string) Telling {
	q := *p // a look at a session notes no time to look again
	n, s := q.notice(name), q.sessions[session]
	gone := (n.Automatic || n.Scheduled) && !q.tells(n)
	instead := gone || n.Untimed
	looked := s != nil && (name == NoticeInbox && s.Looked || name == NoticeEvents && s.LookedAtEvents)
	if s == nil || !n.Turn && !instead || looked || q.other(s.Account) || q.in.Folders[s.Folder].OtherAccount ||
		len(n.Folders) > 0 && !slices.Contains(n.Folders, s.Folder) {
		return Telling{}
	}
	out := Telling{NeedsSession: gone, NeedsTiming: n.Untimed, SendersOnly: q.in.Folders[s.Folder].SenderOnly}
	told := q.told()
	due := false
	things := q.things(name)
	out.At = q.tellAt(things)
	for _, t := range things {
		at, again := told.of(t, items.NextTurn, session)
		due = due || !again || !n.Repeat.Once && (n.Repeat.Every <= 0 || !at.Add(n.Repeat.Every).After(q.in.Now))
		out.First = out.First || !again
		out.What = append(out.What, t.id)
	}
	if !due {
		return Telling{}
	}
	return out // whole: what is new, or due again, brings the others back
}

// Own is what a notice tells in a turn of its own.
type Own struct {
	Notice string
	Ways   []string  // by which it is told now
	What   []string  // everything that it is about, the newest first
	For    time.Time // the time of Timing that it is told for; zero for none
	At     time.Time // when it counts as told
}

// leastRepeat is how soon the same is told again at the soonest by the way automatic: each
// time is a turn, and one must not follow another.
//
//nestbox:fixed notice_repeat_least
const leastRepeat = time.Hour

// tellAt is when the things count as told that are told now: not before they came to be,
// which a clock that was set back since would else have them do, and be told without end.
func (p *Planner) tellAt(things []thing) time.Time {
	at := p.in.Now
	for _, t := range things {
		if t.since.After(at) {
			at = t.since
		}
	}
	return at
}

// ForOwn is what the session tells now, in the turn that nestbox's line began there: also
// what came since the line was written.
func (p *Planner) ForOwn(session string) []Own {
	q := *p // a look at a session notes no time to look again
	var out []Own
	for _, name := range []string{NoticeInbox, NoticeEvents} {
		if o := q.own(name); q.notice(name).ShowIn == session && len(o.Ways) > 0 {
			out = append(out, o)
		}
	}
	return out
}

// own is what the notice is to tell in a turn of its own as things stand; no way where
// nothing is due. What is new, or due again, brings the others back.
func (p *Planner) own(name string) Own {
	n, out, told := p.notice(name), Own{Notice: name}, p.told()
	if !n.Automatic && !n.Scheduled || !p.tells(n) {
		return out
	}
	all := p.things(name)
	// The user, who put something off, knows of it: automatic leaves it out for a day.
	known := func(t thing) bool {
		end := Repeat{}.next(t.putOff, p.zone)
		if t.putOff.IsZero() || !end.After(p.in.Now) {
			return false
		}
		p.look(end)
		return true
	}
	fresh := slices.DeleteFunc(slices.Clone(all), known)
	// What was told just now is not new, whatever became of it since: the session that tells
	// may mark it unread or hand it on in that turn, and would so begin the next one.
	justTold := func(t thing) bool {
		at, before := told[toldKey{t.id, items.Automatic, ""}]
		_, asItIs := told.of(t, items.Automatic, "")
		end := at.Add(leastRepeat)
		if !before || asItIs || !end.After(p.in.Now) {
			return false
		}
		p.look(end)
		return true
	}
	due := func(things []thing, way string, again func(at time.Time) bool) bool {
		return slices.ContainsFunc(things, func(t thing) bool {
			at, before := told.of(t, way, "")
			return !before || again(at)
		})
	}
	if n.Automatic {
		r := n.Repeat
		if r.Always {
			r = Repeat{} // one turn would follow another
		}
		if r.Every > 0 {
			r.Every = max(r.Every, leastRepeat)
		}
		if due(slices.DeleteFunc(slices.Clone(fresh), justTold), items.Automatic, func(at time.Time) bool {
			if !r.Once {
				p.look(r.next(at, p.zone))
			}
			return r.again(at, p.in.Now, p.zone)
		}) {
			out.Ways = append(out.Ways, items.Automatic)
		}
	}
	if at := p.time(n); !at.IsZero() && due(all, items.Scheduled, func(last time.Time) bool { return n.Repeat.again(p.occurrence(n.Timing, last), at, p.zone) }) {
		out.Ways, out.For = append(out.Ways, items.Scheduled), at
	}
	things := all
	if out.For.IsZero() {
		things = fresh
	}
	for _, t := range things {
		out.What = append(out.What, t.id)
	}
	out.At = p.tellAt(things)
	return out
}

// time is the time of the notice's schedule that is to be told for now; zero for none. One
// that came while nobody could be told, such as while the host was off, has passed.
func (p *Planner) time(n Notice) time.Time {
	if !n.Scheduled || n.Untimed {
		return time.Time{}
	}
	due, next := n.Timing.Due(n.Since, n.Done, p.in.Now, p.zone)
	p.look(next)
	if !due.Equal(n.Waits) && p.in.Now.Sub(due) > schedule.OnTime {
		return time.Time{}
	}
	return due
}

// notices plans the notices that take a turn of their own.
func (p *Planner) notices(line func(Line) bool) {
	for _, name := range []string{NoticeInbox, NoticeEvents} {
		n, o := p.notice(name), p.own(name)
		if n.Scheduled && n.Done.After(p.in.Now.Add(time.Minute)) {
			p.change(TimePassed, KindNotice, "", p.in.Now, name) // from before the clock was set back
			continue
		}
		if len(o.Ways) > 0 && line(Line{Kind: KindNotice, Session: n.ShowIn, What: o.What, Notice: name, For: o.For}) || !n.Scheduled {
			if !o.For.IsZero() && !o.For.Equal(n.Waits) {
				p.change(TimeWaits, KindNotice, "", o.For, name) // until its text is given
			}
			continue
		}
		due, _ := n.Timing.Due(n.Since, n.Done, p.in.Now, p.zone)
		switch s := p.sessions[n.ShowIn]; {
		case due.IsZero():
		case o.For.IsZero(), !p.reached(s): // it has passed, or there is nothing to tell
			p.change(TimePassed, KindNotice, "", due, name)
		case p.plan.NeedRecords: // it is not known yet
		case !due.Equal(n.Waits):
			p.change(TimeWaits, KindNotice, "", due, name)
		}
	}
}

// reached says that the session takes the line of a notice once it is idle.
func (p *Planner) reached(s *Session) bool {
	limited, _ := p.limited(s.Limit)
	return !limited && s.Open && !p.in.Folders[s.Folder].Disabled && p.refusesNow(s, KindNotice) == "" &&
		(!p.lacks(s, KindNotice) || p.tries(p.in.Versions[s.Version].Line))
}

// occurrence is the time of the schedule for which something was told at t: a
// turn begins a little after its time, and what is told each day is told at the
// same time of the next.
func (p *Planner) occurrence(s schedule.Schedule, t time.Time) time.Time {
	if due, _ := s.Due(time.Time{}, time.Time{}, t, p.zone); !due.IsZero() {
		return due
	}
	return t
}

// again says that what was told at the time last is told once more at now.
func (r Repeat) again(last, now time.Time, zone *time.Location) bool {
	return !r.Once && (r.Always || !r.next(last, zone).After(now))
}

// next is when what was told at the time last is told once more. Whole days are
// those of the calendar.
func (r Repeat) next(last time.Time, zone *time.Location) time.Time {
	every := r.Every
	if every <= 0 {
		every = repeatAlone
	}
	return last.In(zone).AddDate(0, 0, int(every/(24*time.Hour))).Add(every % (24 * time.Hour))
}
