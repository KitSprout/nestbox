package subscribe

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/textfmt"
)

// Facts are what the texts go by beside the lists.
type Facts struct {
	Host
	Zone *time.Location
	// Handling is how a session takes an extension's messages; for a folder PeersData says
	// that those of other sessions are information alone, for "" in every folder.
	Handling  func(extension string) string
	PeersData func(folder string) bool
	// SendersOnly says that the folder's sessions are told only how many messages there are
	// and from whom, whatever an item says.
	SendersOnly func(folder string) bool
	// Mode is a session's permission mode, Tokens what its context holds, 0 where that is
	// not known, and Line whether it takes a line of nestbox's.
	Mode   func(session string) string
	Tokens func(session string) int64
	Line   func(session string) Line
	// Opens are the folders whose services let in, for an item that begins turns there, what
	// other sessions send with Claude Code's own tools, and that have sessions which would
	// not take it else: the folder, or for "" those that go by the host's list.
	Opens func(folder string) []string
	// Waiting are the messages that wait and that an item brings in, by lists.Text.
	Waiting map[string]Waiting
}

// Line is whether a session takes nestbox's line: now, or from its service's next start on.
type Line struct{ Now, Later bool }

// Waiting are messages that wait.
type Waiting struct {
	lists.Waiting
	Now bool // each comes in at once
}

// edit is a list that is changed, read.
type edit struct {
	change.ListChange
	was, now items.List
	raw      []any // of now
}

// made is an item that a change puts in, or takes out, with the lists in which it does.
type made struct {
	item items.Item
	in   []edit
}

func (f Facts) edits(changed []change.ListChange) (out []edit) {
	for _, c := range changed {
		e := edit{ListChange: c, raw: lists.ItemsOf(c.Now)}
		e.was, e.now = f.read(c.Folder, lists.ItemsOf(c.Was)), f.read(c.Folder, e.raw)
		out = append(out, e)
	}
	return out
}

// differ are the items that the lists have since the change, and those they had before.
// One that comes to stand in front of others is among the first.
func differ(all []edit) (added, gone []made) {
	add := func(to []made, e edit, it items.Item) []made {
		for i, m := range to {
			if lists.Text(m.item.Written) == lists.Text(it.Written) {
				if last := m.in[len(m.in)-1]; last.Key != e.Key || last.Folder != e.Folder {
					to[i].in = append(m.in, e)
				}
				return to
			}
		}
		return append(to, made{it, []edit{e}})
	}
	has := func(l items.List, it items.Item) bool {
		return slices.ContainsFunc(l.Items, func(x items.Item) bool { return lists.Text(x.Written) == lists.Text(it.Written) })
	}
	for _, e := range all {
		var kept [2][]any
		for _, it := range e.now.Items {
			if has(e.was, it) {
				kept[0] = append(kept[0], it.Written)
			} else {
				added = add(added, e, it)
			}
		}
		for _, it := range e.was.Items {
			if has(e.now, it) {
				kept[1] = append(kept[1], it.Written)
			} else {
				gone = add(gone, e, it)
			}
		}
		for !equal(kept[0], kept[1]) {
			i := 0
			for i < len(kept[0]) && i < len(kept[1]) && lists.Text(kept[0][i]) == lists.Text(kept[1][i]) {
				i++
			}
			if i == len(kept[0]) { // one that stood there twice stands once
				break
			}
			x := kept[0][i]
			added = add(added, e, e.now.Items[indexOf(e.raw, x)])
			for k := range kept {
				if at := indexOf(kept[k][i:], x); at >= 0 {
					kept[k] = slices.Delete(slices.Clone(kept[k]), i+at, i+at+1)
				}
			}
			if len(kept[0]) != len(kept[1]) { // one stands there twice
				break
			}
		}
	}
	return added, gone
}

// Asked is the text by which the change of the lists is confirmed: short sentences, each
// only where it is true. None where it does not tell all that changes, as of an item that
// kept messages in the inbox and goes.
func (f Facts) Asked(changed []change.ListChange) []string {
	added, gone := differ(f.edits(changed))
	out := f.put(added, nil)
	taken, all := f.taken(gone, added)
	if !all {
		return nil
	}
	return append(append(out, taken...), f.returns(changed)...)
}

