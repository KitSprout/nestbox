package settings

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The lists of what comes into the sessions. In the first form every item that
// matched a message counted, a word or a table; in the next one the first item that
// matches decides.

// The keys of these lists as the first form named them.
const (
	wasDefaultList = "defaults.subscribe"
	wasEntryList   = "entry.subscribe"
	wasFolderList  = "folder.subscribe"
	wasAskAfter    = "inbox.waiting_notice_after"
	wasClaimWarn   = "inbox.claim_warn_after"
)

const (
	entryFolder  = "entry"
	eventsNotice = "events.notice"
)

// Former is a host whose settings are brought to the next form. A list of what comes
// into a folder's sessions depends on more of the host than its own text; the zero
// value beside Form knows nothing of that.
type Former struct {
	Form int
	// Asks says that the user was asked about messages that waited.
	Asks bool
	// Sender is the name that a sender in a list has now, "" for one that nobody
	// knows; nil keeps every name.
	Sender func(name string) string
	// Default is the host's own list, which counts where a folder has none, and Own
	// are the lists that sessions had beside their folder's.
	Default []any
	Own     []OwnList
	// Notice are the settings of the notice of events, which takes the place of the
	// items for events; nil for none.
	Notice []Field
}

// OwnList is what a session had come into it beside its folder's list. Session is its
// address without the host.
type OwnList struct {
	Folder, Session string
	Items           []any
}

// Values is w for a value that stands alone, as a recorded change holds it: what the
// sessions had is no part of it.
func (w Former) Values() Former {
	w.Default, w.Own, w.Notice = nil, nil, nil
	return w
}

// asksIn says whether the host's settings of the first form had the user asked.
func asksIn(doc map[string]any) bool {
	v, ok := lookupPath(doc, wasAskAfter)
	return ok && v != offText
}

// listItem is one item of such a list on its way to the next form.
type listItem struct {
	from, kind, label []string // which messages it is for; nil: any
	line              bool     // one line about them, not the messages
	session           string
}

func (it listItem) narrow() bool {
	return it.from != nil || it.kind != nil || it.label != nil || it.session != ""
}

// covers says that it takes every message that o does.
func (it listItem) covers(o listItem) bool {
	all := func(mine, other []string, same func(a, b string) bool) bool {
		return mine == nil || other != nil && !slices.ContainsFunc(other, func(b string) bool {
			return !slices.ContainsFunc(mine, func(a string) bool { return same(a, b) })
		})
	}
	is := func(a, b string) bool { return a == b }
	return all(it.from, o.from, func(a, b string) bool { return a == b || !strings.Contains(a, ":") && a == folderIn(b) }) &&
		(len(it.kind) == 2 || all(it.kind, o.kind, is)) && all(it.label, o.label, is) && (it.session == "" || it.session == o.session)
}

// folderIn is the folder of a session's address, with the host before it or without;
// "" for any other name.
func folderIn(name string) string {
	parts := strings.Split(name, "/")
	if n := len(parts); n == 2 || n == 3 {
		if _, err := strconv.Atoi(parts[n-1]); err == nil {
			return parts[n-2]
		}
	}
	return ""
}

func (it listItem) table(asks bool) map[string]any {
	t := map[string]any{"way": "next_turn"}
	switch {
	case it.line:
		t["content"] = "one_line"
	case asks:
		t["way"] = "ask_first"
	}
	for name, l := range map[string][]string{"from": it.from, "kind": it.kind, "label": it.label} {
		switch {
		case len(l) == 1:
			t[name] = l[0]
		case l != nil:
			t[name] = toAnyList(l)
		}
	}
	if it.session != "" {
		t["session"] = it.session
	}
	return t
}

// ofEvents says whether an item of the first form brought in events, and which: nil
// for every one. One that names no kind did, beside the messages.
func ofEvents(item any) (codes []string, is bool) {
	t, ok := given(item).(map[string]any)
	if !ok {
		return nil, item == "events"
	}
	if t["from"] != nil || t["label"] != nil { // an event has neither
		return nil, false
	}
	kinds := textsOf(t["kind"])
	return textsOf(t["code"]), kinds == nil || slices.Contains(kinds, "event")
}

// given is an item without its empty lists, which narrowed nothing.
func given(item any) any {
	t, ok := item.(map[string]any)
	if !ok {
		return item
	}
	t = maps.Clone(t)
	maps.DeleteFunc(t, func(_ string, v any) bool { l, is := v.([]any); return is && len(l) == 0 })
	return t
}

