package items

import (
	"strconv"
	"strings"
	"time"

	"nestbox/internal/pattern"
	"nestbox/internal/schedule"
)

// plainName is a group's name that stands in a sentence as it is; any other is quoted, so
// that its words pass for nothing of nestbox's.
var plainName = pattern.Late(`^[\p{L}\p{M}\p{Nd}._-]+$`)

// Who is what the item matches, in words that stand inside a sentence:
// "messages from person:kim". whole names each sender by its whole address, as
// a text that is confirmed does; without it an extension and a target are named
// by their names alone.
func (it Item) Who(whole bool) string {
	if it.From.nothing() || it.To.nothing() || it.Kinds.nothing() || it.Labels.nothing() {
		return "no messages"
	}
	b := "messages"
	if it.Kinds.Given && len(it.Kinds.Values) == 1 {
		b = "replies"
		if it.Kinds.Values[0] == KindMessage {
			b = "messages, not replies,"
		}
	}
	b += " from " + words(it.From, "anyone", func(s Sender) string { return s.name(whole) })
	if it.To.Given {
		b += " sent to " + words(it.To, "", Receiver.words)
	}
	if it.Labels.Given {
		b += " with the label " + either(it.Labels, strconv.Quote)
	}
	return b
}

func (r Receiver) words() string {
	if r.Group == "" {
		return "me"
	}
	return "the group " + GroupText(r.Group)
}

// GroupText is a group's name in a text, quoted where it could be read as more than a name.
func GroupText(name string) string {
	if !plainName().MatchString(name) {
		return strconv.Quote(name)
	}
	return name
}

func (s Sender) name(whole bool) string {
	switch {
	case s.Session != "":
		return s.Session
	case s.Folder != "":
		return s.Folder
	case s.Extension != "" && whole:
		return "extension:" + s.Extension
	case s.Extension != "":
		return s.Extension
	case whole:
		return s.Target
	}
	_, name, _ := strings.Cut(s.Target, ":")
	return name
}

// words joins the values of a field, or says none where it was not given.
func words[T comparable](f Field[T], none string, word func(T) string) string {
	if !f.Given {
		return none
	}
	return join(f, word, " and ")
}

func either[T comparable](f Field[T], word func(T) string) string { return join(f, word, " or ") }

func join[T comparable](f Field[T], word func(T) string, last string) string {
	out := make([]string, 0, len(f.Values))
	for _, v := range f.Values {
		out = append(out, word(v))
	}
	return list(out, last)
}

func list(words []string, last string) string {
	n := len(words)
	if n < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:n-1], ", ") + last + words[n-1]
}

// Statement is the sentence the item is confirmed with. An item that keeps what
// it matches for a reason of its own (Held) says what Manual does.
func (it Item) Statement() string {
	way, _ := WayOf(it.Way)
	text := way.Statement
	if it.Session.New && way.New != "" {
		text = way.New
	}
	session, folder := it.Session.Address, it.Session.Folder
	if session == "" {
		session = "the session each is for"
	}
	if folder == "" {
		folder = "the folder each is for"
	}
	who := it.Who(true)
	text = strings.NewReplacer("{Who}", capital(who), "{who}", who, "{session}", session, "{folder}", folder, "{when}", When(it.Timing)).Replace(text)
	if it.Session.Address == "" {
		return capital(text)
	}
	return text
}

// Line is the item in one line of the menu: what it matches, its way, its time and its
// session.
func (it Item) Line() string { return it.Name() + it.Tail() }

// Name is what the item matches, as its line in the menu begins, and Tail the rest of it.
func (it Item) Name() string { return capital(it.Who(false)) }

func (it Item) Tail() string {
	way, _ := WayOf(it.Way)
	out := " · " + way.Label
	if it.Way == Scheduled {
		out += " · " + When(it.Timing)
	}
	switch s := it.Session; {
	case s.New && s.Folder != "":
		out += " · a new session in " + s.Folder
	case s.New:
		out += " · a new session"
	case s.Address != "":
		out += " · " + s.Address
	}
	return out
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// When is an item's time in words: "every day at 18:00", "every 30 minutes".
func When(s schedule.Schedule) string {
	if s.Every > 0 {
		return "every " + span(s.Every)
	}
	days := "day"
	if len(s.Days) > 0 {
		var names []string
		for _, d := range s.Days {
			names = append(names, d.String())
		}
		days = list(names, " and ")
	}
	var times []string
	for _, minute := range s.At {
		times = append(times, schedule.TimeText(minute))
	}
	return "every " + days + " at " + list(times, " and ")
}

// span is a duration as the end of "every": "hour", "6 hours", "90 minutes".
func span(d time.Duration) string {
	for _, u := range []struct {
		size time.Duration
		name string
	}{{day, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}} {
		switch n := d / u.size; {
		case d%u.size != 0:
		case n == 1:
			return u.name
		default:
			return strconv.Itoa(int(n)) + " " + u.name + "s"
		}
	}
	return d.String()
}
