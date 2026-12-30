// Package sessions reads what a plan has to know of the sessions: whether each runs and
// what it does, which version and mode it has, whether it takes nestbox's line, and what it
// last did not do.
package sessions

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/able"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// What a session last did not do, as the table of what was told keeps it.
const (
	ToldLine = "line" // it did not take the line
	ToldBox  = "box"  // it took the line and showed no question
)

// Blank is, as the same table keeps it, that a session was opened for messages and was
// handed none so far; its receiver is the session's address without the host.
const Blank = "blank"

// Talk is what the hooks told of a session's turn: when the user last spoke there, and
// whether the inbox or the events were listed in it.
type Talk struct {
	Spoke                  time.Time
	Looked, LookedAtEvents bool
	// NotGiven, Again and Shut are of a line that could not be given (plan.Session).
	NotGiven, Again time.Time
	Shut            bool
}

// Read adds the sessions to what a plan goes by. What only a line to one needs is read for those that
// a message, an item or something begun can be about.
// open are Claude Code's own records of the sessions, nil while nobody read them, and talk
// is what is known of a session's turn by its hooks; hook says whether one of them waits in a
// session to wake it, or since when none does. next is when a session is past the
// time in which it is taken up again.
func Read(c core.Core, tx *store.Tx, in *plan.Input, w parties.World, open map[string]claudetext.OpenSession, talk func(id string) Talk, hook func(id string) (waits bool, since time.Time)) (next time.Time, err error) {
	if open != nil {
		in.Records = plan.RecordsRead
	}
	wanted, folders := map[string]bool{in.Notices.Inbox.ShowIn: true, in.Notices.Events.ShowIn: true}, map[string]bool{}
	for _, x := range in.Messages {
		wanted[x.Session], wanted[x.From.Session] = true, true // its sender's for the answer
	}
	for _, r := range in.Rows {
		wanted[r.Session] = true
	}
	for _, l := range append(slices.Collect(maps.Values(in.Lists)), in.Default) {
		for _, it := range l.Items {
			wanted[it.Session.Address] = true
		}
	}
	delete(wanted, "")
	noLine, err := tables.Told(tx, ToldLine)
	if err != nil {
		return next, err
	}
	noBox, err := tables.Told(tx, ToldBox)
	if err != nil {
		return next, err
	}
	blank, err := tables.Told(tx, Blank)
	if err != nil {
		return next, err
	}
	for _, s := range w.Sessions {
		folders[s.Folder] = folders[s.Folder] || wanted[parties.WithoutHost(s.Address)] || s.Kind == opened.Kind && s.Active
	}
	talks := map[string]records.Talk{}
	for f, is := range folders {
		if !is {
			continue
		}
		list, err := records.Talks(c, tx, f)
		if err != nil && !errors.Is(err, records.ErrNoReader) {
			return next, err
		}
		for _, t := range list {
			talks[t.ID] = t
		}
	}
	takes, closed := map[lineTo]bool{}, map[lineTo]bool{} // read from files, once for a plan
	var met map[string]plan.Limit
	first := map[string]records.Named{}
	named := func(folder string) records.Named {
		n, known := first[folder]
		if !known {
			n = records.NamedFirst(c, folder)
			first[folder] = n
		}
		return n
	}
	in.Limit, met = able.Limits(records.UsageLimitOf(c, tx), w.Sessions, c.Facts().OfAccountInUse)
	in.Versions = map[string]plan.Version{}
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
			p.Ended = !until.After(in.Now)
			if wanted[address] && !p.Ended && (next.IsZero() || until.Before(next)) {
				next = until
			}
		}
		said := talk(s.ID)
		p.Spoke, p.Looked, p.LookedAtEvents = said.Spoke, said.Looked, said.LookedAtEvents
		p.NotGiven, p.Again, p.Shut = said.NotGiven, said.Again, said.Shut
		if t := talks[s.ID]; p.Opened {
			_, none := blank[address]
			p.Blank = none && t.ID != "" && t.Said.IsZero() && p.Spoke.IsZero()
			began := ms(p.Turn.Began)
			p.OfUser = ms(t.Said).Equal(began) || ms(p.Spoke).Equal(began)
		}
		if wanted[address] || p.Opened && p.Open {
			t := talks[s.ID]
			p.Version, p.Signalled, p.Waits = Version(c, s), t.Signalled, t.Waits
			in.Versions[p.Version] = plan.Version{Line: able.Of(c, p.Version, able.Line), Wake: able.Of(c, p.Version, able.Wake), Question: able.Of(c, p.Version, able.Question)}
			p.NoRecord = able.Of(c, p.Version, able.Record).No
			p.LineLost, p.BoxLost = noLine[s.ID], noBox[s.ID]
			if run, ok := c.Servers().State(s.Folder); ok && !p.Opened { // which no start of the service touches
				p.ServiceStarted = run.Start
			}
			mode := t.Mode
			if mode == "" {
				mode = records.StartMode(c, s.Folder)
			}
			k := lineTo{s.Folder, 0, mode}
			if p.Opened {
				k.own = Number(address)
			}
			if _, known := takes[k]; !known {
				takes[k] = records.TakesLine(c, k.folder, k.own, k.mode)
				closed[k] = records.ClosedOutside(c, k.folder, k.own)
			}
			p.Takes, p.Closed, p.DontAsk = takes[k], closed[k], mode == modeDontAsk
			p.Hook, p.HookGone = hook(s.ID)
			if s.Active {
				o := open[s.LocalID]
				p.Socket, p.Status = o.Socket, plan.Status(o.Status)
			}
		}
		in.Sessions = append(in.Sessions, p)
	}
	return next, nil
}

// lineTo is what says whether a session takes a line: its folder and mode, and the number
// of one that nestbox opened, which has settings of its own.
type lineTo struct {
	folder string
	own    int
	mode   string
}

// Number is the number in a session's address.
func Number(address string) int {
	n, _ := strconv.Atoi(address[strings.LastIndex(address, "/")+1:])
	return n
}

// Version is the Claude Code version that a session runs: its service's, or its own where
// nestbox opened it.
func Version(c core.Core, s records.SessionRecord) string {
	if s.Kind == opened.Kind && s.Claude != "" {
		return s.Claude
	}
	return c.Facts().ClaudeVersion(ipc.Folder(s.Folder))
}

// ms is a time as the tables keep one, so that both compare.
func ms(t time.Time) time.Time { return t.Truncate(time.Millisecond) }

// modeDontAsk is the permission mode in which Claude Code denies a question.
const modeDontAsk = "dontAsk"
