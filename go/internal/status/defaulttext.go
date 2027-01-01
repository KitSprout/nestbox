package status

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// DefaultText is the status at a glance: one line for the host; one for
// each folder with its state, session count, last activity, and, for a
// folder that needs attention, how many open events it has and its cause in
// a few words; the host's open events as a small table; where to read
// what to do; and how many changes wait for the user. Values carry no source
// or time but the last activity, and the host line gives the zone of
// those times once. Only names the one folder to show; "" shows them all.
// The host line is made from the whole document, so naming one folder
// does not change it.
func DefaultText(d Doc, zone *time.Location, only string) string {
	return BuildDefault(d, zone, only).Text()
}

// DefaultModel is what the default text says, before it is laid out: the
// host line, each folder's summary, the host's open events and the
// number of changes waiting. The layout is DefaultModel.View alone.
type DefaultModel struct {
	Host    string
	Folders []FolderSummary
	Events  []HostEvent
	Pending int
	// Unread are the lines about what could not be read of the events and the changes.
	Unread []string
	// One says the model is of one folder named: no event table and no
	// hint line.
	One bool
}

// FolderSummary is one folder as the default text shows it.
type FolderSummary struct {
	Short, State string
	Sessions     int
	LastActive   time.Time
	// Events is the number of the folder's open action events.
	Events int
	// Why is the cause in a few words, "" when the folder needs nothing.
	Why string
}

// HostEvent is an open action event of no folder: its id, its code and
// its phrase.
type HostEvent struct{ ID, Code, What string }

// DefaultView is the default text as its parts. The terminal lays the parts
// out; the text for a session is the same parts as plain text.
type DefaultView struct {
	Host string     `json:"host"`
	Head []string   `json:"head"`
	Rows [][]string `json:"rows"`
	// EventHead and Events are the table of the host's open events,
	// absent when none is open.
	EventHead []string   `json:"event_head,omitempty"`
	Events    [][]string `json:"events,omitempty"`
	// ToDo is where what to do is read, when any event is shown.
	ToDo string `json:"todo,omitempty"`
	// Changes is the line saying how many changes wait for the user.
	Changes string `json:"changes,omitempty"`
	// Unread says what could not be read of the events and the changes.
	Unread []string `json:"unread,omitempty"`
}

// toDoLine is printed when the view shows any event: each event's full text and what to do are in the events list.
const toDoLine = "What to do: nestbox events"

// BuildDefault makes the default view of a document.
func BuildDefault(d Doc, zone *time.Location, only string) DefaultView {
	m, at := DefaultOf(d, only)
	return m.View(zone, textfmt.Zone(at, zone))
}

// DefaultOf reads the default model from a document, with the time the
// host was observed, whose zone the host line gives.
func DefaultOf(d Doc, only string) (DefaultModel, time.Time) {
	d = plain(d)
	at, _ := timeOf(d.Host["observed_at"])
	m := DefaultModel{Host: hostLine(d), Folders: folderRows(d, only), Pending: pendingChanges(d), Unread: unreadLines(d)}
	if only != "" {
		// One folder: the host line and that folder's row only.
		m.Pending, m.Unread, m.One = 0, nil, true
		return m, at
	}
	for _, e := range d.Events {
		if e.Kind == "action" && e.Folder == "" {
			m.Events = append(m.Events, HostEvent{ID: EventName(int64(e.ID)), Code: e.Code, What: e.Brief})
		}
	}
	return m, at
}

// pendingChanges is how many changes wait for the user.
func pendingChanges(d Doc) int { return count(obj(jsonShape(d.Host["changes"]))["pending"]) }

