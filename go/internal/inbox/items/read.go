package items

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/pattern"
	"nestbox/internal/schedule"
)

const day = 24 * time.Hour

// The values of the fields that take a word, beside a way.
const (
	toMe       = "me"
	groupStart = "group:"

	contentFull = "full"
	contentLine = "one_line"

	sessionNew = "new"
)

// fields are the fields of an item, in the order they are told in.
var fields = []string{fieldFrom, fieldTo, fieldKind, fieldLabel, fieldWay, fieldContent, fieldTiming, fieldSession}

var (
	shortName = pattern.Late(`^[a-z0-9][a-z0-9-]*$`)
	scheme    = pattern.Late(`^[a-z][a-z0-9_]*$`)
	// extensionName is an extension's, and targetName a target's in letters of any
	// script, with a folder of its where it has some.
	extensionName = pattern.Late(`^[a-z][a-z0-9-]*$`)
	targetName    = pattern.Late(`^[\p{L}\p{M}\p{Nd}._-]{1,64}(/[^\s\pC/]+)?$`)
	number        = pattern.Late(`^[1-9][0-9]*$`)
)

// ownSchemes are the words before a colon that stand for something of
// nestbox's own, so that no extension's target begins with one.
var ownSchemes = []string{"session", "folder", "entry", "extension", "nestbox", "schedule", "run"}

// Read reads a list as it stands in the settings file. It refuses nothing: an
// item of a newer version, or one written wrongly, takes itself out alone, by
// keeping what it matches as Manual or by matching less, and says so. hosts are
// the names this host has and had. Whether the sessions it names are there is
// told by Against.
func Read(folder string, list []any, hosts []string) List {
	l := List{Folder: folder, Items: make([]Item, 0, len(list))}
	for _, v := range list {
		it, _ := read(v, hosts)
		l.Items = append(l.Items, it)
	}
	return l
}

// Against is the list held against what there is on the host, k.Sessions being
// every session that is known, an archived one too: an item whose session does
// not exist keeps what it matches as Manual, and one of an account that is not
// in use is marked so.
func (l List) Against(k Known) List {
	l.Items = slices.Clone(l.Items)
	for i := range l.Items {
		it := &l.Items[i]
		if slices.Contains(k.Away, it.Session.Address) {
			it.Away = true
		} else if err := it.Session.check(l.Folder, k); err != nil && it.Held == "" {
			it.hold(err)
		}
	}
	return l
}

// hold keeps what the item matches as Manual, for the reason err says.
func (it *Item) hold(err error) {
	it.Held = err.Error()
	it.Way, it.OneLine, it.Timing = Manual, false, schedule.Schedule{}
}

// Known is what there is on the host for an item to name.
type Known struct {
	Hosts   []string // the names this host has and had
	Folders []string // the listed folders and the entry
	// Sessions are the addresses, without the host, of the sessions an item may
	// name, and Away those of an account that is not in use.
	Sessions, Away []string
	// Stand are sessions that the list names already, so that they are not named anew.
	Stand []string
	// New says that nestbox can open a new session for messages.
	New bool
}

// Check says why an item cannot be put into the list of the folder, or with
// folder "" into the host's default; nil when it can. It is for an item that
// is new or changed: one that stands is read by Read, whatever is in it.
func Check(folder string, item any, k Known) error {
	it, err := read(item, k.Hosts)
	if err != nil {
		return err
	}
	return it.Session.check(folder, k)
}

// CheckNamed is Check of the session alone, for an item that stands but for that.
func CheckNamed(folder string, item any, k Known) error {
	r := &reader{hosts: k.Hosts, it: Item{Way: Manual}}
	if t, ok := item.(map[string]any); ok {
		r.session(t)
	}
	if r.first != nil {
		return r.first
	}
	if it, _ := read(item, k.Hosts); it.Session.New && !slices.Contains(k.Stand, it.Session.Text()) {
		if way, known := WayOf(wayIn(item)); known && way.New == "" {
			return newWith(way)
		}
	}
	return r.it.Session.check(folder, k)
}