// textsOf is a field that holds one text or a list of them; nil where it is not there.
func textsOf(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, _ := e.(string)
			out = append(out, s)
		}
		return out
	}
	return nil
}

// timeGone says that the times of an item count no more.
func timeGone(at []string) string {
	what := "the time " + placesText(at) + " no longer counts, and messages no longer wait for it"
	if len(at) > 1 {
		what = "the times " + placesText(at) + " no longer count, and messages no longer wait for them"
	}
	return what + ". Only the way scheduled has a time now; it starts a turn without you"
}

// messagesOf are the items that the first form's list had for messages, what of the
// list could not be kept, and whether it had the word for the messages sent to a
// session itself.
func (w Former) messagesOf(raw []any, session string) (out []listItem, direct bool, lost []string) {
	for _, item := range raw {
		it := listItem{session: session}
		t, isTable := given(item).(map[string]any)
		if at := textsOf(t["at"]); at != nil {
			lost = append(lost, timeGone(at))
		}
		switch {
		case item == "direct":
			direct = true
			if session != "" {
				continue
			}
		case item == "messages":
		case !isTable:
			continue // the word events, or what no version took
		default:
			if t["code"] != nil {
				continue
			}
			if it.kind = textsOf(t["kind"]); it.kind != nil {
				if it.kind = slices.DeleteFunc(it.kind, func(k string) bool { return k == "event" }); len(it.kind) == 0 {
					continue
				}
			}
			it.label, it.line = textsOf(t["label"]), t["do"] == "notice"
			if from := textsOf(t["from"]); from != nil {
				it.from = []string{}
				for _, name := range from {
					now := name
					if w.Sender != nil {
						now = w.Sender(name)
					}
					if now == "" {
						lost = append(lost, "the sender "+name+" is left out, since nestbox knows no such session or folder")
						continue
					}
					it.from = append(it.from, now)
				}
				if len(it.from) == 0 && len(from) > 0 {
					continue
				}
			}
		}
		out = append(out, it)
	}
	return out, direct, lost
}

// list is a list of the first form as the next one has it. folder, "" for the host's
// and for one that stands alone, says whose sessions' own items go into it.
func (w Former) list(raw []any, folder string) (now []any, lost []string) {
	items, _, lost := w.messagesOf(raw, "")
	var own []listItem
	for _, o := range w.Own {
		if o.Folder != folder || folder == "" {
			continue
		}
		mine, direct, more := w.messagesOf(o.Items, o.Session)
		own, lost = append(own, mine...), append(lost, more...)
		if direct && !slices.ContainsFunc(items, func(it listItem) bool { return !it.narrow() }) {
			items = append(items, listItem{})
		}
	}
	items = append(own, items...)
	// Any item that gave the whole message won over one that gave a line.
	slices.SortStableFunc(items, func(a, b listItem) int {
		rank := func(it listItem) int {
			r := 0
			if it.line {
				r = 2
			}
			if !it.narrow() {
				r++
			}
			return r
		}
		return rank(a) - rank(b)
	})
	now = []any{}
	var kept []listItem
	for _, it := range items {
		if slices.ContainsFunc(kept, func(k listItem) bool { return k.covers(it) }) {
			continue
		}
		kept = append(kept, it)
		now = append(now, it.table(w.Asks))
	}
	return now, lost
}

// listNow is list as the table of the former keys takes it.
func listNow(w Former, folder string, raw any) (any, bool, []string) {
	items, err := itemList(raw)
	if err != nil {
		return nil, false, nil
	}
	now, lost := w.list(items, folder)
	return now, true, lost
}

// listWithin keeps the comments of a list written over several lines, before its
// items: which item each was about cannot be told any more.
func listWithin(_ Former, src, now string) string {
	var comments []string
	for i := 0; i < len(src); {
		switch src[i] {
		case '#':
			end := lineEnd(src, i)
			comments = append(comments, strings.TrimSpace(src[i:end]))
			i = end
		case '"', '\'':
			end, err := valueEnd(src, i)
			if err != nil {
				return now
			}
			i = end
		default:
			i++
		}
	}
	if len(comments) == 0 {
		return now
	}
	return "[\n  " + strings.Join(comments, "\n  ") + "\n  " + strings.TrimSuffix(strings.TrimPrefix(now, "["), "]") + "\n]"
}