// View lays the model out; zone is the zone the host line ends with.
func (m DefaultModel) View(zone *time.Location, zoneName string) DefaultView {
	v := DefaultView{Host: m.Host + "  zone " + zoneName}
	v.Head = []string{"FOLDER", "STATE", "SESSIONS", "LAST ACTIVE", "EVENTS", "REASON"}
	shown := len(m.Events) > 0
	for _, f := range m.Folders {
		events := "-"
		if f.Events > 0 {
			events, shown = fmt.Sprint(f.Events), true
		}
		v.Rows = append(v.Rows, []string{f.Short, f.State, fmt.Sprint(f.Sessions), textfmt.Time(f.LastActive, zone), events, orDash(f.Why)})
	}
	if len(m.Events) > 0 {
		v.EventHead = []string{"CODE", "MESSAGE"}
		for _, e := range m.Events {
			v.Events = append(v.Events, []string{e.Code, orDash(e.What)})
		}
	}
	if shown && !m.One {
		v.ToDo = toDoLine
	}
	v.Changes, v.Unread = changesLine(m.Pending), m.Unread
	return v
}

// unreadLines say that the open events or the pending changes could not be read.
func unreadLines(d Doc) (out []string) {
	if d.EventsUnread {
		out = append(out, "The open events could not be read.")
	}
	if unread(obj(jsonShape(d.Host["changes"])), "pending") {
		out = append(out, "The pending changes could not be read.")
	}
	return out
}

// changesLine says how many changes wait for the user; "" for none.
func changesLine(pending int) string {
	switch pending {
	case 0:
		return ""
	case 1:
		return "1 pending change; run 'nestbox changes' to answer it."
	}
	return fmt.Sprintf("%d pending changes; run 'nestbox changes' to answer them.", pending)
}

// Write lays the view out: the host line in bold, the folders and the
// events as tables, then the two lines that say where to go next.
func (v DefaultView) Write(out decl.Out) {
	out.Heading(v.Host)
	out.Blank()
	out.GridKeys(v.Head, v.Rows, 0, 3, 4)
	if len(v.Events) > 0 {
		out.Blank()
		out.GridKeys(v.EventHead, v.Events, 0)
	}
	if v.ToDo != "" {
		out.Do(decl.Hint{Text: "What to do: {do}", Command: "events"})
	}
	if v.Changes != "" {
		out.Hint(v.Changes)
	}
	for _, line := range v.Unread {
		out.Hint(line)
	}
}

// Text is the view as plain text.
func (v DefaultView) Text() string {
	var b strings.Builder
	v.Write(textfmt.New(&b, textfmt.Plain, 0))
	return b.String()
}

// plain turns a document whose values are the modules' own types into the
// plain form its JSON has (maps, lists, texts and numbers), the form the
// rules below read.
func plain(d Doc) Doc {
	var out Doc
	if b, err := json.Marshal(d); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	if out.Host == nil {
		out.Host = map[string]any{}
	}
	return out
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// hostLine is `<host>  <summary>  nestbox <v>  Claude Code <v>  login
// <state>`, the zone being added by the layout, with the progress of a rollout in the Claude Code part,
// `keeper unknown` when the keeper cannot be read, and the marks of the inbox
// and of the extensions, for what no event tells of.
func hostLine(d Doc) string {
	m := d.Host
	from := func(field, v string) string {
		if v == Unknown {
			return unknownFrom(d, field)
		}
		return v
	}
	name, sum, ver := str(m["host"]), str(m["summary"]), str(obj(m["nestbox"])["version"])
	for _, p := range []*string{&name, &sum, &ver} {
		if *p == "" {
			*p = Unknown
		}
	}
	parts := []string{name, sum, "nestbox " + ver, claudePart(d), "login " + from("logins", loginState(m))}
	if k := obj(m["keeper"]); k == nil || str(k["state"]) == Unknown {
		parts = append(parts, "keeper "+unknownFrom(d, "keeper"))
	}
	inbox, extensions := obj(m["inbox"]), obj(m["extensions"])
	var messages []string
	if unread(inbox, "unclaimed") || unread(inbox, "failed") {
		messages = append(messages, unknownFrom(d, "inbox.unclaimed"))
	}
	for _, state := range []string{"unclaimed", "failed"} {
		if n := count(inbox[state]); n > 0 {
			messages = append(messages, fmt.Sprintf("%d %s", n, state))
		}
	}
	if len(messages) > 0 {
		parts = append(parts, "inbox "+strings.Join(messages, ", "))
	}
	if n := count(extensions["late_reports"]); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, "late report", "late reports")))
	}
	if names := texts(extensions["problem"]); len(names) > 0 {
		parts = append(parts, "extension problem: "+strings.Join(names, ", "))
	}
	if unread(extensions, "problem") || unread(extensions, "late_reports") {
		parts = append(parts, "extensions "+unknownFrom(d, "extensions.problem"))
	}
	return strings.Join(parts, "  ")
}

