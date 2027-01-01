package extapi

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/manifest"
	"nestbox/internal/settings"
)

// The fields of an item that the menu of an extension has rows for.
const (
	fieldWay     = "way"
	fieldTiming  = "timing"
	fieldSession = "session"
)

// differs is shown where the lists do not have the same. It cannot be chosen.
const differs = "differs by folder"

// namesOnly says whether an item's from names address, and gives
// the item without it: nil when it named nothing else.
func namesOnly(item any, address string) (names bool, without any) {
	t, ok := item.(map[string]any)
	if !ok {
		return false, item
	}
	switch from := t["from"].(type) {
	case string:
		if from != address {
			return false, item
		}
		return true, nil
	case []any:
		rest := slices.DeleteFunc(slices.Clone(from), func(v any) bool { return v == address })
		switch len(rest) {
		case len(from):
			return false, item
		case 0:
			return true, nil
		}
		out := maps.Clone(t)
		out["from"] = rest
		return true, out
	}
	return false, item
}

// carried is how an extension's messages come in by the lists.
type carried struct {
	name  string
	set   *settings.Set
	hosts []string // the names that this host has and had
}

// deliveryOp answers how an extension's messages come in and which
// settings make that as asked; it changes nothing.
func (s *service) deliveryOp(call *core.Call) {
	var a extform.DeliveryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if manifest.CheckName(a.Extension) != nil {
		badArgs(call, "%q is not an extension's name.", a.Extension)
		return
	}
	known, sessions, err := s.side.Nameable()
	if err != nil {
		call.FailErr(err)
		return
	}
	d := carried{a.Extension, s.c.Settings(), known.Hosts}
	reply := extform.DeliveryReply{Edits: []extform.DeliveryEdit{}}
	if a.Shown != nil {
		if err := d.check(*a.Shown); err != nil {
			badArgs(call, "The messages cannot come in so: %s.", err)
			return
		}
	}
	switch {
	case len(a.Had) == 0: // it sends nowhere yet: what the lists do follows the folders that are ticked
		reply.Shown = d.present(a.Folders, false)
		if a.Shown != nil {
			shown := *a.Shown
			if f := folderOf(shown.Session); f != "" && !slices.Contains(a.Folders, f) { // it sends there no more
				shown.Picked = slices.DeleteFunc(slices.Clone(shown.Picked), func(field string) bool { return field == fieldSession })
			}
			reply.Shown = over(reply.Shown, shown)
		}
	case a.Shown != nil:
		reply.Shown = *a.Shown
	default:
		reply.Shown = d.present(slices.DeleteFunc(slices.Clone(a.Folders), func(f string) bool { return !slices.Contains(a.Had, f) }), true)
	}
	if f := folderOf(reply.Shown.Session); f != "" && !slices.Contains(a.Folders, f) && slices.Contains(reply.Shown.Picked, fieldSession) {
		reply.Shown.Session = "" // it was picked, and it sends there no more
	}
	if a.Do != nil {
		if next, err := d.pick(reply.Shown, *a.Do, a.Folders, known); err != nil {
			reply.Refused = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
		} else {
			reply.Shown = next
		}
	}
	if err := d.check(reply.Shown); err != nil {
		badArgs(call, "The messages cannot come in so: %s.", err)
		return
	}
	o := items.Offer{Sessions: slices.DeleteFunc(sessions, func(c decl.ListChoice) bool { return !slices.Contains(a.Folders, folderOf(c.Value)) })}
	if known.New && len(a.Folders) > 0 {
		o.New = items.NewSessions(a.Folders, "")
	}
	reply.Rows = d.rows(reply.Shown, o)
	reply.Edits, reply.Own = d.edits(reply.Shown, a.Folders, a.Had)
	for _, f := range a.Folders {
		if _, has := lists.Own(d.set, f); !has && !slices.Contains(reply.Own, f) {
			reply.Follow = append(reply.Follow, f)
		}
	}
	says := reply.Edits
	if len(a.Had) == 0 {
		says = append(slices.Clone(says), d.asTheyAre(a.Folders, reply.Edits)...)
	}
	reply.Says = append(s.side.ListsSay(says), s.modes(d, reply.Shown, a.Folders, len(a.Had) == 0)...)
	call.Reply(reply)
}