// wayIn is the way of an item as it is written.
func wayIn(item any) string {
	t, _ := item.(map[string]any)
	if w, given := t[fieldWay]; given {
		s, _ := w.(string)
		return s
	}
	return Manual
}

func newWith(way decl.DeliveryWay) error {
	return fmt.Errorf("a new session goes with way %s, not with %s", waysWith(func(w decl.DeliveryWay) bool { return w.New != "" }), way.Name)
}

// SessionIn is the session that an item as it is written names, in one form: an address
// without the host, git/new or new for a new session; "" for none.
func SessionIn(item any, hosts []string) string {
	it, _ := read(item, hosts)
	return it.Session.Text()
}

// Text is the session in the form that an item has it in, without the host; "" for none.
func (s Session) Text() string {
	if s.New {
		return strings.TrimPrefix(s.Folder+"/"+sessionNew, "/")
	}
	return s.Address
}

// WithoutSession is an item as it is written without its session.
func WithoutSession(item any) any {
	t, ok := item.(map[string]any)
	if !ok {
		return item
	}
	t = maps.Clone(t)
	delete(t, fieldSession)
	return t
}

func (s Session) check(folder string, k Known) error {
	of := func(folder string) string {
		if l := sessionsOf(folder, k); l != "" {
			return "it is one of " + l
		}
		return folder + " has none yet"
	}
	switch {
	case s.New && slices.Contains(k.Stand, s.Text()):
		return nil
	case s.New && !k.New:
		return errors.New("the Claude Code in use opens no new session for messages")
	case !s.Named() || s.New && s.Folder == "":
		return nil
	case !slices.Contains(k.Folders, s.Folder):
		return fmt.Errorf("session names the folder %q, which is not listed", s.Folder)
	case folder != "" && s.Folder != folder:
		return fmt.Errorf("session names one of %s; the list of %s takes its own alone: %s", s.Folder, folder, of(folder))
	case s.New || slices.Contains(k.Sessions, s.Address) || slices.Contains(k.Stand, s.Address):
		return nil
	case slices.Contains(k.Away, s.Address):
		return fmt.Errorf("the session %s belongs to another account, which is not in use", s.Address)
	}
	return fmt.Errorf("there is no session %s; %s", s.Address, of(s.Folder))
}

// sessionsOf names what an item can name in the folder.
func sessionsOf(folder string, k Known) string {
	var out []string
	for _, a := range k.Sessions {
		if folderOf(a) == folder {
			out = append(out, a)
		}
	}
	if k.New {
		out = append(out, folder+"/"+sessionNew)
	}
	return strings.Join(out, ", ")
}

func noSession(written string) error {
	return fmt.Errorf("session %q is no session: it is an address such as git/3, or git/new for a new session", written)
}

// folderOf is the folder of a session's address without the host.
func folderOf(address string) string {
	folder, _, _ := strings.Cut(address, "/")
	return folder
}

// reader reads one item. first is the first thing that is wrong with it, for
// the one who sets it; what is read goes on.
type reader struct {
	hosts []string
	it    Item
	first error
}

func (r *reader) refuse(err error) {
	if r.first == nil {
		r.first = err
	}
}

// hold keeps what the item matches as Manual.
func (r *reader) hold(err error) {
	r.refuse(err)
	if r.it.Held == "" {
		r.it.hold(err)
	}
}

// read reads one item, and says what a command refuses it for.
func read(item any, hosts []string) (Item, error) {
	r := &reader{hosts: hosts, it: Item{Way: Manual, Written: item}}
	t, ok := item.(map[string]any)
	if !ok {
		r.hold(errors.New("an item is a table"))
		r.it.From.Given = true // of nobody
		return r.it, r.first
	}
	for _, name := range slices.Sorted(maps.Keys(t)) {
		if !slices.Contains(fields, name) {
			r.hold(fmt.Errorf("no field %q (the fields are %s)", name, strings.Join(fields, ", ")))
		}
	}
	r.it.From = readField(r, t, fieldFrom, r.sender)
	r.it.To = readField(r, t, fieldTo, receiver)
	r.it.Kinds = readField(r, t, fieldKind, func(w string) (string, error) {
		if w != KindMessage && w != KindReply {
			return "", errors.New("it is message or reply")
		}
		return w, nil
	})
	r.it.Labels = readField(r, t, fieldLabel, func(w string) (string, error) {
		if w == "" {
			return "", errors.New("a label is a text")
		}
		return w, nil
	})
	r.session(t)
	r.way(t)
	if r.it.Held != "" {
		r.it.Way, r.it.OneLine, r.it.Timing = Manual, false, schedule.Schedule{} // set after it was held
	}
	return r.it, r.first
}

