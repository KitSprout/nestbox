// Package notice is the notices of the inbox and of nestbox's open events that are
// shown to the user in their own turns: their settings, and their text in each form.
// What a notice tells of and when it is told again is the package plan's; here is
// what the user has set, and what they then see. Claude is given nothing of it.
package notice

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/manifest"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// The forms of a notice.
const (
	Folded     = "folded"      // a row for each, folded, at the end of the turn
	FoldedLine = "folded_line" // one line, folded, at the end of the turn
	Table      = "table"       // the others stand below an answer
	Quote      = "quote"
	Plain      = "plain"
	Count      = "count"

	// formatDefault is the form where none is set. No text and no test beside those of
	// the default itself rests on it.
	formatDefault = Folded
)

var forms = []string{Folded, FoldedLine, Table, Quote, Plain, Count}

// Below says that the form stands below an answer. Any other is shown at the end of the turn.
func Below(form string) bool { return form != Folded && form != FoldedLine }

const (
	off      = "off"
	always   = "always"
	once     = "once"
	takesOne = " or a list of them"
)

const (
	inboxGroup  = "inbox.notice"
	eventsGroup = "events.notice"
)

var groups = map[string]string{plan.NoticeInbox: inboxGroup, plan.NoticeEvents: eventsGroup}

const formTakes = "`folded`, `folded_line`, `table`, `quote`, `plain`, `count`, or a line with `{count}`, `{senders}` or `{excerpt}`"

// ownTurns says of the ways automatic and scheduled what they do.
const ownTurns = "`automatic` tells of them as soon as one is unclaimed, `scheduled` at the times of `inbox.notice.timing`: nestbox begins a turn in " +
	"the session of `inbox.notice.show_in`, once it is idle, and Claude says in one line how many there are and from whom. Each such turn " +
	"spends usage and reads that session's whole context. None begins while a usage limit is met. `automatic` tells of what you put off with " +
	"`Later` only after a day.\n\n" +
	letsIn

// letsIn says what the ways let into a session beside nestbox's own line.
const letsIn = ccsettings.InboundNeeds + "nestbox sets it for the service of that session, from its next start on, where you have not set it yourself. " +
	ccsettings.InboundLets

const timingTakes = "a table with `at` and `days`, or `every`, such as `{at = \"18:00\"}`"