// returns names the folders that follow the host's list again.
func (f Facts) returns(changed []change.ListChange) (out []string) {
	for _, c := range changed {
		if c.Returns {
			out = append(out, f.who(c)+" follows defaults.deliver again.")
		}
	}
	return out
}

// put are the sentences on the items that are put in. Of one that does nothing idle, where
// it is given, says that in place of them.
func (f Facts) put(added []made, idle func(items.Item) string) []string {
	var blocks [][]string
	alone := map[string]bool{} // what is said of one item's messages
	for _, m := range added {
		of, own := f.of(m)
		if idle != nil {
			if why := idle(m.item); why != "" {
				of, own = []string{why}, 1
			}
		}
		blocks = append(blocks, of)
		for _, line := range of[:own] {
			alone[line] = true
		}
	}
	// What is the same for all stands once, below them.
	var common []string
	if len(blocks) > 1 {
		for _, line := range blocks[0][1:] {
			if !alone[line] && !slices.ContainsFunc(blocks, func(b []string) bool { return !slices.Contains(b[1:], line) }) {
				common = append(common, line)
			}
		}
	}
	var out []string
	for _, b := range blocks {
		for i, line := range b {
			if i == 0 || !slices.Contains(common, line) {
				out = append(out, line)
			}
		}
	}
	return append(out, common...)
}

// who is the folder of a list at the beginning of a sentence.
func (Facts) who(c change.ListChange) string {
	if c.Folder == "entry" {
		return "The entry"
	}
	return c.Folder
}

// comesAs is the way by which the messages of an item really come into its session: one
// that denies the box, or lets nestbox begin no turn, gets them with the user's next
// message there.
func (f Facts) comesAs(it items.Item) (as items.Item, line Line) {
	line = Line{Now: true}
	way, _ := items.WayOf(it.Way)
	if it.Session.Address == "" || !way.Turn {
		return it, line
	}
	line = f.Line(it.Session.Address)
	if !line.Now && !line.Later || it.Way == items.AskFirst && f.Mode(it.Session.Address) == modeDenies {
		it.Way, line.Now = items.NextTurn, true
	}
	return it, line
}

// The permission modes in which Claude Code denies the question's box, and in which a turn
// stops at a permission question.
const (
	modeDenies = "dontAsk"
	modeAsks   = "default"
)

// of are the sentences on an item that is put in; the first own of them are of its messages
// alone.
func (f Facts) of(m made) (out []string, own int) {
	it, line := f.comesAs(m.item)
	way, _ := items.WayOf(it.Way)
	out = []string{it.Statement()}
	if w := f.Waiting[lists.Text(m.item.Written)]; w.Messages > 0 && it.Way != items.Manual {
		out = append(out, waits(w, it.Way == items.Automatic && line.Now && w.Now, f.Zone))
	}
	if lost := f.lost(m); len(lost) > 0 {
		out = append(out, "They no longer come into "+and(lost)+".")
	}
	own = len(out)
	acts := false
	if it.Way != items.Manual && it.Way != items.AskFirst {
		var how string
		if how, acts = f.handled(it, m.in[0].Folder); how != "" {
			out = append(out, how)
		}
	}
	session := it.Session.Address
	switch {
	case !way.Alone:
	case it.Session.New:
		out = append(out, "Each new session uses usage.")
	case session == "":
		out = append(out, "Each turn uses usage and reads the whole context of its session.")
	default:
		now := ""
		if n := f.Tokens(session); n > 0 {
			now = " (" + textfmt.Count(n) + " now)"
		}
		out = append(out, "Each turn uses usage and reads the whole context of "+session+now+".")
		if acts && f.Mode(session) == modeAsks {
			out = append(out, session+" asks before it runs commands, so a turn can wait there for your answer.")
		}
	}
	if !line.Now {
		service := it.Session.Folder
		if service == "entry" {
			service = "the entry"
		}
		out = append(out, "Until "+service+" is restarted, they come in with your next message there.")
	}
	if way.Turn {
		folder := it.Session.Folder
		if folder == "" {
			folder = m.in[0].Folder
		}
		if opens := f.Opens(folder); len(opens) > 0 {
			for i, x := range opens {
				if x == "entry" {
					opens[i] = "the entry"
				}
			}
			out = append(out, "With this, messages that other sessions send with Claude Code's own tools come into the sessions of "+and(opens)+" that skip permission questions too.")
		}
	}
	return out, own
}