// readField reads a field of one value or a list of them. What is not known
// matches nothing, and the values beside it still count.
func readField[T comparable](r *reader, t map[string]any, name string, value func(string) (T, error)) Field[T] {
	v, given := t[name]
	f := Field[T]{Given: given}
	if !given {
		return f
	}
	var list []any
	switch x := v.(type) {
	case []any:
		list = x
	case []string:
		for _, w := range x {
			list = append(list, w)
		}
	default:
		list = []any{v}
	}
	if len(list) == 0 {
		r.unknown(name, "[]", errors.New("it names nothing"))
	}
	for _, e := range list {
		w, ok := e.(string)
		if !ok {
			r.unknown(name, fmt.Sprint(e), errors.New("it is a text or a list of texts"))
			continue
		}
		one, err := value(w)
		if err != nil {
			r.unknown(name, strconv.Quote(w), err)
			continue
		}
		if !slices.Contains(f.Values, one) {
			f.Values = append(f.Values, one)
		}
	}
	return f
}

func (r *reader) unknown(field, value string, why error) {
	r.it.Unknown = append(r.it.Unknown, field+" "+value)
	r.refuse(fmt.Errorf("%s %s is not known: %w", field, value, why))
}

// ReadSender reads a sender as an item's from names one; hosts are the names this host has
// and had.
func ReadSender(w string, hosts []string) (Sender, error) { return (&reader{hosts: hosts}).sender(w) }

// ReadSession reads the address of a session, which it gives without the host.
func ReadSession(w string, hosts []string) (string, error) {
	if _, address, _ := (&reader{hosts: hosts}).address(w); address != "" {
		return address, nil
	}
	return "", noSession(w)
}

// CheckSession says why the session at the address cannot be named on this host.
func CheckSession(address string, k Known) error {
	return Session{Address: address, Folder: folderOf(address)}.check("", k)
}

// SessionsOf names the sessions of a folder that can be named; "" for none.
func SessionsOf(folder string, k Known) string { k.New = false; return sessionsOf(folder, k) }

// Timing reads the timing of what is scheduled, a table with at and days, or every.
func Timing(table map[string]any) (schedule.Schedule, error) { return timing(table) }

// sender reads a value of from.
func (r *reader) sender(w string) (Sender, error) {
	const forms = "it is a folder, a session such as git/3, extension:<name> or the address of an extension's target"
	if word, name, ok := strings.Cut(w, ":"); ok {
		switch {
		case word+":" == extform.AddressPrefix && extensionName().MatchString(name):
			return Sender{Extension: name}, nil
		case scheme().MatchString(word) && !slices.Contains(ownSchemes, word) && targetName().MatchString(name):
			return Sender{Target: w}, nil
		}
		return Sender{}, errors.New(forms)
	}
	if folder, address, ok := r.address(w); ok {
		if address != "" {
			return Sender{Session: address}, nil
		}
		return Sender{Folder: folder}, nil
	}
	return Sender{}, errors.New(forms)
}

// address reads a folder's name or a session's address, with this host in front
// or without.
func (r *reader) address(w string) (folder, session string, ok bool) {
	parts := strings.Split(w, "/")
	if len(parts) == 3 || len(parts) == 2 && !number().MatchString(parts[1]) {
		if !slices.Contains(r.hosts, parts[0]) {
			return "", "", false
		}
		parts = parts[1:]
	}
	switch {
	case !shortName().MatchString(parts[0]):
		return "", "", false
	case len(parts) == 1:
		return parts[0], "", true
	case len(parts) == 2 && number().MatchString(parts[1]):
		return parts[0], strings.Join(parts, "/"), true
	}
	return "", "", false
}