// The settings of the two notices.
var (
	keyInboxWay = settings.Texts(inboxGroup+".way", []string{off}, decl.Host, settings.Confirm(decl.AtOnce), settings.OneOf(off, items.NextTurn, items.Automatic, items.Scheduled), settings.Valid(checkWay),
		settings.Doc("Whether nestbox tells you of the inbox's unclaimed messages: with your next turn in any session, or in a turn of its own in one session, which spends usage; or not at all."),
		settings.Details("With `next_turn` nestbox itself shows how many there are, with their senders and first words, in each turn that you "+
			"begin. Claude is not given it and it spends no usage. The messages stay as they are: ask a session for them, or run "+
			"`nestbox inbox --unclaimed`. It is left out in a turn in which the session listed or read the inbox, and in sessions you opened by hand.\n\n"+
			ownTurns+"\n\nSeveral ways are written as a list."),
		settings.Example("next_turn", "Be shown in your turns what nobody has."),
		settings.Example(`'["next_turn", "automatic"]'`, "Be told of it at once as well, in the session of inbox.notice.show_in."))
	keyInboxFormat = settings.String(inboxGroup+".format", formatDefault, decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(formTakes), settings.Valid(checkForm),
		settings.Doc("How the notice of unclaimed messages looks: a folded row at the end of the turn, or a table, a quote or a line below the answer."),
		settings.Details("`folded` is a row at the end of the turn with a line for each message, and `folded_line` one with a single line; an app may show either unfolded. "+
			"`table`, `quote` and `plain` stand below the first text of the turn, `count` there as the number alone.\n\n"+
			"A line of your own stands there too: `{count}` is the number, `{senders}` who wrote, `{excerpt}` the first words of the newest. "+
			"Markdown in it counts.\n\n"+
			"What stands below an answer needs a hook in the service's settings, so a folder shows it from its service's next start. A "+
			"session that nestbox opened by itself shows it as `folded_line`. In a "+
			"session that others can read on claude.ai it looks like Claude's own words."),
		settings.Example("table", "Show a table below the answer."),
		settings.Example("'**Inbox** {count}: {senders}'", "Show a line of your own below the answer."))
	keyInboxFirst = settings.OptString(inboxGroup+".first", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(formTakes), settings.Valid(checkForm),
		settings.Doc("Another form of the notice for the first time a session shows a message; unset: as inbox.notice.format."),
		settings.Example("table", "Show a new message in a table, and later ones as inbox.notice.format says."))
	keyInboxRepeat = settings.OptString(inboxGroup+".repeat", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes("`always`, `once` or a length of time"), settings.Valid(checkRepeat),
		settings.Doc("When the notice comes again while nothing is new: always, after a length of time, or once, not at all; unset: always with next_turn, else after a day."),
		settings.Details("`always` is at each of your turns and at each time of `scheduled`; `automatic`, which would begin one turn after another, "+
			"takes it as a day, and never comes again within the hour. A new message brings the whole notice back, with those that it has told of before."),
		settings.Example("once", "Be shown the notice again only when there is something new."),
		settings.Example("4h", "Be shown it again after four hours, or when there is something new."))
	keyInboxFrom = settings.Texts(inboxGroup+".from", nil, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("unset"),
		settings.Takes("a sender"+takesOne), settings.Valid(checkTexts),
		settings.Doc("Only messages of these senders are told of; unset: of all."),
		settings.Details("A sender is written as in `folder.deliver`: a folder, a session such as `notes/3`, `extension:<name>`, or a target's address "+
			"such as `person:<name>`."),
		settings.Example(`'["person:kim", "extension:backup"]'`, "Be told of the messages of two senders alone."))
	keyInboxFolders = settings.Texts(inboxGroup+".folders", nil, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("unset"),
		settings.Takes("a folder's short name or `entry`,"+takesOne), settings.Valid(checkTexts),
		settings.Doc("The folders, the entry among them, in whose sessions the notice of unclaimed messages is shown; unset: in all."),
		settings.Example(`'["entry", "notes"]'`, "Show it in the entry and in one folder alone."))
	keyInboxTiming = settings.OptTable[map[string]any](inboxGroup+".timing", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(timingTakes), settings.Valid(checkTiming),
		settings.Doc("When the notice of unclaimed messages is told with the way scheduled, which needs it."),
		settings.Details("With nothing to tell no turn begins. A time at which the session could not be reached has passed, and the next one tells; "+
			"while it is at work the notice waits until it is idle. Of two times a day the second tells only what is new, unless "+
			"`inbox.notice.repeat` is `always`."),
		settings.Example(`'{at = "18:00"}'`, "Be told at six in the evening."),
		settings.Example(`'{at = ["09:00", "18:00"], days = ["mon", "fri"]}'`, "Be told twice on two days of the week."))
	keyInboxShowIn = settings.OptString(inboxGroup+".show_in", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes("a session's address, such as `entry/1`"), settings.Valid(checkText),
		settings.Doc("The session that tells of unclaimed messages with the ways automatic and scheduled, which need it."),
		settings.Details("Each notice is a turn there, which spends usage and reads the session's whole context, so a session with little in it "+
			"costs least. While that session is archived, gone or of another account than the one in use, the notice is shown with your next turn "+
			"instead, with a line that says so."),
		settings.Example("entry/1", "Be told in a session of the entry."))
	keyEventsWay = settings.Texts(eventsGroup+".way", []string{off}, decl.Host, settings.Confirm(decl.AtOnce), settings.OneOf(off, items.NextTurn, items.Automatic, items.Scheduled), settings.Valid(checkWay),
		settings.Doc("Whether nestbox tells you of open events that need you: with your next turn in any session, or in a turn of its own in one session, which spends usage; or not at all."),
		settings.Details("As `inbox.notice.way`, for the events that `nestbox events` lists as open. With `next_turn` Claude is not given it and it spends no usage; "+
			"it is left out in a turn in which the session listed the events. Each notice of `automatic` and `scheduled` is a turn of its own, which "+
			"spends usage.\n\n"+letsIn),
		settings.Example("next_turn", "Be shown in your turns what needs you."))
	keyEventsFormat = settings.String(eventsGroup+".format", formatDefault, decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(formTakes), settings.Valid(checkForm),
		settings.Doc("How the notice of events looks, as inbox.notice.format."),
		settings.Details("The event's code stands where a message has its sender, and the folder with what happened where it has its first words."),
		settings.Example("quote", "Show one line below the answer."))
	keyEventsFirst = settings.OptString(eventsGroup+".first", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(formTakes), settings.Valid(checkForm),
		settings.Doc("Another form of the notice for the first time a session shows an event; unset: as events.notice.format."),
		settings.Example("table", "Show a new event in a table, and later ones as events.notice.format says."))
	keyEventsRepeat = settings.OptString(eventsGroup+".repeat", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes("`always`, `once` or a length of time"), settings.Valid(checkRepeat),
		settings.Doc("When the notice of events comes again while nothing is new, as inbox.notice.repeat."),
		settings.Example("once", "Be shown the notice again only when there is a new event."))
	keyEventsCodes = settings.Texts(eventsGroup+".codes", nil, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("unset"),
		settings.Takes("an event's code"+takesOne), settings.Valid(checkTexts),
		settings.Doc("Only events of these codes are told of; unset: of all that need you."),
		settings.Example("disk_low", "Be told of a full disk alone."))
	keyEventsFolders = settings.Texts(eventsGroup+".folders", nil, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("unset"),
		settings.Takes("a folder's short name or `entry`,"+takesOne), settings.Valid(checkTexts),
		settings.Doc("The folders, the entry among them, in whose sessions the notice of events is shown; unset: in all."),
		settings.Example(`'["entry", "notes"]'`, "Show it in the entry and in one folder alone."))
	keyEventsTiming = settings.OptTable[map[string]any](eventsGroup+".timing", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes(timingTakes), settings.Valid(checkTiming),
		settings.Doc("When the notice of events is told with the way scheduled, which needs it."),
		settings.Example(`'{at = "18:00"}'`, "Be told at six in the evening."),
		settings.Example(`'{at = ["09:00", "18:00"], days = ["mon", "fri"]}'`, "Be told twice on two days of the week."))
	keyEventsShowIn = settings.OptString(eventsGroup+".show_in", decl.Host, settings.Confirm(decl.AtOnce), settings.Takes("a session's address, such as `entry/1`"), settings.Valid(checkText),
		settings.Doc("The session that tells of events with the ways automatic and scheduled, which need it."),
		settings.Details("As `inbox.notice.show_in`: each notice is a turn there, which spends usage."),
		settings.Example("entry/1", "Be told in a session of the entry."))
)