// asTheyAre are the lists of the folders that stay as they are and bring the messages in, each
// with the item that does so written for the extension alone: what is said of that holds.
func (d carried) asTheyAre(folders []string, edits []extform.DeliveryEdit) (out []extform.DeliveryEdit) {
	for _, f := range folders {
		e := extform.DeliveryEdit{Key: lists.KeyFolder.Name(), Folder: f}
		if f == core.EntryFolder {
			e.Key, e.Folder = lists.KeyEntry.Name(), ""
		}
		if slices.ContainsFunc(edits, func(x extform.DeliveryEdit) bool { return x.Key == e.Key && x.Folder == e.Folder }) {
			continue
		}
		now := lists.Effective(d.set, f)
		i := d.deciding(f, now)
		if i < 0 || d.read(f, now)[i].Way == items.Manual {
			continue
		}
		it := map[string]any{fieldWay: now[i]} // a way alone is written as a word
		if t, ok := now[i].(map[string]any); ok {
			it = maps.Clone(t)
		}
		it["from"] = extform.Address(d.name)
		e.Value = lists.KeyDefaults.Text(append([]any{it}, now...))
		out = append(out, e)
	}
	return out
}

// modes says where the permission mode of the folders' sessions stops a turn of its own,
// or denies the question, while no session is named whose own mode would say so. At an add
// each folder goes by what comes of it there.
func (s *service) modes(d carried, shown extform.DeliveryShown, folders []string, adds bool) (out []string) {
	if shown.Session != "" && !adds {
		return nil
	}
	var stops, denies []string
	var stop, deny string
	for _, f := range folders {
		word := shown.Way
		if adds {
			is := d.wayIn(f, lists.Effective(d.set, f))
			if slices.Contains(shown.Picked, fieldSession) {
				is.Session = ""
				if inList(shown.Session, f) {
					is.Session = shown.Session
				}
			}
			if is.Session != "" {
				continue
			}
			if !slices.Contains(shown.Picked, fieldWay) {
				word = is.Way
			}
		}
		way, _ := items.WayOf(word)
		switch mode := core.WayOf(s.c, f).Mode(f, ""); {
		case way.Turn && way.Alone && mode.Stops:
			stops, stop = append(stops, f), mode.Word
		case way.Turn && !way.Alone && mode.Denies:
			denies, deny = append(denies, f), mode.Word
		}
	}
	if len(stops) > 0 {
		out = append(out, "The sessions of "+strings.Join(stops, ", ")+" start in the mode "+stop+", where a turn of its own stops at the first permission question.")
	}
	if len(denies) > 0 {
		out = append(out, "The sessions of "+strings.Join(denies, ", ")+" start in the mode "+deny+", which denies the question: there the messages come in when you next speak.")
	}
	return out
}

// folderOf is the folder of a session as an item names it; "" for a new one in the message's
// own folder.
func folderOf(session string) string {
	f, _, _ := strings.Cut(session, "/")
	if f == session {
		return ""
	}
	return f
}

// inList says whether the list of a folder, "" for the host's, can have an item that names
// the session.
func inList(session, list string) bool {
	f := folderOf(session)
	return list == "" || f == "" || f == list
}

// opens says whether an item of the way can name the session.
func opens(way, session string) bool {
	w, _ := items.WayOf(way)
	return w.New != "" || session != "new" && !strings.HasSuffix(session, "/new")
}

func (d carried) read(list string, raw []any) []items.Item {
	return items.Read(list, raw, d.hosts).Items
}

// deciding is the index of the item that decides for the extension's messages in the
// list; -1 for none. Its replies are left aside: it answers what a session sent it.
func (d carried) deciding(list string, raw []any) int {
	l := items.Read(list, raw, d.hosts)
	return l.Decides(items.Message{From: items.Sender{Extension: d.name}, Folder: list})
}

