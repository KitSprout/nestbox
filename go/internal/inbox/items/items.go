package items

import (
	"slices"

	"nestbox/internal/schedule"
)

// Item is one item of a delivery list as this version understands it.
type Item struct {
	// From, To, Kinds and Labels say which messages the item is for.
	From   Field[Sender]
	To     Field[Receiver]
	Kinds  Field[string]
	Labels Field[string]

	Way     string            // Manual where Held says why
	OneLine bool              // only the number and the senders are given
	Timing  schedule.Schedule // of a Scheduled one
	Session Session

	// Held says why the item keeps what it matches as Manual, though it was
	// written otherwise; "" where it does not.
	Held string
	// Away says that its session is one of an account that is not in use: the
	// item counts, and is shown with that.
	Away bool
	// Unknown are the values that match nothing, since this version does not
	// know them, each with its field: `kind "webhook"`.
	Unknown []string
	// Written is the item as it stands in the list, which is what goes back
	// there.
	Written any
}

// ReadOnly says that a menu shows the item without letting it be changed, but
// for its session: something in it is of another version, or written wrongly.
func (it Item) ReadOnly() bool { return it.Held != "" || it.Away || len(it.Unknown) > 0 }

// Field is a field of which any of several values matches. One that was not
// given matches everything; one that was given with no value this version knows
// matches nothing.
type Field[T comparable] struct {
	Given  bool
	Values []T
}

func (f Field[T]) matches(ok func(T) bool) bool { return !f.Given || slices.ContainsFunc(f.Values, ok) }

// nothing says that no message can match.
func (f Field[T]) nothing() bool { return f.Given && len(f.Values) == 0 }

// covers says that every value of g is taken by one of f.
func (f Field[T]) covers(g Field[T], takes func(mine, other T) bool) bool {
	if !f.Given {
		return true
	}
	return g.Given && !slices.ContainsFunc(g.Values, func(o T) bool {
		return !slices.ContainsFunc(f.Values, func(m T) bool { return takes(m, o) })
	})
}

// extensions are the names of those the field names.
func extensions(f Field[Sender]) []string {
	var out []string
	for _, s := range f.Values {
		if s.Extension != "" {
			out = append(out, s.Extension)
		}
	}
	return out
}

func same(a, b string) bool { return a == b }

// Sender is who wrote a message. In a message it says all that is known, in an
// item exactly one of its fields.
type Sender struct {
	Folder    string // the short name, of a session's message too
	Session   string // the address without the host: git/3
	Extension string // the name, also of one that brought the message in
	// Target is the address of an extension's target: person:kim. It is compared
	// as it is, so whoever takes a name in brings it into one form of Unicode.
	Target string
}

// takes says that the item's sender s is the message's m.
func (s Sender) takes(m Sender) bool {
	switch {
	case s.Session != "":
		return s.Session == m.Session
	case s.Folder != "":
		return s.Folder == m.Folder
	case s.Extension != "":
		return s.Extension == m.Extension
	}
	return s.Target != "" && s.Target == m.Target
}

// Receiver is whom a message was sent to: a group of an extension's, or with
// Group "" the user or one of this host's folders and sessions.
type Receiver struct{ Group string }

// The kinds of message an item can name.
const (
	KindMessage = "message"
	KindReply   = "reply"
)

// to is whom the item's messages can have been sent to. A group is an
// extension's, so what the sessions here send is never for one.
func (it Item) to() Field[Receiver] {
	if !it.From.Given || slices.ContainsFunc(it.From.Values, func(s Sender) bool { return s.Extension != "" || s.Target != "" }) {
		return it.To
	}
	if it.To.matches(func(r Receiver) bool { return r.Group == "" }) {
		return Field[Receiver]{Given: true, Values: []Receiver{{}}}
	}
	return Field[Receiver]{Given: true}
}

// Session is the session an item names.
type Session struct {
	Address string // without the host: git/3
	// New names a new session, in Folder, or with Folder "" in the message's
	// own folder.
	New    bool
	Folder string // of Address and of New
	// Wrong is what was written where it is no session's address.
	Wrong bool
}

// Named says that the item names a session.
func (s Session) Named() bool { return s != Session{} }

