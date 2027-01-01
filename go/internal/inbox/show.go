package inbox

// What the user is shown of the messages that came into a session: each once, above the next
// text of the session's, or at the end of the turn where no text could show it. The session has
// been given them already; that they are shown changes nothing of them. What stands in such a
// text is package look's, and how it is put before the user is the way's.

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/look"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

const (
	// shownWidth is how wide a line of the head is.
	//
	//nestbox:fixed shown_width
	shownWidth = 40
	// shownLines is the most lines of a message's text.
	//
	//nestbox:fixed shown_lines
	shownLines = 20
	// shownChars is the most characters of it.
	//
	//nestbox:fixed shown_chars
	shownChars = 1000
	// shownMessages is how many messages stand above one text; a line names the rest.
	//
	//nestbox:fixed shown_messages
	shownMessages = 5
)

// shown is a message that the user is to be shown; bare of whose content the session was not
// told either.
type shown struct {
	id   string
	bare bool
}

// unshown are the messages that the session was given in the turn that runs and the user was
// not shown, in the order in which it was given them.
func (m *Module) unshown(tx *store.Tx, session string) (out []shown, err error) {
	bare := m.talkOf(session).bare // which stay so, also once the session read them whole
	rows, err := tables.Rows(tx)
	for _, r := range rows {
		if r.Receiver == session && r.Kind == plan.KindDelivery && !slices.Contains(bare, r.Message) && (r.Stage == string(plan.Kept) || r.Stage == string(plan.Given) && !r.Shown) {
			out = append(out, shown{r.Message, r.OneLine})
		}
	}
	for _, id := range bare {
		out = append(out, shown{id, true})
	}
	return out, err
}

// leaves keeps what no text of the turn that ends has shown, before the turn's rows go; one
// that did not end as usual shows nothing more.
func (m *Module) leaves(session string, usual bool) {
	t := m.talkOf(session)
	t.atEnd = nil
	if usual {
		_ = m.c.Tx(func(tx *store.Tx) (err error) { t.atEnd, err = m.unshown(tx, session); return err })
	}
	t.bare = nil
}

// show gives the texts that the user is shown now, and keeps which, until it is reported that
// they were written.
func (m *Module) show(session, id string, end bool) (texts []string, more string) {
	t := m.talkOf(session)
	var all []shown
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		if all = t.atEnd; !end {
			all, err = m.unshown(tx, session)
		}
		all = slices.DeleteFunc(slices.Clone(all), func(x shown) bool { // deleted since
			_, e := stored.Get(tx, x.id)
			return errors.Is(e, stored.ErrNoMessage)
		})
		_, titles := records.SessionNames(m.c, tx)
		for _, x := range all[:min(len(all), shownMessages)] {
			r, e := stored.Get(tx, x.id)
			if e != nil {
				return e
			}
			texts = append(texts, look.Whole(m.lookOf(tx, r.Message, titles[r.Source.ID]),
				look.Limits{Width: shownWidth, Lines: shownLines, Chars: shownChars, Bare: x.bare},
				func(id string) string {
					return "cut here. Ask Claude for all of it, or run nestbox inbox read " + id
				}))
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.show", logx.Code(err, "db_read"), "the messages that came in could not be read, so the user is not shown them now")
		return nil, ""
	}
	if len(all) == 0 {
		return nil, ""
	}
	if n := len(all) - shownMessages; n > 0 {
		more = "+" + strconv.Itoa(n) + " more: ask Claude to show " + plural(n, "it", "them") + ", or run nestbox inbox --all"
	}
	if t.shows == nil || len(t.shows) > 8 {
		t.shows = map[string][]shown{}
	}
	t.shows[id] = all
	return texts, more
}

// wereShown: the text of the id is before the user.
func (m *Module) wereShown(session, id string) {
	t := m.talks[session]
	if t == nil || len(t.shows[id]) == 0 {
		return
	}
	was := t.shows[id]
	delete(t.shows, id)
	gone := func(id string) bool { return slices.ContainsFunc(was, func(x shown) bool { return x.id == id }) }
	t.atEnd = slices.DeleteFunc(t.atEnd, func(x shown) bool { return gone(x.id) })
	t.bare = slices.DeleteFunc(t.bare, gone)
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		for _, r := range rows {
			switch {
			case err != nil || r.Receiver != session || r.Kind != plan.KindDelivery || !gone(r.Message):
			case r.Stage == string(plan.Kept):
				err = tables.DropRows(tx, r.Kind, session, r.Message) // it stood for that alone
			case r.Stage == string(plan.Given):
				r.Shown = true
				err = tables.SetRow(tx, r)
			}
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.show", logx.Code(err, "db_write"), "that the user was shown the messages could not be recorded; they are shown again")
	}
}

// lookOf is what a person is shown of a message; title is that of the session that wrote it.
func (m *Module) lookOf(tx *store.Tx, x Message, title string) look.Message {
	out := look.Message{ID: x.ID, Extension: x.Via, Name: title, Address: core.Address(m.c, form.FromText(x)), At: x.CreatedAt.In(time.Local),
		Group: x.Group, Title: x.Title, Labels: x.Labels, Text: x.Body}
	switch p := x.Person; x.Source.Type {
	case SourcePerson:
		if p != nil {
			out.Name = first(p.Title, &p.Name)
			out.Device = first(p.Device, p.Host)
		}
	case SourceExtension:
		out.Device, out.Extension, out.Name = m.c.Host(), x.Source.ID, ""
	default:
		out.Device = m.c.Host()
		if host, _, is := strings.Cut(x.Source.Address, "/"); is {
			out.Device = host
		}
	}
	if x.ReplyTo != "" {
		if r, err := stored.Get(tx, x.ReplyTo); err == nil {
			if out.Answers = r.Title; out.Answers == "" {
				out.Answers, out.AnswersWords = cutWords(r.Body), true
			}
		}
	}
	return out
}

// cutWords is as much of a text as its first words can need.
func cutWords(s string) string {
	r := []rune(s)
	return string(r[:min(len(r), 4*shownWidth)])
}

// first is the first text that is there.
func first(texts ...*string) string {
	for _, s := range texts {
		if s != nil && strings.TrimSpace(*s) != "" {
			return *s
		}
	}
	return ""
}