// texts are the texts of a list.
func texts(v any) (out []string) {
	for _, x := range list(v) {
		out = append(out, str(x))
	}
	return out
}

// count reads a number a module reports, or how many a list has.
func count(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case []any:
		return len(x)
	}
	return 0
}

func loginState(m map[string]any) string {
	ls := list(m["logins"])
	if len(ls) == 0 {
		return Unknown
	}
	switch s := str(obj(ls[0])["state"]); s {
	case "":
		return Unknown
	default:
		return s
	}
}

// claudeVersions are the Claude Code version in use and the one waiting for
// the switch, with the stage of the rollout; "" for what there is none of.
func claudeVersions(d Doc) (inUse, waiting, stage string) {
	cc := obj(d.Host["claude_code"])
	to := obj(cc["switch"])
	return str(cc["version"]), str(to["to"]), str(to["stage"])
}

func claudePart(d Doc) string {
	cc := obj(d.Host["claude_code"])
	inUse, waiting, stage := claudeVersions(d)
	switch str(cc["state"]) {
	case "repairing":
		return claudeName + " repairing"
	case "unavailable":
		return claudeName + " unavailable"
	}
	if inUse == "" {
		inUse = unknownFrom(d, "claude_code")
	}
	switch {
	case waiting == "":
		return claudeName + " " + inUse
	case stage == "rollback":
		return fmt.Sprintf("%s %s (going back from %s)", claudeName, inUse, waiting)
	}
	switched, total := 0, 0
	for _, f := range d.Folders {
		if str(f["state"]) == StateDisabled {
			continue
		}
		total++
		if str(f["claude_version"]) == waiting {
			switched++
		}
	}
	return fmt.Sprintf("%s %s -> %s (%s; %d of %d %s on it)", claudeName, inUse, waiting, api.StageDoing(stage), switched, total, plural(total, "folder", "folders"))
}

// unknownFrom is a value that cannot be read, with where it is read from
// when the document records that: "unknown, from <source>".
func unknownFrom(d Doc, key string) string {
	src, own := d.Sources[key]
	if object, _, in := strings.Cut(key, "."); in && !own {
		src = d.Sources[object] // it was read with its object
	}
	if src.Source != "" {
		return Unknown + ", from " + src.Source
	}
	return Unknown
}

// claudeName is how the default text names Claude Code.
const claudeName = "Claude Code"

func folderRows(d Doc, only string) []FolderSummary {
	var rows []FolderSummary
	for _, f := range d.Folders {
		short := str(f["folder"])
		if only != "" && short != only {
			continue
		}
		r := FolderSummary{Short: short, State: str(f["state"])}
		if r.State == "" {
			r.State = Unknown
		}
		shownState := r.State
		if r.State == Unknown {
			shownState = unknownFrom(d, "folders."+short+".state")
		}
		r.Sessions, r.LastActive = sessionsOf(f)
		r.Events, r.Why = attention(d, f, r.State)
		r.State = shownState
		rows = append(rows, r)
	}
	return rows
}

// sessionsOf counts a folder's sessions that are active, and gives the newest signal of
// any, so that a folder whose service is down still shows when it was last used.
func sessionsOf(f map[string]any) (active int, last time.Time) {
	for _, s := range list(f["sessions"]) {
		switch str(obj(s)["activity"]) {
		case "", "-", "ended", "archived":
		default:
			active++
		}
		if at, ok := timeOf(obj(s)["last_signal_at"]); ok && at.After(last) {
			last = at
		}
	}
	return active, last
}