// withLists adds to a converted file what the former one had elsewhere: a list for a
// folder, or the entry, that followed the host's and whose sessions had items of their
// own, and the notice of events. A file that has them already stays.
func (w Former) withLists(src string, f File) (string, []Note) {
	var notes []Note
	add := func(folder, path string) {
		doc, err := decodeDoc(src)
		if err != nil {
			return
		}
		m := doc
		if f == FoldersFile {
			i := slices.IndexFunc(scopes(doc, f), func(e map[string]any) bool { return e["short"] == folder })
			if i < 0 {
				return
			}
			m = scopes(doc, f)[i]
		}
		if _, has := lookupPath(m, path); has {
			return
		}
		now, _ := w.list(w.Default, folder)
		_, lost := w.list(nil, folder) // the host's list tells what it lost itself
		if plain, _ := w.list(w.Default, ""); sameValue(now, plain) {
			return
		}
		text, err := encodeValue(now)
		if err != nil {
			return
		}
		short := ""
		if f == FoldersFile {
			short = folder
		}
		whose := folder
		if folder == entryFolder {
			whose = "the entry"
		}
		out, err := setIn(src, f, short, path, text)
		if err != nil {
			notes = append(notes, unwritten(NameAt(f, path), text, f))
			return
		}
		src = out
		notes = append(notes, Note{Key: NameAt(f, path), Quiet: true, Text: "A session of " + whose + " had items of its own, so " + whose +
			" has a list of its own now, which begins with a copy of the host's.", Bare: whose + " has a list of its own now."})
		notes = append(notes, lostNotes(NameAt(f, path), whose, lost)...)
	}
	switch f {
	case FoldersFile:
		for _, o := range w.Own {
			if o.Folder != entryFolder {
				add(o.Folder, "deliver")
			}
		}
	case HostFile:
		if slices.ContainsFunc(w.Own, func(o OwnList) bool { return o.Folder == entryFolder }) {
			add(entryFolder, "entry.deliver")
		}
		doc, err := decodeDoc(src)
		if _, has := lookupPath(doc, eventsNotice); err != nil || has {
			break
		}
		for _, x := range w.Notice {
			if out, err := setIn(src, f, "", eventsNotice+"."+x.Path, x.Text); err == nil {
				src = out
			} else {
				notes = append(notes, unwritten(eventsNotice+"."+x.Path, x.Text, f))
			}
		}
	}
	return src, notes
}

func unwritten(name, text string, f File) Note {
	return Note{Key: name, Text: name + " could not be written into " + f.Name() + "; it is to be " + text + ".", Bare: name + " could not be written into " + f.Name() + "."}
}

// setIn is SetText; a table of the host's file that is written in one line, to which
// nothing can be added, is written under a header of its own first.
func setIn(src string, f File, short, path, text string) (string, error) {
	out, err := SetText([]byte(src), f, short, path, text)
	if err == nil || f == FoldersFile {
		return string(out), err
	}
	was, derr := decodeDoc(src)
	head, _, _ := strings.Cut(path, ".")
	table, ok := was[head].(map[string]any)
	if derr != nil || !ok {
		return "", err
	}
	next := former{src: src, f: f}.takeOut([]string{head}).src
	for _, k := range slices.Sorted(maps.Keys(table)) {
		v, verr := encodeValue(table[k])
		b, serr := SetText([]byte(next), f, "", head+"."+k, v)
		if verr != nil || serr != nil {
			return "", err
		}
		next = string(b)
	}
	if got, gerr := decodeDoc(next); gerr != nil || !sameValue(withoutEmpty(got), withoutEmpty(was)) {
		return "", err
	}
	b, err := SetText([]byte(next), f, short, path, text)
	return string(b), err
}

// listNote records that a list became another; nothing for a key that holds none.
func (k formerKey) listNote(folder, old, now string) []Note {
	if k.name != wasDefaultList && k.name != wasEntryList && k.name != wasFolderList {
		return nil
	}
	of := k.name
	if folder != "" {
		of += " (" + folder + ")"
	}
	became := of + " is " + k.now + " now, where the first item that matches a message decides"
	return []Note{{Key: k.now, Text: became + ": " + old + " became " + now + ".", Bare: became + ".", Quiet: true}}
}

// lostNotes say what of a list could not be kept, a note each; whose is the folder's
// name, "" for the host's list.
func lostNotes(key, whose string, lost []string) []Note {
	var out []Note
	of := key
	if whose != "" {
		of += " (" + whose + ")"
	}
	for _, l := range lost {
		out = append(out, Note{Key: key, Text: "In " + of + " " + l + ".", Bare: "An item of " + key + " could not be kept as it was."})
	}
	return out
}

