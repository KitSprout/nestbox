package plan

import (
	"nestbox/internal/inbox/items"
)

// First is the session of the folder that is to be open first after its service starts, by
// its address: what waits for it needs a line, which only an open session takes. Of
// several it is the one with the longest waiting message, else the first that an item, or
// a notice, names. "" where there is none: a session is not opened for a message that
// waits for the user.
func (p *Planner) First(folder string) string {
	can := func(address string) bool {
		s := p.sessions[address]
		return s != nil && s.Folder == folder && s.AtStop && !s.Opened && !s.Archived && !p.other(s.Account) &&
			!(s.Awaited && p.gone(address)) // it was named at the last start and did not open
	}
	line := func(way string) bool { w, _ := items.WayOf(way); return w.Turn }
	for _, m := range p.msgs {
		if d, waits := p.decisions[m.ID]; waits && line(d.way) && can(d.Session) && (d.Unclaimed == "" || d.Unclaimed == Waiting || d.Unclaimed == SessionGone) {
			return d.Session
		}
	}
	lists := []List{p.in.Default}
	if own, ok := p.in.Lists[folder]; ok {
		lists = []List{own, p.in.Default}
	}
	for _, l := range lists {
		for _, it := range l.Items {
			if line(it.Way) && can(it.Session.Address) {
				return it.Session.Address
			}
		}
	}
	for _, n := range []Notice{p.in.Notices.Inbox, p.in.Notices.Events} {
		if (n.Automatic || n.Scheduled) && can(n.ShowIn) {
			return n.ShowIn
		}
	}
	return ""
}