// Keys are the settings of the notices.
func Keys() []decl.Key {
	return []decl.Key{keyInboxWay, keyInboxFormat, keyInboxFirst, keyInboxRepeat, keyInboxFrom, keyInboxFolders, keyInboxTiming, keyInboxShowIn,
		keyEventsWay, keyEventsFormat, keyEventsFirst, keyEventsRepeat, keyEventsCodes, keyEventsFolders, keyEventsTiming, keyEventsShowIn}
}

// Names are the notices, in the order they are shown.
var Names = []string{plan.NoticeInbox, plan.NoticeEvents}

func checkWay(ways []string) error {
	if len(ways) > 1 && slices.Contains(ways, off) {
		return errors.New("off stands alone")
	}
	return nil
}

func checkForm(form string) error {
	switch {
	case slices.Contains(forms, form):
		return nil
	case !strings.Contains(form, "{count}") && !strings.Contains(form, "{senders}") && !strings.Contains(form, "{excerpt}"):
		return fmt.Errorf("%q is not one of %q, nor a line with {count}, {senders} or {excerpt}", form, forms)
	case strings.ContainsFunc(form, breaks):
		return errors.New("it is one line, without a line break or a control character")
	}
	return nil
}

func breaks(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }

func checkRepeat(v string) error {
	if v == always || v == once {
		return nil
	}
	if d, err := settings.ParseDuration(v); err != nil || d < time.Minute {
		return fmt.Errorf("%q is not always, once or a length of time of a minute or more, such as \"24h\"", v)
	}
	return nil
}

func checkText(v string) error { return checkTexts([]string{v}) }

func checkTiming(t map[string]any) error {
	_, err := items.Timing(t)
	return err
}

func checkTexts(list []string) error {
	if slices.Contains(list, "") {
		return errors.New("an empty text names nothing")
	}
	return nil
}