// FormerHost is what the settings files in force on a host of the first form, and the
// lists its sessions had of their own, say for the conversion of any of them; and what
// there is to tell the user of it as a whole. A file that does not read counts as empty.
func FormerHost(files map[File][]byte, own []OwnList, sender func(string) string) (Former, []Note) {
	w := Former{Form: 1, Own: own, Sender: sender}
	host, _ := decodeDoc(string(files[HostFile]))
	folders, _ := decodeDoc(string(files[FoldersFile]))
	listAt := func(m map[string]any, path string) ([]any, bool) {
		raw, ok := lookupPath(m, path)
		if !ok {
			return nil, false
		}
		l, err := itemList(raw)
		return l, err == nil
	}
	w.Asks = asksIn(host)
	w.Default, _ = listAt(host, wasDefaultList)
	type place struct {
		name string
		list []any
	}
	entry, has := listAt(host, wasEntryList)
	if !has {
		entry = w.Default
	}
	places := []place{{entryFolder, entry}}
	for _, e := range scopes(folders, FoldersFile) {
		short, _ := e["short"].(string)
		l, has := listAt(e, "subscribe")
		if !has {
			l = w.Default
		}
		places = append(places, place{short, l})
	}
	var waits, told, codes []string
	var taken []string // the folders of which one session has all
	every, asked := false, false
	for _, p := range places {
		list := slices.Clone(p.list)
		for _, o := range own {
			if o.Folder == p.name {
				list = append(list, o.Items...)
			}
		}
		of := false
		for _, item := range list {
			c, is := ofEvents(item)
			of = of || is
			every = every || is && c == nil
			for _, code := range c {
				codes = appendNew(codes, code)
			}
		}
		if of {
			told = append(told, p.name)
		}
		wide, _, _ := w.messagesOf(slices.DeleteFunc(slices.Clone(p.list), func(item any) bool { return item == "direct" }), "")
		now, _ := w.list(p.list, p.name)
		asked = asked || slices.ContainsFunc(now, func(it any) bool { return it.(map[string]any)["way"] == "ask_first" })
		switch session := allTo(now); {
		case len(wide) == 0:
		case session != "":
			taken = append(taken, session)
		default:
			waits = append(waits, p.name)
		}
	}
	var notes []Note
	tell := func(key, text string) { notes = append(notes, Note{Key: key, Text: text, Bare: text}) }
	if len(waits) > 0 {
		tell("folder.deliver", fmt.Sprintf("Messages sent to a folder, and to none of its sessions, came into the first session in which you spoke. "+
			"In %s they wait in the inbox now until an item names a session: say in the session that is to take them which messages come in there. "+
			"For an extension's messages do that after the extension is updated; those that name no folder need a session in defaults.deliver.", placesText(waits)))
	}
	if len(taken) > 0 {
		tell("folder.deliver", fmt.Sprintf("What is sent to a folder alone comes into one session now, where that session had asked for all of it: %s.", placesText(taken)))
	}
	if asked {
		after, _ := lookupPath(host, wasAskAfter)
		tell(wasAskAfter, fmt.Sprintf("You are asked about waiting messages as soon as their session is idle now, no longer after %v without a word "+
			"of yours; %s is gone.", after, wasAskAfter))
	}
	if len(told) > 0 {
		w.Notice = []Field{{"way", quote("next_turn")}, {"repeat", quote("once")}, {"folders", listText(told)}}
		if !every {
			w.Notice = append(w.Notice, Field{"codes", listText(codes)})
		}
		tell(eventsNotice, fmt.Sprintf("Open events are no longer given to the sessions: nestbox shows them to you in your turns in %s, "+
			"each once (%s).", placesText(told), eventsNotice))
	}
	return w, notes
}

// allTo is the session that every message for the folder alone comes into by a list of
// the next form; "" for none.
func allTo(list []any) string {
	for _, item := range list {
		t, _ := item.(map[string]any)
		session, _ := t["session"].(string)
		if session == "" {
			return ""
		}
		if t["from"] == nil && t["label"] == nil && (t["kind"] == nil || len(textsOf(t["kind"])) == 2) {
			return session
		}
	}
	return ""
}

func listText(l []string) string {
	text, _ := encodeValue(toAnyList(l))
	return text
}

// placesText names folders in a sentence, the entry as what it is.
func placesText(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		if out[i] = n; n == entryFolder {
			out[i] = "the entry"
		}
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return strings.Join(out, "")
}