// wayIn is how the extension's messages come in by the list of a folder, "" for the host's.
func (d carried) wayIn(list string, raw []any) extform.DeliveryWay {
	i := d.deciding(list, raw)
	if i < 0 {
		return extform.DeliveryWay{Way: items.Manual}
	}
	it := d.read(list, raw)[i]
	out := extform.DeliveryWay{Way: it.Way, Session: it.Session.Text()}
	if it.Way == items.Scheduled {
		t, _ := raw[i].(map[string]any)
		out.Timing, _ = t[fieldTiming].(map[string]any)
	}
	if it.Way == items.Manual {
		out.Session = ""
	}
	return out
}

// Ways is how the messages of the extension name come in by the lists of the folders and,
// under "", by the host's, where those of no folder are looked up: manual where no item
// decides for them. A session is named by its whole address.
func Ways(c core.Core, name string, folders []string) map[string]extform.DeliveryWay {
	d := carried{name, c.Settings(), core.Hosts(c)}
	out := map[string]extform.DeliveryWay{}
	for _, list := range append([]string{""}, folders...) {
		w := d.wayIn(list, lists.Effective(d.set, list))
		if folderOf(w.Session) != "" && opens(items.NextTurn, w.Session) {
			w.Session = c.Host() + "/" + w.Session
		}
		out[list] = w
	}
	return out
}

func sameTime(a, b map[string]any) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	x, errX := items.Timing(a)
	y, errY := items.Timing(b)
	return errX == nil && errY == nil && reflect.DeepEqual(x, y)
}

// present is how they come in by the lists of the folders, and with withHost by the host's
// too, where those of no folder are looked up: a field that is not the same in all differs. A
// session holds for the host's list and its own folder's.
func (d carried) present(folders []string, withHost bool) extform.DeliveryShown {
	out := extform.DeliveryShown{DeliveryWay: extform.DeliveryWay{Way: items.Manual}}
	if len(folders) == 0 {
		return out
	}
	of := map[string]extform.DeliveryWay{}
	if withHost {
		of[""] = d.wayIn("", lists.Effective(d.set, ""))
	}
	for _, f := range folders {
		of[f] = d.wayIn(f, lists.Effective(d.set, f))
	}
	all := slices.Sorted(maps.Keys(of))
	out.DeliveryWay = extform.DeliveryWay{Way: of[all[0]].Way}
	for _, l := range all {
		if of[l].Way != out.Way {
			out.Way, out.Differs = "", []string{fieldWay}
			break
		}
	}
	timed := slices.DeleteFunc(slices.Clone(all), func(l string) bool { return of[l].Way != items.Scheduled })
	if len(timed) > 0 {
		out.Timing = of[timed[0]].Timing
		if slices.ContainsFunc(timed, func(l string) bool { return !sameTime(of[l].Timing, out.Timing) }) {
			out.Timing, out.Differs = nil, append(out.Differs, fieldTiming)
		}
	}
	for _, l := range all { // the one that is named
		out.Session = of[l].Session
		if out.Session != "" {
			break
		}
	}
	for _, l := range all {
		want := out.Session
		if !inList(out.Session, l) || of[l].Way == items.Manual {
			want = ""
		}
		if of[l].Session != want {
			out.Session, out.Differs = "", append(out.Differs, fieldSession)
			break
		}
	}
	return out
}

// over is now, what the lists do, with the rows that were picked in the menu as they were
// picked. One that the way does not take any more is picked no longer.
func over(now, shown extform.DeliveryShown) extform.DeliveryShown {
	picked := func(field string) bool { return slices.Contains(shown.Picked, field) }
	settled := func(field string) {
		now.Differs = slices.DeleteFunc(now.Differs, func(f string) bool { return f == field })
	}
	for _, field := range shown.Picked {
		switch settled(field); field {
		case fieldWay:
			now.Way = shown.Way
		case fieldTiming:
			now.Timing = shown.Timing
		case fieldSession:
			now.Session = shown.Session
		}
	}
	now.Picked = slices.Clone(shown.Picked)
	if slices.Contains(now.Differs, fieldWay) {
		return now
	}
	drop := func(field string) {
		settled(field)
		now.Picked = slices.DeleteFunc(now.Picked, func(f string) bool { return f == field })
	}
	switch {
	case now.Way != items.Scheduled:
		now.Timing = nil
		drop(fieldTiming)
	case len(now.Timing) == 0 && !slices.Contains(now.Differs, fieldTiming):
		if now.Timing = shown.Timing; len(now.Timing) == 0 {
			now.Timing = map[string]any{"every": "30m"}
		}
	}
	if now.Way == items.Manual {
		now.Session = ""
		drop(fieldSession)
	} else if !picked(fieldSession) && !opens(now.Way, now.Session) {
		now.Session = ""
	}
	return now
}