// receiver reads a value of to.
func receiver(w string) (Receiver, error) {
	if w == toMe {
		return Receiver{}, nil
	}
	if name, ok := strings.CutPrefix(w, groupStart); ok && GroupName(name) {
		return Receiver{Group: name}, nil
	}
	return Receiver{}, errors.New("it is me or group:<name>")
}

// GroupName says whether a group can have the name: one line, as an extension gives it.
func GroupName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && !strings.ContainsFunc(name, func(c rune) bool {
		return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) || c == '\u2028' || c == '\u2029'
	})
}

func (r *reader) session(t map[string]any) {
	v, given := t[fieldSession]
	if !given {
		return
	}
	w, _ := v.(string)
	folder, last, _ := strings.Cut(strings.TrimPrefix(w, r.host(w)), "/")
	switch _, address, ok := r.address(w); {
	case w == sessionNew:
		r.it.Session = Session{New: true}
	case last == sessionNew && shortName().MatchString(folder):
		r.it.Session = Session{New: true, Folder: folder}
	case ok && address != "":
		r.it.Session = Session{Address: address, Folder: folderOf(address)}
	default:
		r.it.Session = Session{Wrong: true}
		r.hold(noSession(fmt.Sprint(v)))
	}
}

// host is this host's name with its slash where w begins with it and a folder
// follows.
func (r *reader) host(w string) string {
	if name, rest, _ := strings.Cut(w, "/"); strings.Contains(rest, "/") && slices.Contains(r.hosts, name) {
		return name + "/"
	}
	return ""
}

// way reads the way and the fields that hang on it.
func (r *reader) way(t map[string]any) {
	if v, given := t[fieldWay]; given {
		r.it.Way, _ = v.(string)
	}
	way, ok := WayOf(r.it.Way)
	if !ok {
		var names []string
		for _, w := range Ways {
			names = append(names, w.Name)
		}
		r.hold(fmt.Errorf("way %s is not known: it is one of %s", strconv.Quote(fmt.Sprint(t[fieldWay])), strings.Join(names, ", ")))
		return
	}
	for _, name := range []string{fieldContent, fieldTiming} {
		_, given := t[name]
		f, takes := way.Takes(name)
		switch {
		case given && !takes:
			r.hold(fmt.Errorf("%s goes with way %s, not with %s", name, waysWith(func(w decl.DeliveryWay) bool { _, ok := w.Takes(name); return ok }), way.Name))
		case !given && f.Required:
			r.hold(fmt.Errorf("way %s needs %s", way.Name, name))
		}
	}
	if r.it.Session.New && way.New == "" {
		r.hold(newWith(way))
	}
	if v, given := t[fieldContent]; given {
		switch v {
		case contentFull:
		case contentLine:
			r.it.OneLine = true
		default:
			r.hold(fmt.Errorf("content %s is not known: it is %s or %s", strconv.Quote(fmt.Sprint(v)), contentFull, contentLine))
		}
	}
	if v, given := t[fieldTiming]; given {
		s, err := timing(v)
		if err != nil {
			r.hold(err)
		}
		r.it.Timing = s
	}
}

// waysWith names the ways that are so.
func waysWith(is func(decl.DeliveryWay) bool) string {
	var out []string
	for _, w := range Ways {
		if is(w) {
			out = append(out, w.Name)
		}
	}
	return strings.Join(out, " or ")
}

func timing(v any) (schedule.Schedule, error) {
	t, ok := v.(map[string]any)
	if !ok {
		return schedule.Schedule{}, errors.New(`timing is a table, such as {at = "18:00"} or {every = "30m"}`)
	}
	s, err := schedule.Read(t, schedule.At, schedule.Days, schedule.Every)
	switch {
	case err != nil:
		return s, fmt.Errorf("timing: %w", err)
	case s.Every > 0 && day%s.Every != 0:
		return s, errors.New(`timing: every divides a day, such as "30m" or "6h"`)
	}
	return s, nil
}