// Refused says why a value that somebody sets for a setting of a notice cannot be taken
// on this host: a sender, an event, a folder or a session that it does not know. now is the
// value as TOML text, "" where the setting is taken out. It is nil for any other setting.
func Refused(key, now string, k items.Known) error {
	var check func(string) error
	switch key {
	case keyInboxFrom.Name():
		check = func(v string) error { _, err := items.ReadSender(v, k.Hosts); return err }
	case keyEventsCodes.Name():
		check = checkCode
	case keyInboxFolders.Name(), keyEventsFolders.Name():
		check = func(v string) error {
			if !slices.Contains(k.Folders, v) {
				return fmt.Errorf("the folder %q is not listed", v)
			}
			return nil
		}
	case keyInboxShowIn.Name(), keyEventsShowIn.Name():
		check = func(v string) error {
			address, err := items.ReadSession(v, k.Hosts)
			if err == nil {
				err = items.CheckSession(address, k)
			}
			return err
		}
	default:
		return nil
	}
	for _, v := range settings.TextsOf(now) {
		if err := check(v); err != nil {
			return err
		}
	}
	return nil
}

// Next says of settings that a change of keys would leave what a way of a notice lacks then,
// and else what it costs.
func Next(set *settings.Set, keys []string, k items.Known) (note string, refused error) {
	var out []string
	for _, name := range Names {
		group := groups[name]
		has := func(fields ...string) bool {
			return slices.ContainsFunc(keys, func(key string) bool {
				field, is := strings.CutPrefix(key, group+".")
				return is && slices.Contains(fields, field)
			})
		}
		s := Of(set, name, k.Hosts)
		if !s.Automatic && !s.Scheduled {
			continue
		}
		way := items.Automatic
		if s.Scheduled {
			way = items.Scheduled
		}
		if has("format", "first") {
			out = append(out, s.noForm(group))
		}
		if !has("way", "show_in", "timing", "repeat") {
			continue
		}
		var says []string
		if s.showIn == "" {
			says = append(says, "a session that tells you: "+showInBy(group, k))
		}
		if s.Untimed {
			says = append(says, "a time: set one with nestbox settings set "+group+`.timing '{at = "18:00"}'`)
		}
		if len(says) > 0 {
			return "", fmt.Errorf("%s.way %s needs %s", group, way, strings.Join(says, "; and "))
		}
		out = append(out, s.cost())
	}
	return strings.Join(out, " "), nil
}

// showInBy says how the session that tells is named, by the example of one of the entry where
// it has one, since it is where nestbox is looked after, else of any that can be named.
func showInBy(group string, k items.Known) string {
	set := "set any of yours, such as with nestbox settings set " + group + ".show_in "
	for _, a := range k.Sessions {
		if strings.HasPrefix(a, core.EntryFolder+"/") {
			return set + a
		}
	}
	if len(k.Sessions) > 0 {
		return set + k.Sessions[0]
	}
	return "none is there yet; once you have opened one, set its address, such as entry/1, as " + group + ".show_in"
}

// noForm says of a changed form where it does not count.
func (s Setting) noForm(group string) string {
	ways := []string{}
	if s.Automatic {
		ways = append(ways, items.Automatic)
	}
	if s.Scheduled {
		ways = append(ways, items.Scheduled)
	}
	text := "It has no part in " + textfmt.And(ways) + ", where Claude tells you in a line of its own"
	if !s.Turn {
		text += "; it counts once next_turn is among the ways of " + group + ".way"
	}
	return text + "."
}

func checkCode(code string) error {
	switch records, gone, known := manifest.EventCode(code); {
	case !known || gone:
		return fmt.Errorf("there is no event %q; 'nestbox events --all' lists those there were, with their codes", code)
	case records:
		return fmt.Errorf("the event %s only records something and never needs you, so no notice tells of it", code)
	}
	return nil
}

// Setting is what is set for one notice: what the plan goes by, and its forms.
type Setting struct {
	plan.Notice
	format, first string
	showIn        string // as it is written
}

