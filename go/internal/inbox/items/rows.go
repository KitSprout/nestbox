package items

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/schedule"
)

// Offer is what the rows of an item have to choose from beside what is declared here.
type Offer struct {
	Senders  []decl.ListChoice // by their addresses, as from has them
	Sessions []decl.ListChoice // that an item of the list may name, by their addresses
	New      []decl.ListChoice // the new ones, for the ways that open one
}

// The values that a row gives back where the field's own do not serve.
const (
	pickAny   = "any"
	pickGroup = "group"
	pickAt    = "at"
	pickOther = "other"
	pickNow   = "as it is" // what a row does not offer, kept until another is picked
)

// everies are the intervals that the row of the timing offers.
var everies = []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour}

// firstEvery is the timing of an item whose way has just come to need one.
const firstEvery = "30m"

// usage is what the choice of a way that acts by itself says.
const usage = " It acts without you: each turn uses usage and reads the session's whole context."

// Rows are the rows of the item's page, those of the fields its way does not take left
// out. One that is shown as it stands (ReadOnly) has its session alone.
func (it Item) Rows(o Offer) []decl.ListRow {
	if it.ReadOnly() {
		return []decl.ListRow{it.SessionRow(o)}
	}
	way, _ := WayOf(it.Way)
	rows := []decl.ListRow{it.fromRow(o), it.toRow(), it.kindRow(), it.labelRow(), it.WayRow()}
	for _, f := range way.Fields {
		switch {
		case f.Row == "":
		case f.Name == fieldTiming:
			rows = append(rows, it.TimingRow())
		case f.Name == fieldSession:
			rows = append(rows, it.SessionRow(o))
		case f.Name == fieldContent:
			rows = append(rows, it.contentRow())
		}
	}
	return rows
}

func (it Item) fromRow(o Offer) decl.ListRow {
	r := decl.ListRow{Field: fieldFrom, Label: "From", Value: "Anyone", Many: true, Choices: slices.Clone(o.Senders),
		About: "None ticked: anyone.",
		Typed: &decl.ListTyped{Label: "Another address", About: "A folder, a session such as git/3, extension:<name> or the address of an extension's target, such as person:<name>."}}
	for _, s := range it.From.Values {
		a := s.name(true)
		r.Chosen = append(r.Chosen, a)
		if !slices.ContainsFunc(r.Choices, func(c decl.ListChoice) bool { return c.Value == a }) {
			r.Choices = append(r.Choices, decl.ListChoice{Value: a, Label: a})
		}
	}
	if it.From.Given {
		r.Value = strings.Join(r.Chosen, ", ")
	}
	return r
}

func (it Item) toRow() decl.ListRow {
	r := decl.ListRow{Field: fieldTo, Label: "Sent to", About: "Me: messages for you, or for a folder or session of this host. A group is an extension's.",
		Choices: []decl.ListChoice{{Value: pickAny, Label: "Me or a group"}, {Value: toMe, Label: "Only me"},
			{Value: pickGroup, Label: "A group", Typed: &decl.ListTyped{Label: "Which group?", About: "Its name as the extension gives it."}}}}
	switch {
	case !it.To.Given:
		r.Pick(pickAny)
	case len(it.To.Values) == 1 && it.To.Values[0].Group == "":
		r.Pick(toMe)
	case len(it.To.Values) == 1:
		r.Choices[2].Typed.Text, r.Chosen, r.Value = it.To.Values[0].Group, []string{pickGroup}, "The group "+it.To.Values[0].Group
	default:
		r.AsIs(pickNow, capital(words(it.To, "", Receiver.words)))
	}
	return r
}

func (it Item) kindRow() decl.ListRow {
	r := decl.ListRow{Field: fieldKind, Label: "Kind", Value: "Messages and replies", Many: true, About: "None ticked: both.",
		Choices: []decl.ListChoice{{Value: KindMessage, Label: "Messages"}, {Value: KindReply, Label: "Replies"}}}
	if !it.Kinds.Given {
		return r
	}
	r.Chosen = slices.Clone(it.Kinds.Values)
	if len(r.Chosen) == 1 {
		r.Value = r.Choices[slices.IndexFunc(r.Choices, func(c decl.ListChoice) bool { return c.Value == r.Chosen[0] })].Label
	}
	return r
}