// item is an item for the extension that has what is given; a way "" is left out.
func (d carried) item(w extform.DeliveryWay) map[string]any {
	t := map[string]any{"from": extform.Address(d.name)}
	if w.Way != "" {
		t[fieldWay] = w.Way
	}
	if len(w.Timing) > 0 {
		t[fieldTiming] = w.Timing
	}
	if w.Session != "" {
		t[fieldSession] = w.Session
	}
	return t
}

// check says why what is shown is none that an item can have.
func (d carried) check(s extform.DeliveryShown) error {
	w := s.DeliveryWay
	if slices.Contains(s.Differs, fieldWay) {
		return nil // its fields are those of several ways
	}
	if slices.Contains(s.Differs, fieldTiming) {
		w.Timing = map[string]any{"every": "30m"}
	}
	return items.Check("", d.item(extform.DeliveryWay{Way: w.Way, Timing: w.Timing}), items.Known{})
}

// pick is what is shown with one field picked in its row.
func (d carried) pick(s extform.DeliveryShown, do decl.ListDo, folders []string, k items.Known) (extform.DeliveryShown, error) {
	if !slices.Contains([]string{fieldWay, fieldTiming, fieldSession}, do.Field) {
		return s, fmt.Errorf("the menu has no row %q", do.Field)
	}
	t, err := items.With(d.item(s.DeliveryWay), do.Field, do.Values, d.hosts)
	if err != nil {
		return s, err
	}
	next := extform.DeliveryShown{Picked: slices.Clone(s.Picked)}
	next.Way, _ = t[fieldWay].(string)
	next.Timing, _ = t[fieldTiming].(map[string]any)
	next.Session, _ = t[fieldSession].(string)
	if do.Field == fieldSession && next.Session != "" {
		if err := items.CheckNamed("", t, k); err != nil {
			return s, err
		}
		next.Session = items.SessionIn(t, d.hosts)
		if f := folderOf(next.Session); f != "" && !slices.Contains(folders, f) {
			return s, fmt.Errorf("%s may not send messages to %s", d.name, f)
		}
	}
	if next.Way == items.Manual {
		next.Session = ""
	}
	if do.Field == fieldTiming {
		if _, err := items.Timing(next.Timing); err != nil {
			return s, err
		}
	}
	next.Differs = slices.DeleteFunc(slices.Clone(s.Differs), func(f string) bool {
		return f == do.Field || do.Field == fieldWay && (f == fieldTiming && next.Way != items.Scheduled || f == fieldSession && next.Way == items.Manual)
	})
	if slices.Contains(next.Differs, fieldTiming) {
		next.Timing = nil
	}
	if !slices.Contains(next.Picked, do.Field) {
		next.Picked = append(next.Picked, do.Field)
	}
	return next, nil
}

// rows are the rows of the menu, each only where a list has a way that takes its field.
func (d carried) rows(s extform.DeliveryShown, o items.Offer) []decl.ListRow {
	w := s.DeliveryWay
	if w.Way == items.Scheduled && len(w.Timing) == 0 { // it differs
		w.Timing = map[string]any{"every": "30m"}
	}
	it := d.read("", []any{d.item(w)})[0]
	in := func(field string, r decl.ListRow) decl.ListRow {
		if slices.Contains(s.Differs, field) {
			r.Value, r.Chosen = differs, nil
		}
		return r
	}
	out := []decl.ListRow{in(fieldWay, it.WayRow())}
	timed, named := s.Way == items.Scheduled, s.Way != items.Manual
	if slices.Contains(s.Differs, fieldWay) {
		timed, named = len(s.Timing) > 0 || slices.Contains(s.Differs, fieldTiming), true
	}
	if timed {
		if t, err := items.Timing(s.Timing); err == nil {
			it.Timing = t
		}
		out = append(out, in(fieldTiming, it.TimingRow()))
	}
	if named {
		out = append(out, in(fieldSession, it.SessionRow(o)))
	}
	return out
}