// attention is what a folder's row says when the folder needs attention:
// the number of its open action events, and its cause in a few words: the
// cause of its state (the reason, with the Claude Code version it ran on
// when that is known and not the one in use), else the phrase of the event that
// explains its state, else of the oldest, else its marks.
func attention(d Doc, f map[string]any, state string) (events int, why string) {
	short := str(f["folder"])
	var own *EventItem
	for i, e := range d.Events {
		if e.Kind != "action" || short == "" || e.Folder != short {
			continue
		}
		events++
		switch {
		case own == nil,
			explains(state, e.Code) && !explains(state, own.Code),
			explains(state, e.Code) == explains(state, own.Code) && e.ID < own.ID:
			own = &d.Events[i]
		}
	}
	version := ""
	if v := str(f["claude_version"]); state != StateDisabled {
		inUse, waiting, _ := claudeVersions(d)
		switch {
		case unread(f, "claude_version"):
			version = Unknown
		case v != "" && inUse != "" && v != inUse && v != waiting:
			version = v
		}
	}
	why = stateWhy(state, str(f["reason"]))
	switch {
	case why != "" && version != "" && version != Unknown: // it is unknown in a service's first seconds
		why += " on Claude " + version // the whole name would be cut in a narrow window, and the version with it
	case why == "" && own != nil:
		why = own.Brief
	}
	// What the user can do something about stands beside a cause too, and before what
	// only tells how the service runs, since a narrow terminal cuts the end. A disabled
	// folder has no service that a mark could be of.
	var ms []string
	if state != StateDisabled {
		ms = marks(f)
	}
	switch {
	case why != "" && state == StateStarting && events == 0: // it needs nothing but time
		ms = append(ms, why)
	case why != "":
		ms = append([]string{why}, ms...)
	default:
		if version != "" {
			ms = append(ms, claudeName+" "+version)
		}
		if v := str(f["other_nestbox_version"]); v != "" {
			ms = append(ms, "nestbox "+v)
		}
		if is(f["limited"]) {
			ms = append(ms, "limited")
		}
	}
	return events, strings.Join(ms, ", ")
}

// cannotRestart is the mark of a folder whose service is to restart and is kept from it.
const cannotRestart = "cannot restart now"

// marks are those of a folder that the user can do something about.
func marks(f map[string]any) (ms []string) {
	if is(f["needs_restart"]) {
		ms = append(ms, "restart needed")
	}
	if is(f["other_account"]) {
		ms = append(ms, "other account")
	}
	switch pa := obj(f["pending_action"]); str(pa["waiting_for"]) {
	case "hold":
		ms = append(ms, cannotRestart)
	case waitsForUnshown:
		ms = append(ms, "waits for a session of another account")
	}
	if is(f["settings_rolled_back"]) {
		ms = append(ms, "settings fell back")
	}
	if also := alsoServed(f["served_elsewhere"]); also != "" {
		ms = append(ms, also)
	}
	return ms
}

// alsoServed says who else runs a server in a folder; "" when nobody does.
func alsoServed(v any) string {
	switch by := str(obj(v)["by"]); by {
	case "":
		return ""
	case "claude_service":
		return "also served by " + claudeName
	default:
		return "also served by " + strings.ReplaceAll(by, "_", " ")
	}
}

// stateEvents are, for each folder state that is not online, the event
// codes raised by the same cause that made the state: such an event explains
// the state, so the folder's row shows it before an older one.
var stateEvents = map[string][]string{
	"down":         {"folder_down"},
	Unknown:        {"folder_down"},
	"needs_action": {"folder_needs_action"},
	"missing":      {"folder_missing"},
}

// explains says whether an event of code explains a folder's state.
func explains(state, code string) bool { return slices.Contains(stateEvents[state], code) }

// stateWhy is a folder's state and reason in a few words: "exit 1",
// "trust refused", "starting"; "" for an online folder with no reason.
func stateWhy(state, reason string) string {
	if reason != "" {
		if w, ok := textfmt.StateReasons[reason]; ok {
			return w
		}
		return strings.ReplaceAll(reason, "_", " ")
	}
	switch state {
	case StateOnline, "":
		return ""
	case Unknown:
		return "state unknown"
	case "missing":
		return "path missing"
	case "needs_action":
		return "needs you"
	}
	return state
}

func is(v any) bool {
	b, _ := v.(bool)
	return b
}