func (it Item) labelRow() decl.ListRow {
	r := decl.ListRow{Field: fieldLabel, Label: "Label", Value: "Any",
		Typed: &decl.ListTyped{Label: "Which label?", About: "Several stand with commas between them; a message needs one of them.", Empty: "any"}}
	if it.Labels.Given {
		r.Value = strings.Join(it.Labels.Values, ", ")
		r.Typed.Text = r.Value
	}
	return r
}

// WayRow is the row of how the messages come in.
func (it Item) WayRow() decl.ListRow {
	r := decl.ListRow{Field: fieldWay, Label: "Message delivery"}
	for _, w := range Ways {
		c := decl.ListChoice{Value: w.Name, Label: w.Label, About: w.Doc}
		if w.Alone {
			c.About += usage
		}
		r.Choices = append(r.Choices, c)
	}
	r.Pick(it.Way)
	return r
}

// TimingRow is the row of when they do.
func (it Item) TimingRow() decl.ListRow {
	r := decl.ListRow{Field: fieldTiming, Label: rowTiming, About: "What has gathered by then comes in together; with nothing waiting nothing happens. An interval is counted from midnight."}
	for _, e := range everies {
		r.Choices = append(r.Choices, decl.ListChoice{Value: e.String(), Label: capital("every " + span(e))})
	}
	at := &decl.ListTyped{Label: "At what time of day?", About: "Such as 18:00; several stand with commas between them."}
	r.Choices = append(r.Choices, decl.ListChoice{Value: pickAt, Label: "At a time of day", Typed: at})
	switch t := it.Timing; {
	case slices.Contains(everies, t.Every):
		r.Pick(t.Every.String())
	case t.Every == 0 && len(t.At) > 0 && len(t.Days) == 0:
		var times []string
		for _, minute := range t.At {
			times = append(times, schedule.TimeText(minute))
		}
		at.Text, r.Chosen, r.Value = strings.Join(times, ", "), []string{pickAt}, capital(When(t))
	default:
		r.AsIs(pickNow, capital(When(t)))
	}
	return r
}

// SessionRow is the row of the session, with those that o offers.
func (it Item) SessionRow(o Offer) decl.ListRow {
	var opened []decl.ListChoice
	if way, _ := WayOf(it.Way); way.New != "" {
		opened = o.New
	}
	r := decl.ListRow{Field: fieldSession, Label: rowSession,
		About: "Messages that were sent to a session come in there; one that was sent to none needs a session named here.",
		Choices: slices.Concat([]decl.ListChoice{{Value: pickAny, Label: "The one it is for"}}, o.Sessions, opened, []decl.ListChoice{{Value: pickOther, Label: "Another address",
			Typed: &decl.ListTyped{Label: "Which session?", About: "Its address, such as git/3."}}})}
	switch s := it.Session; {
	case !s.Named():
		r.Pick(pickAny)
	case s.Text() == "" || !slices.ContainsFunc(r.Choices, func(c decl.ListChoice) bool { return c.Value == s.Text() }):
		t, _ := it.Written.(map[string]any)
		r.AsIs(pickNow, fmt.Sprint(t[fieldSession]))
	default:
		r.Pick(s.Text())
	}
	return r
}

func (it Item) contentRow() decl.ListRow {
	r := decl.ListRow{Field: fieldContent, Label: rowContent, Choices: []decl.ListChoice{{Value: contentFull, Label: "The message"},
		{Value: contentLine, Label: "One line", About: "The number and the senders; the messages stay unread."}}}
	if it.OneLine {
		r.Pick(contentLine)
	} else {
		r.Pick(contentFull)
	}
	return r
}