// edits are the lists as what is shown asks, and the folders that get one of their own:
// what was picked goes into every list, and that of a folder newly chosen beside others gets
// all that is shown. At an add nothing else is written: it goes by the lists as they are.
func (d carried) edits(s extform.DeliveryShown, folders, had []string) (edits []extform.DeliveryEdit, own []string) {
	edits = []extform.DeliveryEdit{}
	host := lists.Effective(d.set, "") // as it is to be, once it was looked at
	change := func(list string, sends, isNew bool) {
		now := lists.Effective(d.set, list)
		next, changed := now, false
		if sends {
			next, changed = d.placed(list, now, s, isNew)
		} else {
			next, changed = d.without(now)
		}
		_, has := lists.Own(d.set, list)
		switch {
		case list == "":
			host = next
		case !has && sends:
			// It follows the host's list, and goes on doing so where that does the same there.
			changed = !d.serves(list, next, host)
		}
		if !changed {
			return
		}
		e := extform.DeliveryEdit{Key: lists.KeyFolder.Name(), Folder: list, Value: lists.KeyDefaults.Text(next)}
		switch list {
		case "":
			e.Key = lists.KeyDefaults.Name()
		case core.EntryFolder:
			e.Key, e.Folder = lists.KeyEntry.Name(), ""
		}
		edits = append(edits, e)
		if !has {
			own = append(own, list)
		}
	}
	if len(folders) > 0 {
		change("", true, false)
	} else if len(had) > 0 { // it sends nowhere any more
		change("", false, false)
	}
	for i, f := range append([]string{core.EntryFolder}, d.set.Folders()...) {
		if i > 0 && f == core.EntryFolder {
			continue // the entry listed among the folders
		}
		sends, sent := slices.Contains(folders, f), slices.Contains(had, f)
		if _, has := lists.Own(d.set, f); sends || sent && has {
			change(f, sends, !sent && len(had) > 0)
		}
	}
	return edits, own
}

// serves says that the host's list does with the extension's messages of the folder what
// the list own would.
func (d carried) serves(folder string, own, host []any) bool {
	names := func(raw []any) (n int) { // the extension's own items that can be for the folder
		for i, it := range d.read("", raw) {
			if is, _ := namesOnly(raw[i], extform.Address(d.name)); is && (it.Session.Folder == "" || it.Session.Folder == folder) {
				n++
			}
		}
		return n
	}
	want, has := d.wayIn(folder, own), d.wayIn(folder, host)
	return want.Way == has.Way && want.Session == has.Session && sameTime(want.Timing, has.Timing) && names(host) >= names(own)
}

// without is the list without the extension, and whether that is another one.
func (d carried) without(now []any) (next []any, changed bool) {
	next = []any{}
	for _, it := range now {
		if _, rest := namesOnly(it, extform.Address(d.name)); rest != nil {
			next = append(next, rest)
		}
	}
	return next, !same(now, next)
}

func same(a, b []any) bool {
	return slices.EqualFunc(a, b, func(x, y any) bool { return lists.Text(x) == lists.Text(y) })
}