func waits(w Waiting, now bool, zone *time.Location) string {
	since := textfmt.Time(w.Oldest, zone)
	switch {
	case now && w.Messages == 1:
		return "1 is waiting and comes in now, from " + since + "."
	case now:
		return fmt.Sprintf("%d are waiting and come in now, the oldest from %s.", w.Messages, since)
	case w.Messages == 1:
		return "This includes 1 that is waiting, from " + since + "."
	}
	return fmt.Sprintf("This includes %d that are waiting, the oldest from %s.", w.Messages, since)
}

// lost are the other sessions into which messages of the item came until the change.
func (f Facts) lost(m made) (out []string) {
	for _, e := range m.in {
		for _, was := range e.was.Items {
			if !e.was.Meet(was, m.item, f.Carriers) {
				continue
			}
			if before := indexOf(e.raw, m.item.Written); before > 0 && slices.ContainsFunc(e.now.Items[:before], func(x items.Item) bool { return items.WithinMatch(x, was, f.Carriers) }) {
				continue // an item in front of it has them, as before or by a change of its own
			}
			s := was.Session.Address
			if was.Session.New {
				s = "a new session"
			}
			if s != "" && m.item.Replies() && indexOf(e.raw, was.Written) >= 0 {
				continue // the answers to that session still do
			}
			if s != "" && s != m.item.Session.Address && was.Way != items.Manual && !slices.Contains(out, s) {
				out = append(out, s)
			}
			if items.WithinMatch(was, m.item, f.Carriers) && (s == "" || was.Session.Folder == m.item.Session.Folder) {
				break // it decided for all of them
			}
		}
	}
	return out
}

// handled says what Claude does with the messages of the item, and whether it can act on
// one of them.
func (f Facts) handled(it items.Item, folder string) (says string, acts bool) {
	const (
		tells = "Claude tells you about them and does not act on them."
		does  = "Claude acts on what they ask for."
	)
	if it.Session.Folder != "" {
		folder = it.Session.Folder
	}
	if it.OneLine || f.SendersOnly(folder) {
		return "Claude is told only how many there are and from whom.", false
	}
	sessions, outside, anyone := it.Senders()
	peers := sessions && !f.PeersData(folder)
	var hows, by []string // how the extensions' messages are handled, and by whose words
	if outside && !anyone && !it.Replies() {
		for _, s := range it.From.Values {
			names := []string{s.Extension}
			if s.Target != "" {
				names = f.Carriers(s.Target)
			}
			for _, name := range names {
				if name == "" {
					continue
				}
				how := f.Handling(name)
				if !slices.Contains(hows, how) {
					hows = append(hows, how)
				}
				if how == extension.HandlingTask && !slices.Contains(by, name) {
					by = append(by, name)
				}
			}
		}
	}
	data := !slices.ContainsFunc(hows, func(h string) bool { return h != extension.HandlingData }) // also where no extension is known
	switch {
	case it.Replies() && !peers, !anyone && data && !peers:
		return tells, false
	case it.Replies() && outside:
		return "Claude acts on what sessions ask for; it only tells you about other replies.", true
	case !outside, !anyone && peers == sessions && len(hows) == 1 && hows[0] == extension.HandlingRequest:
		return does, true
	case !sessions && len(hows) == 1 && len(by) == 1:
		return "Claude handles them as you wrote for " + by[0] + ".", true
	case !sessions:
		return "Claude handles them as set for each extension.", true
	case peers:
		return "Claude acts on what sessions ask for; extensions' messages are handled as set for each.", true
	}
	return "Claude only tells you about what sessions send; extensions' messages are handled as set for each.", true
}

