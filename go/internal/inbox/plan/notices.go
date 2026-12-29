package plan

import (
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
	// of it is archived, gone or of another account.
	NeedsSession bool
	// SendersOnly says that no first words are shown.
	SendersOnly bool
}

// thing is what a notice can tell of.
type thing struct {
	id string
	at time.Time
	// since is when it came to be so: what was told before is told as new.
	since time.Time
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
				out = append(out, thing{e.ID, e.Opened, e.Opened})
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
	return s != nil && !p.other(s.Account) && !p.gone(n.ShowIn)
}

// ForNotice is what the notice shows at the end of a turn that the user began in
// the session, everything that it tells of as soon as one thing is due; nothing of it where it is not to be shown there.
func (p *Planner) ForNotice(name, session string) Telling {
	q := *p // a look at a session notes no time to look again
	n, s := q.notice(name), q.sessions[session]
	instead := (n.Automatic || n.Scheduled) && !q.tells(n)
	looked := s != nil && (name == NoticeInbox && s.Looked || name == NoticeEvents && s.LookedAtEvents)
	if s == nil || !n.Turn && !instead || looked || q.other(s.Account) || q.in.Folders[s.Folder].OtherAccount ||
		len(n.Folders) > 0 && !slices.Contains(n.Folders, s.Folder) {
		return Telling{}
	}
	out := Telling{NeedsSession: instead, SendersOnly: q.in.Folders[s.Folder].SenderOnly}
	told := q.told()
	due := false
	for _, t := range q.things(name) {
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

// notices plans the notices that take a turn of their own.
func (p *Planner) notices(line func(Line) bool) {
	told := p.told()
	for _, name := range []string{NoticeInbox, NoticeEvents} {
		n := p.notice(name)
		if !n.Automatic && !n.Scheduled {
			continue
		}
		tells := p.tells(n)
		if n.Scheduled {
			due, next := n.Timing.Due(n.Since, n.Done, p.in.Now, p.zone)
			p.look(next)
			if !due.IsZero() {
				var what []string
				for _, t := range p.things(name) {
					at, again := told.of(t, items.Scheduled, "")
					if !again || n.Repeat.again(p.occurrence(n.Timing, at), due, p.zone) {
						what = append(what, t.id)
					}
				}
				if !tells || len(what) == 0 {
					p.change(TimePassed, KindNotice, "", due, name)
				} else {
					line(Line{Kind: KindNotice, Session: n.ShowIn, What: what, Notice: name, For: due})
				}
			}
		}
		if n.Automatic && tells {
			var what []string
			for _, t := range p.things(name) {
				at, again := told.of(t, items.Automatic, "")
				if !again || n.Repeat.again(at, p.in.Now, p.zone) {
					what = append(what, t.id)
				} else if !n.Repeat.Once {
					p.look(n.Repeat.next(at, p.zone))
				}
			}
			if len(what) > 0 {
				line(Line{Kind: KindNotice, Session: n.ShowIn, What: what, Notice: name})
			}
		}
	}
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