// With is the item as it is written with one field set as its row gives it back; all else
// in it stays, but what the way that was picked does not take. hosts are the names that
// this host has and had.
func With(written any, field string, values, hosts []string) (map[string]any, error) {
	t, ok := written.(map[string]any)
	if !ok {
		return nil, errors.New("an item is a table")
	}
	t = maps.Clone(t)
	first, last := "", ""
	if len(values) > 0 {
		first, last = values[0], strings.TrimSpace(values[len(values)-1])
	}
	if first == pickNow {
		return t, nil
	}
	switch field {
	case fieldFrom:
		setTexts(t, field, values, func(w string) string {
			s, err := ReadSender(w, hosts)
			if err != nil {
				return w
			}
			return s.name(true)
		})
	case fieldKind:
		if len(values) == 2 {
			values = nil
		}
		setTexts(t, field, values, nil)
	case fieldLabel:
		var labels []string
		for _, l := range strings.Split(first, ",") {
			if l = strings.TrimSpace(l); l != "" && !slices.Contains(labels, l) {
				labels = append(labels, l)
			}
		}
		setTexts(t, field, labels, nil)
	case fieldTo:
		switch first {
		case pickAny:
			delete(t, field)
		case pickGroup:
			t[field] = groupStart + last
		default:
			t[field] = first
		}
	case fieldWay:
		setWay(t, first, hosts)
	case fieldTiming:
		if first == pickAt {
			at, err := timesOf(last)
			if err != nil {
				return nil, err
			}
			t[field] = map[string]any{"at": at}
			break
		}
		d, err := time.ParseDuration(first)
		if err != nil {
			return nil, fmt.Errorf("%q is no interval", first)
		}
		t[field] = map[string]any{"every": everyText(d)}
	case fieldSession:
		switch first {
		case pickAny:
			delete(t, field)
		default:
			t[field] = last
		}
	case fieldContent:
		if first == contentFull {
			delete(t, field)
		} else {
			t[field] = first
		}
	default:
		return nil, fmt.Errorf("an item has no field %q", field)
	}
	return t, nil
}

// NewSessions are the choices of a new session in each of the folders, and in the message's
// own, for the list of folder, "" for the host's.
func NewSessions(folders []string, folder string) (out []decl.ListChoice) {
	const uses = "Each new session uses usage, about 48,000 tokens or more in its first turn."
	for _, f := range folders {
		if folder == "" || f == folder {
			out = append(out, decl.ListChoice{Value: f + "/" + sessionNew, Label: "A new session in " + f, About: uses})
		}
	}
	if folder == "" {
		out = append(out, decl.ListChoice{Value: sessionNew, Label: "A new session in the message's folder", About: uses + " A message of no folder waits in the inbox."})
	}
	return out
}

// Blank is a new item: it is for every message, and keeps it in the inbox.
func Blank() map[string]any { return map[string]any{fieldWay: Manual} }

// Settable says why a field of the item as it is written cannot be set: of one that this
// version shows as it stands only the session can.
func Settable(written any, field string, hosts []string) error {
	it, _ := read(written, hosts)
	if _, table := written.(map[string]any); !table || it.ReadOnly() && field != fieldSession {
		return errors.New("this version of nestbox shows the item as it stands; only its session can be changed")
	}
	return nil
}

// setTexts gives a field one text or a list of them, none taking it out. A value that
// stands there stays as it is written; form brings it into the form values are in.
func setTexts(t map[string]any, field string, values []string, form func(string) string) {
	var had []any
	switch x := t[field].(type) {
	case []any:
		had = x
	case nil:
	default:
		had = []any{x}
	}
	rest := slices.Clone(values)
	var out []any
	for _, h := range had {
		w, _ := h.(string)
		if form != nil {
			w = form(w)
		}
		if i := slices.Index(rest, w); i >= 0 {
			out, rest = append(out, h), slices.Delete(rest, i, i+1)
		}
	}
	for _, v := range rest {
		out = append(out, v)
	}
	switch len(out) {
	case 0:
		delete(t, field)
	case 1:
		t[field] = out[0]
	default:
		t[field] = out
	}
}

// setWay gives the item the way, and takes out what that does not take.
func setWay(t map[string]any, name string, hosts []string) {
	t[fieldWay] = name
	way, _ := WayOf(name)
	for _, f := range []string{fieldContent, fieldTiming} {
		if _, takes := way.Takes(f); !takes {
			delete(t, f)
		}
	}
	if s, _ := read(map[string]any{fieldSession: t[fieldSession]}, hosts); s.Session.New && way.New == "" {
		delete(t, fieldSession)
	}
	if f, _ := way.Takes(fieldTiming); f.Required && t[fieldTiming] == nil {
		t[fieldTiming] = map[string]any{"every": firstEvery}
	}
}

func timesOf(text string) (any, error) {
	var out []any
	for _, w := range strings.Split(text, ",") {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		if len(w) == len("9:00") && w[1] == ':' {
			w = "0" + w
		}
		if _, err := schedule.ReadTime(w); err != nil {
			return nil, err
		}
		if !slices.Contains(out, any(w)) {
			out = append(out, w)
		}
	}
	switch len(out) {
	case 0:
		return nil, errors.New("a time of day is such as 18:00")
	case 1:
		return out[0], nil
	}
	return out, nil
}

func everyText(d time.Duration) string {
	if d%time.Hour == 0 {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/time.Minute)) + "m"
}
