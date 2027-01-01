package status

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// into reads a value of the document into one of its own type.
func into(v, out any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// folderMark is what the full text says of a folder beside its figures.
type folderMark struct {
	words    string // in its row, a few words
	sentence string // below the row, where these are not enough; "" where they are
	// label and value are its line where the folder is shown by itself.
	label, value string
	// alike marks one that is a line of the host, by its label, where every folder has it;
	// of the others such a line gives the words.
	alike bool
}

// restartWords say what a folder's service last started after.
var restartWords = map[string]string{
	"requested":         "a request",
	"exited":            "its exit",
	"offline":           "it was offline",
	"network_recovered": "a network outage",
	"version_switch":    "a Claude Code update",
	"nestbox_update":    "a nestbox update",
	"apply":             "new start options",
	"renewal":           "a login renewal",
	"claude_repaired":   "a Claude Code repair",
	"system_service":    "a nestbox restart",
}

func afterWhat(reason string) string {
	if w, ok := restartWords[reason]; ok {
		return w
	}
	return spaced(reason)
}

// marksOf are the marks of a folder: its state where it is not online, with the cause,
// then what the user can do something about, then the rest, as in the short text.
func (t *texter) marksOf(f map[string]any) (ms []folderMark) {
	short := str(f["folder"])
	path := func(field string) string { return "folders." + short + "." + field }
	add := func(words, label, value string) {
		ms = append(ms, folderMark{words: words, label: label, value: value})
	}
	state := str(f["state"])
	switch {
	case state == Unknown || state == "":
		s := unknownFrom(t.doc, path("state"))
		if why := str(f["reason"]); why != "" {
			s += ": " + stateWhy(state, why)
		}
		add("state "+s, "State", s)
	case state != StateOnline:
		s := spaced(state)
		if why := stateWhy(state, str(f["reason"])); str(f["reason"]) != "" && why != s {
			s += ": " + why
		}
		add(s, "State", s)
	}
	if state != StateDisabled { // it has no service that these could be of
		for _, m := range marks(f) {
			mark := folderMark{words: m, label: "Mark", value: m}
			switch {
			case m == alsoServed(f["served_elsewhere"]):
				e := obj(f["served_elsewhere"])
				mark.sentence = fmt.Sprintf("%s, process %s since %s: end that server", m, strconv.Itoa(count(e["pid"])), t.time(e["since"]))
				if short != core.EntryFolder { // which cannot be disabled
					mark.sentence += ", or run 'nestbox disable " + short + "'"
				}
				mark.sentence = upperFirst(mark.sentence) + "."
				mark.label, mark.value = "Served elsewhere", strings.TrimPrefix(mark.sentence, "Also served ")
			case m == cannotRestart, strings.HasPrefix(m, "waits for"):
				mark = t.waits(f, m)
			case m == marks(map[string]any{"settings_rolled_back": true})[0]:
				if when := t.readNote(path("settings_rolled_back")); when != "" {
					mark.sentence = "Its settings fell back" + strings.Replace(when, ", read ", " at ", 1) + "."
				}
				mark.label, mark.value = "Settings fell back", "yes"+t.readNote(path("settings_rolled_back"))
			}
			ms = append(ms, mark)
		}
		if v := t.versionOf(f); v != "" {
			add(claudeName+" "+v, claudeName, v)
		}
		if v := str(f["other_nestbox_version"]); v != "" {
			add("nestbox "+v, "Nestbox", v)
		}
		if is(f["limited"]) {
			add("limited", "Limited", "yes")
		}
		if str(obj(f["pending_action"])["waiting_for"]) == "idle" {
			ms = append(ms, t.waits(f, whenIdle(obj(f["pending_action"]))))
		}
	}
	if v := str(f["pending_version"]); v != "" {
		add("goes to "+claudeName+" "+v, "Goes to", claudeName+" "+v+" when idle")
	}
	if is(f["hook_broken"]) {
		add("hook broken", "Hook broken", "yes")
	}
	if is(f["new_computer"]) {
		add("registered as another computer", "Registered as another computer", "yes")
	}
	if e := obj(f["expires"]); e != nil {
		s := t.time(e["at"]) + " (" + str(e["action"]) + ")"
		add("expires "+s, "Expires", s)
	}
	if why := str(f["expiry_blocked"]); why != "" {
		ms = append(ms, folderMark{words: "expiry blocked", sentence: "Its expiry cannot be prepared: " + strings.TrimSuffix(why, ".") + ".", label: "Expiry blocked", value: why})
	}
	if a := obj(f["adding"]); a != nil {
		s := spaced(str(a["step"])) + " since " + t.time(a["since"])
		add("being added: "+s, "Being added", s)
	}
	if box := obj(f["sandbox"]); box != nil {
		m := folderMark{words: "sandbox off", label: "Sandbox", value: off, alike: true}
		if is(box["in_effect"]) {
			m.words, m.value = "sandbox on", "on"
			if from := str(box["source"]); from != "" {
				m.value += ", from " + homePath(from)
				m.sentence = "Its sandbox is set in " + homePath(from) + "."
			}
		}
		ms = append(ms, m)
	}
	if is(f["can_bypass_confirmation"]) {
		ms = append(ms, folderMark{words: "commands can edit nestbox's files", label: "Commands can edit nestbox's files", value: "yes", alike: true})
	}
	for _, field := range notRead(f) {
		switch field {
		case "claude_version", "memory_mb", "logs_mb", "last_restart", "sessions", "state": // said in their own places
		default:
			s := t.silent(path(field))
			add(spaced(field)+" "+s, spaced(field), s)
		}
	}
	for _, field := range orderedKeys(f, nil) { // one that the answer's form does not have
		if _, known := PlacementOf("folder", field); !known && !normal(f[field]) {
			s := asText(f[field], t.zone)
			add(spaced(field)+" "+s, spaced(field), s)
		}
	}
	return ms
}

// idleWork is what is done with a folder once it is idle that is no restart, by its reason.
var idleWork = map[string]string{"disable": "disabling the folder", "remove": "removing the folder", "expiry": "its expiry"}

// whenIdle is the mark of what waits for an idle folder.
func whenIdle(p map[string]any) string {
	if _, is := idleWork[str(p["reason"])]; is {
		return str(p["reason"]) + " when idle"
	}
	return str(p["action"]) + " when idle"
}

// waits is the mark, in these words, of what waits until the folder's service can be
// restarted.
func (t *texter) waits(f map[string]any, words string) folderMark {
	p := obj(f["pending_action"])
	what, why := "a "+spaced(str(p["action"])), str(p["reason"])
	if str(p["action"]) == "apply" {
		what = "a restart"
	}
	if own, is := idleWork[why]; is {
		what = own
	} else if why != "" {
		what += " for " + afterWhat(why)
	}
	switch str(p["waiting_for"]) {
	case "hold":
		what += ", until what keeps it from restarting is gone"
		if why := str(f["reason"]); why != "" {
			what += " (" + stateWhy("", why) + ")"
		}
	case waitsForUnshown:
		what += ", until a session of another account is idle"
	default:
		what += ", until the folder is idle"
	}
	since := "since " + t.time(p["since"])
	return folderMark{words: words, sentence: "Waiting " + since + ": " + what + ".", label: "Waiting", value: since + ", " + what}
}

// versionOf is a folder's Claude Code version where it is to be said: it is not the one in
// use, as while a switch to another is under way, or could not be read.
func (t *texter) versionOf(f map[string]any) string {
	inUse, _, _ := claudeVersions(t.doc)
	switch v := str(f["claude_version"]); {
	case unread(f, "claude_version"):
		return t.silent("folders." + str(f["folder"]) + ".claude_version")
	case v != inUse:
		return v
	}
	return ""
}

// everywhere are the lines for the marks that every folder has.
func (t *texter) everywhere() (out []line) {
	if len(t.doc.Folders) < 2 {
		return nil
	}
	var all [][]folderMark
	for _, f := range t.doc.Folders {
		all = append(all, t.marksOf(f))
	}
	for _, m := range all[0] {
		// A folder's state and cause stay on its own row.
		same, value := m.label != "State" && (m.sentence == "" || m.alike), m.value
		for _, of := range all[1:] {
			i := slices.IndexFunc(of, func(o folderMark) bool { return o.words == m.words })
			if i < 0 {
				same = false
				break
			}
			if of[i].value != value { // such as the files that say so
				value, _, _ = strings.Cut(value, ",")
			}
		}
		switch {
		case !same:
			continue
		case m.alike:
			out = append(out, line{m.label, value + " in every folder"})
		default:
			out = append(out, line{"Every folder", m.words})
		}
		t.shared = append(t.shared, m.words)
	}
	return out
}

// eventsOf counts the open events of a folder.
func (t *texter) eventsOf(short string) string {
	if t.doc.EventsUnread {
		return Unknown
	}
	n := 0
	for _, e := range t.doc.Events {
		if e.Kind == "action" && e.Folder == short {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// figure is a cell with a folder's memory or log use.
func (t *texter) figure(f map[string]any, field string) string {
	if unread(f, field) {
		return Unknown
	}
	return megabytes(f, field)
}

// sourcesOf says where a folder's figures and sessions are read from that could not be.
func (t *texter) sourcesOf(f map[string]any) (out []string) {
	for _, x := range [][2]string{{"Memory", "memory_mb"}, {"Logs", "logs_mb"}, {"Sessions", "sessions"}, {"Last restart", "last_restart"}} {
		if unread(f, x[1]) {
			out = append(out, x[0]+" "+t.silent("folders."+str(f["folder"])+"."+x[1])+".")
		}
	}
	return out
}

// restart are the time of a folder's last restart and what it was after.
func (t *texter) restart(f map[string]any) (at, after string) {
	if unread(f, "last_restart") {
		return Unknown, ""
	}
	r := obj(f["last_restart"])
	return t.time(r["at"]), afterWhat(str(r["reason"]))
}

// folders writes the folders as one table, a sentence below a row where its marks are not
// enough.
func (t *texter) folders() {
	if len(t.doc.Folders) == 0 {
		return
	}
	var rows, below [][]string
	for _, f := range t.doc.Folders {
		short := str(f["folder"])
		t.count(f)
		words, sentences := []string{}, t.sourcesOf(f)
		for _, m := range t.marksOf(f) {
			if slices.Contains(t.shared, m.words) {
				continue
			}
			words = append(words, m.words)
			if m.sentence != "" {
				sentences = append(sentences, m.sentence)
			}
		}
		at, after := t.restart(f)
		events := t.eventsOf(short)
		rows = append(rows, []string{short, at, after, t.figure(f, "memory_mb"), t.figure(f, "logs_mb"), t.sessions(f), events, strings.Join(words, ", ")})
		below = append(below, sentences)
	}
	t.out.Blank()
	t.out.Heading("Folders, read " + t.time(t.at) + t.figuresRead(t.doc.Folders))
	t.out.GridNotes([]string{"FOLDER", "LAST RESTART", "AFTER", "MEMORY", "LOGS", "SESSIONS", "EVENTS", "MARKS"}, rows, below, 7, 0, 1, 5, 6)
}

// figuresRead says when the folders' memory and logs were read where that was well before.
func (t *texter) figuresRead(folders []map[string]any) string {
	var oldest time.Time
	note := ""
	for _, f := range folders {
		for _, field := range []string{"memory_mb", "logs_mb"} {
			path := "folders." + str(f["folder"]) + "." + field
			if n := t.readNote(path); n != "" && (note == "" || t.doc.Sources[path].ReadAt.Before(oldest)) {
				oldest, note = t.doc.Sources[path].ReadAt, "; memory and logs"+n[1:]
			}
		}
	}
	return note
}

func (t *texter) sessions(f map[string]any) string {
	if unread(f, "sessions") {
		return Unknown
	}
	n, _ := sessionsOf(f)
	return strconv.Itoa(n)
}

// folder writes the lines of the one folder that was named.
func (t *texter) folder() {
	for _, f := range t.doc.Folders {
		short := str(f["folder"])
		t.count(f)
		t.out.Blank()
		t.out.Heading(short + ", read " + t.time(t.at) + t.figuresRead([]map[string]any{f}))
		var ls []line
		of := t.marksOf(f)
		if len(of) == 0 || of[0].label != "State" {
			ls = append(ls, line{"State", str(f["state"])})
		} else {
			ls, of = append(ls, line{"State", of[0].value}), of[1:]
		}
		if at, after := t.restart(f); at == Unknown {
			ls = append(ls, line{"Last restart", t.silent("folders." + short + ".last_restart")})
		} else if at != "" {
			if after != "" {
				at += ", after " + after
			}
			ls = append(ls, line{"Last restart", at})
		}
		for _, x := range [][2]string{{"Memory", "memory_mb"}, {"Logs", "logs_mb"}} {
			if unread(f, x[1]) {
				ls = append(ls, line{x[0], t.silent("folders." + short + "." + x[1])})
			} else if v := t.figure(f, x[1]); v != "-" {
				ls = append(ls, line{x[0], v})
			}
		}
		sessions := t.sessions(f)
		if unread(f, "sessions") {
			sessions = t.silent("folders." + short + ".sessions")
		}
		if _, last := sessionsOf(f); !last.IsZero() {
			sessions += ", last active " + t.time(last)
		}
		ls = append(ls, line{"Sessions", sessions})
		if t.doc.EventsUnread {
			ls = append(ls, line{"Open events", t.silent("events")})
		} else if n := t.eventsOf(short); n != "" {
			ls = append(ls, line{"Open events", n})
		}
		for _, m := range of {
			ls = append(ls, line{upperFirst(m.label), m.value})
		}
		t.lines(ls)
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// count adds the folder's values that are at their normal state and not shown. Its
// figures, sessions and last restart have a column, and the sandbox is always said.
func (t *texter) count(f map[string]any) {
	inUse := str(obj(t.doc.Host["claude_code"])["version"])
	for k, v := range f {
		switch k {
		case "folder", "memory_mb", "logs_mb", "sessions", "last_restart", "sandbox", decl.NotRead:
			continue
		case "state":
			if v == StateOnline {
				t.left++
			}
			continue
		case "claude_version":
			if v == inUse && inUse != "" {
				t.left++
				continue
			}
		}
		if normal(v) && !unread(f, k) {
			t.left++
		}
	}
}

// counts are the lines below the blocks: how much there is of what other commands list, and
// what is not shown.
func (t *texter) counts(folder string) {
	open := 0
	for _, e := range t.doc.Events {
		if e.Kind == "action" {
			open++
		}
	}
	more := func(n int, one, many, command string) {
		if n > 0 {
			t.out.Do(decl.Hint{Text: fmt.Sprintf("%d %s; run {do} to list %s.", n, plural(n, one, many), plural(n, "it", "them")), Command: command})
		}
	}
	more(open, "open event", "open events", "events")
	active := 0
	for _, f := range t.doc.Folders {
		n, _ := sessionsOf(f)
		active += n
	}
	more(active, "active session", "active sessions", "sessions")
	var parts []string
	if t.left > 0 {
		parts = append(parts, fmt.Sprintf("%d %s not shown", t.left, plural(t.left, "value at its normal state is", "values at their normal state are")))
	}
	if n := len(list(t.doc.Host["limits"])); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, "limit applies", "limits apply")))
	}
	if len(parts) > 0 {
		them := plural(t.left+len(list(t.doc.Host["limits"])), "it", "them")
		t.out.Do(decl.Hint{Text: strings.Join(parts, ", and ") + "; run {do} to list " + them + ".", Command: "status", Options: "--json --verbose"})
	}
	if folder != "" {
		return
	}
	if line := changesLine(pendingChanges(t.doc)); line != "" {
		t.out.Hint(line)
	}
	for _, line := range unreadLines(t.doc) {
		t.out.Hint(line)
	}
}