// placed is the list with the extension's messages coming in as what is shown asks, and
// whether it is another one. Each item for the extension alone is changed where it stands,
// its other fields kept; the extension is taken out of an item that names others too, which
// one of its own goes before. Where these leave some of its messages out, a new item goes
// before the first that would take them, since the first decides. For manual, where no
// other item would bring its messages in, it has none. isNew: the list gets all that is
// shown and not only what was picked, unless it has an item for the extension or the way
// shown differs.
func (d carried) placed(list string, now []any, s extform.DeliveryShown, isNew bool) (next []any, changed bool) {
	address := extform.Address(d.name)
	has := slices.ContainsFunc(now, func(it any) bool { names, _ := namesOnly(it, address); return names })
	isNew = isNew && !slices.Contains(s.Differs, fieldWay)
	give := func(field string) bool {
		return slices.Contains(s.Picked, field) || isNew && !has && !slices.Contains(s.Differs, field)
	}
	was := d.wayIn(list, now)
	want := was
	if give(fieldWay) {
		want.Way = s.Way
	}
	switch {
	case want.Way != items.Scheduled:
		want.Timing = nil
	case give(fieldTiming), len(want.Timing) == 0 && len(s.Timing) > 0:
		want.Timing = s.Timing
	case len(want.Timing) == 0:
		want.Timing = map[string]any{"every": "30m"}
	}
	// A list by which nothing came in so far gets the session that is shown, with the way.
	if picked := give; was.Way == items.Manual && want.Way != items.Manual && !slices.Contains(s.Differs, fieldSession) {
		give = func(field string) bool { return field == fieldSession || picked(field) }
	}
	if give(fieldSession) {
		want.Session = ""
		if inList(s.Session, list) && opens(want.Way, s.Session) {
			want.Session = s.Session
		}
	} else if i := d.deciding(list, now); i >= 0 && want.Session == "" { // it is not taken from the session that has it
		want.Session = d.read(list, now)[i].Session.Text()
	}
	if !opens(want.Way, want.Session) {
		want.Session = ""
	}
	asWanted := func(w extform.DeliveryWay) bool {
		return w.Way == want.Way && sameTime(w.Timing, want.Timing) && (w.Session == want.Session || want.Way == items.Manual)
	}
	if asWanted(was) {
		return now, false
	}
	next = []any{}
	for _, it := range now {
		names, rest := namesOnly(it, address)
		if names && want.Way != items.Manual {
			next = append(next, d.changed(it, want, give))
		}
		if rest != nil {
			next = append(next, rest)
		}
	}
	next = d.once(next)
	if !asWanted(d.wayIn(list, next)) {
		at := d.deciding(list, next)
		if at < 0 {
			at = len(next)
		}
		w := want
		if w.Way == items.Manual {
			w.Session = ""
		}
		next = d.once(slices.Insert(next, at, any(d.item(w))))
	}
	return next, !same(now, next)
}

// once is the list without a second item for the extension alone that is the same as one
// before it, which could never decide.
func (d carried) once(list []any) []any {
	seen := map[string]bool{}
	return slices.DeleteFunc(slices.Clone(list), func(it any) bool {
		names, rest := namesOnly(it, extform.Address(d.name))
		if !names || rest != nil {
			return false
		}
		text := lists.Text(it)
		defer func() { seen[text] = true }()
		return seen[text]
	})
}

// changed is a copy of the item, for the extension alone, with the fields of want that were
// given; its others stay where the way takes them.
func (d carried) changed(item any, want extform.DeliveryWay, give func(string) bool) map[string]any {
	t := maps.Clone(item.(map[string]any))
	t["from"] = extform.Address(d.name)
	it := d.read("", []any{t})[0]
	if give(fieldWay) && it.Way != want.Way {
		t, _ = items.With(t, fieldWay, []string{want.Way}, d.hosts)
	}
	if t[fieldWay] == items.Scheduled && (give(fieldTiming) || it.Way != items.Scheduled) {
		t[fieldTiming] = want.Timing
	}
	if replies := it.Kinds.Given && !slices.Contains(it.Kinds.Values, items.KindMessage); give(fieldSession) && !replies { // a reply goes to who asked
		delete(t, fieldSession)
		if way, _ := t[fieldWay].(string); want.Session != "" && way != items.Manual && opens(way, want.Session) {
			t[fieldSession] = want.Session
		}
	}
	return t
}

// Removed are the settings without the items that name an extension which is gone.
func Removed(set *settings.Set, name string) (edits []extform.DeliveryEdit) {
	edits, _ = carried{name: name, set: set}.edits(extform.DeliveryShown{}, nil, append([]string{core.EntryFolder}, set.Folders()...))
	return edits
}