// Of reads the settings of a notice. hosts are the names that this host has and had.
func Of(set *settings.Set, name string, hosts []string) Setting {
	var out Setting
	ways, repeat, timing := keyInboxWay.Get(set), keyInboxRepeat.Get(set), keyInboxTiming.Get(set)
	if name == plan.NoticeEvents {
		ways, repeat, timing = keyEventsWay.Get(set), keyEventsRepeat.Get(set), keyEventsTiming.Get(set)
		out.format, out.first, out.Folders = keyEventsFormat.Get(set), keyEventsFirst.Get(set).V, keyEventsFolders.Get(set)
		out.showIn = keyEventsShowIn.Get(set).V
		codes := keyEventsCodes.Get(set)
		out.Codes = items.Field[string]{Given: len(codes) > 0, Values: codes}
	} else {
		out.format, out.first, out.Folders = keyInboxFormat.Get(set), keyInboxFirst.Get(set).V, keyInboxFolders.Get(set)
		out.showIn = keyInboxShowIn.Get(set).V
		from := keyInboxFrom.Get(set)
		out.From.Given = len(from) > 0
		for _, v := range from { // one that is not known, or not any more, is nobody's
			if s, err := items.ReadSender(v, hosts); err == nil {
				out.From.Values = append(out.From.Values, s)
			}
		}
	}
	out.Turn = slices.Contains(ways, items.NextTurn)
	out.Automatic, out.Scheduled = slices.Contains(ways, items.Automatic), slices.Contains(ways, items.Scheduled)
	out.ShowIn, _ = items.ReadSession(out.showIn, hosts)
	out.Untimed = out.Scheduled
	if timing.Set {
		if s, err := items.Timing(timing.V); err == nil {
			out.Timing, out.Untimed = s, false
		}
	}
	switch repeat.V {
	case "": // each way's own
	case always:
		out.Repeat.Always = true
	case once:
		out.Repeat.Once = true
	default:
		out.Repeat.Every, _ = settings.ParseDuration(repeat.V)
	}
	return out
}

// Turns says that a notice has nestbox begin turns in a session of the folder.
func Turns(set *settings.Set, folder string, hosts []string) bool {
	return slices.ContainsFunc(Names, func(name string) bool {
		s := Of(set, name, hosts)
		of, _, _ := strings.Cut(s.ShowIn, "/")
		return (s.Automatic || s.Scheduled) && of == folder
	})
}

// cost is what the turns that a notice begins cost, and where and when it begins them.
func (s Setting) cost() string {
	when := "as soon as there is something to tell"
	switch {
	case s.Automatic && s.Scheduled:
		when += ", and " + items.When(s.Timing) + " if there still is"
	case s.Scheduled:
		when = items.When(s.Timing) + ", if there is something to tell"
	}
	return "Nestbox begins a turn in " + s.ShowIn + " " + when + ": each one spends usage and reads that session's whole context."
}

// Says is what a changed setting of a notice does that its value does not show.
func Says(set *settings.Set, key string, hosts []string) string {
	if !IsKey(key) {
		return ""
	}
	note, _ := Next(set, []string{key}, items.Known{Hosts: hosts})
	return note
}

// Form is the form in which something is shown; first says that a session shows
// something of it for the first time.
func (s Setting) Form(first bool) string {
	if first && s.first != "" {
		return s.first
	}
	return s.format
}

// Shows says that the notice can be shown below an answer, or at the end of a turn.
func (s Setting) Shows(below bool) bool {
	return s.Turn && (Below(s.format) == below || s.first != "" && Below(s.first) == below)
}

// In says whether a notice can be shown in the sessions of the folder at the end of a turn,
// and whether below an answer.
func In(set *settings.Set, folder string) (end, below bool) {
	for _, name := range Names {
		if s := Of(set, name, nil); s.Turn && (len(s.Folders) == 0 || slices.Contains(s.Folders, folder)) {
			end, below = end || s.Shows(false), below || s.Shows(true)
		} else if (s.Automatic || s.Scheduled) && (len(s.Folders) == 0 || slices.Contains(s.Folders, folder)) {
			end = true // in place of the session that was to tell, once that is gone
		}
	}
	return end, below
}

// IsKey says that the setting is one of a notice's.
func IsKey(key string) bool {
	return strings.HasPrefix(key, inboxGroup+".") || strings.HasPrefix(key, eventsGroup+".")
}

// Off says that nothing tells the user of the messages that nobody has.
func Off(set *settings.Set) bool {
	ways := keyInboxWay.Get(set)
	return len(ways) == 0 || slices.Contains(ways, off)
}