// taken are the sentences on the items that are taken out, and by which item their
// messages come in then; all is false where one of them cannot be told so.
func (f Facts) taken(gone, added []made) (out []string, all bool) {
	say := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, m := range gone {
		it := m.item
		for _, e := range m.in {
			if slices.ContainsFunc(added, func(a made) bool {
				return items.Match(a.item.Written) == items.Match(it.Written) && (a.item.Session == it.Session || a.item.Session.Named() && it.Session.Named()) && slices.ContainsFunc(a.in, func(x edit) bool { return x.Key == e.Key && x.Folder == e.Folder })
			}) {
				continue // that one's sentences tell of it
			}
			if it.Way == items.Manual {
				return nil, false
			}
			into := it.Session.Address
			switch {
			case into != "":
			case it.Session.Named():
				return nil, false
			default:
				into = "the session each is for"
			}
			say(capital(it.Who(true)) + " no longer come into " + into + " by themselves.")
			for _, next := range e.now.Items {
				if !e.now.Meet(next, it, f.Carriers) {
					continue
				}
				if next.Way != items.Manual && !slices.ContainsFunc(added, func(a made) bool { return lists.Text(a.item.Written) == lists.Text(next.Written) }) {
					as, _ := f.comesAs(next)
					say("By the next item, " + lower(as.Statement()))
				}
				break
			}
		}
	}
	return out, true
}

// Done is what is true once the change was made: which messages come where.
func (f Facts) Done(changed []change.ListChange) []string {
	added, gone := differ(f.edits(changed))
	var out []string
	for _, m := range added {
		it, _ := f.comesAs(m.item)
		into := it.Session.Address
		if into == "" {
			into = "the session each is for"
		}
		text := it.Statement()
		if it.Way != items.Manual && !it.Session.New {
			text = capital(it.Who(true)) + " come into " + into + "."
		}
		if lost := f.lost(m); len(lost) > 0 {
			text = strings.TrimSuffix(text, ".") + "; until now " + and(lost) + " got them."
		}
		if w := f.Waiting[lists.Text(m.item.Written)]; w.Messages > 0 && it.Way != items.Manual {
			if w.Now {
				text += fmt.Sprintf(" %d %s in now.", w.Messages, verb(w.Messages, "comes", "come"))
			} else {
				text += fmt.Sprintf(" %d that %s waiting %s in so.", w.Messages, verb(w.Messages, "is", "are"), verb(w.Messages, "comes", "come"))
			}
		}
		out = append(out, text)
	}
	taken, _ := f.taken(gone, added)
	return append(out, taken...)
}

// More are the items of the change and the lists they go into, or are taken out of: made says
// that it was made.
func (f Facts) More(changed []change.ListChange, done bool) []string {
	puts, takes, gets, follows := "Puts into %s as item %d: %s.", "Takes out of %s: %s.", " gets a list of its own and no longer follows defaults.deliver.", " follows defaults.deliver again."
	if done {
		puts, takes, gets = "Set in %s as item %d: %s.", "Taken out of %s: %s.", " has a list of its own now and no longer follows defaults.deliver."
	}
	var out []string
	where := func(e edit) string {
		if e.Folder == "" {
			return e.Key + ", which counts for the whole host,"
		}
		if e.Folder == "entry" {
			return e.Key
		}
		return e.Key + " of " + e.Folder
	}
	var all []edit
	for _, e := range f.edits(changed) {
		if e.Returns {
			out = append(out, f.who(e.ListChange)+follows)
		} else {
			all = append(all, e)
		}
	}
	added, gone := differ(all)
	for _, m := range added {
		for _, e := range m.in {
			out = append(out, fmt.Sprintf(puts, where(e), indexOf(e.raw, m.item.Written)+1, Words(m.item)))
		}
	}
	for _, m := range gone {
		for _, e := range m.in {
			out = append(out, fmt.Sprintf(takes, strings.TrimSuffix(where(e), ","), Words(m.item)))
		}
	}
	for _, e := range all {
		if e.Leaves {
			out = append(out, f.who(e.ListChange)+gets)
		}
	}
	return out
}

func verb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func and(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return names[0]
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }
func lower(s string) string {
	if strings.HasPrefix(s, "Messages") || strings.HasPrefix(s, "Replies") {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}