// Message is a message as the items look at it.
type Message struct {
	From   Sender
	Group  string // the group it was sent to
	Reply  bool
	Labels []string
	// Folder is the folder it is for, a session's too; "" for one that belongs
	// to none.
	Folder string
	// Session is the address without the host of the session that is certain for
	// it; "" where none is.
	Session string
	// Opened says that nestbox opened that session for messages.
	Opened bool
}

func (m Message) kind() string {
	if m.Reply {
		return KindReply
	}
	return KindMessage
}

// Matches says whether the item is for the message.
func (it Item) Matches(m Message) bool {
	return it.From.matches(func(s Sender) bool { return s.takes(m.From) }) &&
		it.To.matches(func(r Receiver) bool { return r.Group == m.Group }) &&
		it.Kinds.matches(func(k string) bool { return k == m.kind() }) &&
		it.Labels.matches(func(l string) bool { return slices.Contains(m.Labels, l) }) &&
		it.Session.matches(m)
}

// matches: an item that names a session is for that session's own messages and
// for those without a certain one that may come in there. A session's message
// to its own folder may not come back to it.
func (s Session) matches(m Message) bool {
	switch {
	case !s.Named():
		return true
	case s.Wrong:
		return m.Session == ""
	case m.Session != "":
		return m.Session == s.Address || s.New && m.Opened && (s.Folder == "" || s.Folder == folderOf(m.Session))
	case s.Address != "" && s.Address == m.From.Session:
		return false
	}
	return s.Folder == "" || m.Folder == "" || s.Folder == m.Folder
}

// List is a delivery list.
type List struct {
	// Folder is the folder, or the entry, whose own list it is; "" for the
	// host's default.
	Folder string
	Items  []Item
}

// Decides is the index of the item that decides for the message, the first that
// matches it; -1 where none does.
func (l List) Decides(m Message) int {
	return slices.IndexFunc(l.Items, func(it Item) bool { return it.Matches(m) })
}

// Nothing is the By of an item that no message can match.
const Nothing = -1

// Idle is an item that can never decide.
type Idle struct {
	Item int // its index
	By   int // the index of the earlier item that takes all it matches, or Nothing
}

// Idle are the items of the list that can never decide. An item whose messages
// several earlier ones take together is not among them. carriers gives the
// installed extensions that bring in messages of a target, none where that is
// not known; it can be nil.
func (l List) Idle(carriers func(target string) []string) []Idle {
	if carriers == nil {
		carriers = func(string) []string { return nil }
	}
	var out []Idle
	for i, it := range l.Items {
		if l.nothing(it) {
			out = append(out, Idle{i, Nothing})
			continue
		}
		if by := slices.IndexFunc(l.Items[:i], func(e Item) bool { return l.covers(e, it, carriers) }); by >= 0 {
			out = append(out, Idle{i, by})
		}
	}
	return out
}

func (l List) nothing(it Item) bool {
	return it.From.nothing() || it.to().nothing() || it.Kinds.nothing() || it.Labels.nothing() ||
		l.Folder != "" && it.Session.Folder != "" && it.Session.Folder != l.Folder
}

// covers says that e takes every message it matches.
func (l List) covers(e, it Item, carriers func(string) []string) bool {
	from := func(a, b Sender) bool {
		switch {
		case a == b:
			return true
		case a.Folder != "" && b.Session != "":
			return a.Folder == folderOf(b.Session)
		case a.Extension != "" && b.Target != "":
			by := carriers(b.Target)
			return len(by) > 0 && !slices.ContainsFunc(by, func(x string) bool { return !slices.Contains(extensions(e.From), x) })
		}
		return false
	}
	kinds := it.Kinds
	if !kinds.Given {
		kinds = Field[string]{Given: true, Values: []string{KindMessage, KindReply}}
	}
	return e.From.covers(it.From, from) &&
		e.To.covers(it.to(), func(a, b Receiver) bool { return a == b }) &&
		e.Kinds.covers(kinds, same) && e.Labels.covers(it.Labels, same) &&
		l.takes(e.Session, it.Session)
}

// takes says that what may come in by b may come in by a, as far as their
// sessions say.
func (l List) takes(a, b Session) bool {
	if !a.Named() || a == b {
		return true
	}
	if !a.New || !b.New && !b.Wrong {
		return false
	}
	return a.Folder == "" || a.Folder == l.Folder
}
