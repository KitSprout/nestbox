package status

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// Text is the document for people, in the zone given (the host's). It has
// the same content as the JSON form but the sources of the values, which
// only the JSON form gives: the host line, the host's values and each
// folder's as Label: value lines, a value read well before its block's time
// followed by when it was read, the open events as the events list's table,
// and the limits and pending changes as count lines. pending is the number
// of changes waiting for the user.
func Text(d Doc, zone *time.Location, pending int) string {
	var b strings.Builder
	WriteText(textfmt.New(&b, textfmt.Plain, 0), d, zone, pending)
	return b.String()
}

// WriteText writes the full status to out.
func WriteText(out decl.Out, d Doc, zone *time.Location, pending int) {
	t := &texter{zone: zone, doc: d, out: out}
	at, _ := timeOf(d.Host["observed_at"])
	out.Heading(hostLine(plain(d)) + "  zone " + textfmt.Zone(at, zone))
	out.Blank()
	out.Heading("Host" + blockTime(d.Host, zone))
	// The schema is the JSON form's format version, which the text has no
	// use for; the name, summary and version are on the host line.
	limits := t.fields("host", d.Host, hostOrder, []string{"name", "summary", "schema", "nestbox_version"}, d.Host["observed_at"])
	hostVersion := str(obj(jsonShape(d.Host["claude_code"]))["version"])
	for _, f := range d.Folders {
		short := str(f["short"])
		out.Blank()
		out.Heading(short + blockTime(f, zone))
		// A folder's Claude Code version is said only where it differs from
		// the host's; its state only where it is not online.
		skip := []string{"short"}
		if v := str(f["version"]); v == "" || v == hostVersion {
			skip = append(skip, "version")
		}
		if str(f["state"]) == "online" {
			skip = append(skip, "state")
		}
		t.fields("folders."+short, f, folderOrder, skip, f["observed_at"])
	}
	if len(d.Events) > 0 {
		out.Blank()
		rows := make([][]string, 0, len(d.Events))
		for _, e := range d.Events {
			state := e.State
			if state == "resolved" {
				state = "closed"
			}
			rows = append(rows, []string{EventName(int64(e.ID)), e.Code, orDash(e.Folder), orDash(state),
				textfmt.Time(e.Started, zone), EventText(e)})
		}
		out.GridSentence([]string{"ID", "CODE", "FOLDER", "STATE", "CREATED", "MESSAGE"}, rows, 5, 0, 2, 4)
	}
	if limits > 0 {
		out.Hint(fmt.Sprintf("%d %s; run 'nestbox status --json --verbose' to list them.", limits, plural(limits, "limit applies", "limits apply")))
	}
	switch {
	case pending == 1:
		out.Hint("1 pending change; run 'nestbox changes' to answer it.")
	case pending > 1:
		out.Hint(fmt.Sprintf("%d pending changes; run 'nestbox changes' to answer them.", pending))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

type texter struct {
	zone *time.Location
	doc  Doc
	out  decl.Out
}

// blockTime is the time the block's values were read, once, after its
// heading; a value read at another time carries its own.
func blockTime(m map[string]any, zone *time.Location) string {
	t, ok := timeOf(m["observed_at"])
	if !ok {
		return ""
	}
	return ", read " + textfmt.Time(t, zone)
}

// timeOf reads a time of the document, as JSON gives it back (RFC 3339) or as
// it was made.
func timeOf(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, !x.IsZero()
	case string:
		t, err := time.Parse(time.RFC3339Nano, x)
		return t, err == nil
	}
	return time.Time{}, false
}

// normal tells whether a value is at its normal state, which the full text
// leaves out and counts: nothing, an empty text or list, false, zero, "not
// set", or an object whose members are all so.
func normal(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == "" || x == "not set" || x == "none"
	case bool:
		return !x
	case float64:
		return x == 0
	case int:
		return x == 0
	case int64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		for _, e := range x {
			if !normal(e) {
				return false
			}
		}
		return true
	}
	return false
}

// line is one Label: value line of a block.
type line struct{ label, value string }

// fields prints a section's fields but skip as Label: value lines, the values
// aligned, a value read well before the block followed by when it was read.
// A value at its normal state is left out and counted in one line
// at the end, a skipped one too when the block does not show it otherwise;
// the host's limits are counted for the hint after the blocks, and their
// number returned.
func (t *texter) fields(prefix string, m map[string]any, first, skip []string, sectionTime any) (limits int) {
	hidden := map[string]bool{}
	for _, s := range skip {
		hidden[s] = true
	}
	left := 0
	var lines []line
	for _, k := range orderedKeys(m, first) {
		if hidden[k] || k == "observed_at" || prefix == "host" && k == "system_service" {
			if hidden[k] && (k == "state" || k == "version") && prefix != "host" {
				left++ // the state online, a version equal to the host's
			}
			continue
		}
		v := jsonShape(m[k])
		if l, ok := v.([]any); ok && k == "limits" && prefix == "host" {
			limits = len(l)
			continue
		}
		if k == "can_bypass_confirmation" {
			if b, isBool := m[k].(bool); isBool {
				if on, ok := switchOf("sandbox", jsonShape(m["sandbox"])); ok {
					if !b || on {
						left++ // the bypass mark not set
					}
					continue // when set, said on the sandbox's line
				}
			}
		}
		read := t.readNote(prefix, k, sectionTime)
		if v == Unknown {
			// The one value that names where it was read from: where to
			// look when it cannot be read.
			value := Unknown
			if src := t.doc.Sources[prefix+"."+k].Source; src != "" {
				value += ", from " + src
			}
			lines = append(lines, line{k, value + read})
			continue
		}
		if k == "nestbox_update" && str(obj(v)["last_outcome"]) == noKeyOutcome {
			lines = append(lines, line{k, noKeyWords + read})
			continue
		}
		if on, ok := switchOf(k, v); ok && !on {
			// A feature's switch is never a normal state left out: off is
			// the one word, without the feature's other values.
			value := "off"
			if k == "sandbox" && m["can_bypass_confirmation"] == true {
				value += bypassNote
			}
			lines = append(lines, line{k, value + read})
			continue
		}
		part := shownPart(k, v)
		if normal(part) {
			left++
			continue
		}
		if l, ok := part.([]any); ok && k == "sessions" {
			for _, e := range l {
				lines = append(lines, line{"session", sessionText(e, t.zone)})
			}
			continue
		}
		value := t.words(k, part)
		if k == "start_at_boot" && prefix == "host" {
			// The system service's name, to find it in launchctl or systemctl.
			if name := str(obj(jsonShape(m["system_service"]))["name"]); name != "" {
				value += ", system service " + name
			}
		}
		lines = append(lines, line{k, value + read})
	}
	labelW := 0
	for _, l := range lines {
		labelW = max(labelW, len(l.label)+1)
	}
	for _, l := range lines {
		t.out.Line(2, labelW+3, fmt.Sprintf("%-*s %s", labelW, l.label+":", l.value))
	}
	if left > 0 {
		t.out.Line(2, 4, fmt.Sprintf("%d %s not shown.", left, plural(left, "value at its normal state is", "values at their normal state are")))
	}
	return limits
}

// bypassNote follows "off" on the sandbox line when no rule denies the
// command tool either: what the bypass mark means, said once on the line it
// follows from.
const bypassNote = ": commands can edit nestbox's files"

// shownPart is the part of a field the full text shows: the kept blocked
// content without its caps, which are the blocked.* settings that nestbox
// settings shows; Claude Code's files outside the data location only from
// the size limits.log_total_mb lets nestbox's own logs take, as the value
// carries it (below that, or with the cap off, their normal state).
func shownPart(k string, v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	switch k {
	case "blocked":
		out := map[string]any{}
		for name, x := range m {
			if name != "caps" {
				out[name] = x
			}
		}
		return out
	case "claude_logs_outside":
		b, ok := m["bytes"].(float64)
		limit, capped := m["limit_mb"].(float64)
		if !ok || !capped || b < limit*(1<<20) {
			return nil
		}
		out := map[string]any{}
		for name, x := range m {
			if name != "limit_mb" {
				out[name] = x
			}
		}
		return out
	}
	return v
}

// StaleAfter is how much earlier than its block a value must have been read for
// its line to say when: a value sampled a minute or two before is as current as
// the block.
//
//nestbox:fixed status_stale_after
const StaleAfter = 5 * time.Minute

// readNote is ", read <time>" for a value read well before its block's
// time, else nothing; where it was read is in the JSON form.
func (t *texter) readNote(prefix, k string, sectionTime any) string {
	src := t.doc.Sources[prefix+"."+k]
	section, ok := timeOf(sectionTime)
	if src.ReadAt.IsZero() || ok && section.Sub(src.ReadAt) < StaleAfter {
		return ""
	}
	return ", read " + textfmt.Time(src.ReadAt, t.zone)
}

// jsonShape gives a value of the document the shape it has after the JSON form is
// read back (objects and lists of plain values), so the text reads the same
// document whether or not it went through JSON.
func jsonShape(v any) any {
	switch v.(type) {
	case nil, string, bool, float64, int, int64, time.Time, []any, map[string]any:
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

// activityWords write a session's activity as the sessions table
// writes it, so both views use one word; the JSON keeps the values.
var activityWords = map[string]string{"turn": "working", "waiting": "waiting for you", "background": "background work"}

// sessionText is one session of a folder: its address, its title in quotes
// where it says more than the address's end, its activity and last signal;
// its internal id is in the JSON form.
func sessionText(v any, zone *time.Location) string {
	m, ok := v.(map[string]any)
	if !ok {
		return valueText(v, zone)
	}
	s := str(m["address"])
	if title := str(m["title"]); title != "" && !strings.HasSuffix(s, "/"+title) {
		s += fmt.Sprintf(" %q", title)
	}
	a := str(m["activity"])
	if w, ok := activityWords[a]; ok {
		a = w
	}
	s += "  " + a
	if at := m["last_signal_at"]; !normal(at) {
		s += ", last signal " + valueText(at, zone)
	}
	return s
}

// A build without a release key does not check for nestbox's updates; its
// nestbox_update line says so instead of a mode.
const (
	noKeyOutcome = "no_key"
	noKeyWords   = "off: this build has no release key, so no update checks"
)

// switches are the fields that hold a feature's on/off switch, with how to
// read it: a boolean field itself, or the member of an object that says it
// is on, or a mode or destination that turns it off.
var switches = map[string]func(v any) (on bool, ok bool){
	"usage_recording":   member("on", func(x any) bool { return x == true }),
	"sandbox":           member("in_effect", func(x any) bool { return x == true }),
	"backup":            member("destination", func(x any) bool { s, _ := x.(string); return s != "" && s != "not set" }),
	"claude_update":     member("mode", func(x any) bool { return x != "off" }),
	"nestbox_update":    member("mode", func(x any) bool { return x != "off" }),
	"entry_sender_only": func(v any) (bool, bool) { b, ok := v.(bool); return b, ok },
}

func member(name string, on func(any) bool) func(any) (bool, bool) {
	return func(v any) (bool, bool) {
		m, ok := v.(map[string]any)
		if !ok {
			return false, false
		}
		x, ok := m[name]
		if !ok {
			return false, false
		}
		return on(x), true
	}
}

// switchOf reads the switch of field k, ok false when k has none or its
// value does not say (unknown).
func switchOf(k string, v any) (on, ok bool) {
	if f, has := switches[k]; has {
		return f(v)
	}
	return false, false
}

// words writes a value in a few words a person reads: a state first, then
// the other members by name, times in the zone and paths under the home
// folder with ~; a feature's few known shapes in their own words.
func (t *texter) words(k string, v any) string {
	switch x := v.(type) {
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = t.words(k, e)
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		return t.objectWords(k, x)
	case bool:
		return "yes"
	case string:
		return t.scalar(x)
	}
	return valueText(v, t.zone)
}

// scalar is one plain value: a time in the zone, a path with ~, a code's
// underscores as spaces.
func (t *texter) scalar(s string) string {
	if tm, err := time.Parse(time.RFC3339Nano, s); err == nil && strings.Contains(s, "T") {
		return textfmt.Time(tm, t.zone)
	}
	if strings.HasPrefix(s, "/") {
		if home, err := os.UserHomeDir(); err == nil {
			return textfmt.HomePath(s, home)
		}
		return s
	}
	if !strings.Contains(s, " ") {
		return strings.ReplaceAll(s, "_", " ")
	}
	return s
}

// restartWords say why a folder's service last started, after its time.
var restartWords = map[string]string{
	"requested":         "on request",
	"exited":            "after the service exited",
	"offline":           "after it was not online",
	"network_recovered": "after the network came back",
	"version_switch":    "for a new Claude Code version",
	"nestbox_update":    "for a nestbox update",
	"apply":             "for changed start options",
	"renewal":           "after a login renewal",
	"claude_repaired":   "after Claude Code was repaired",
	"system_service":    "when nestbox's system service restarted",
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// outcomeWords are the outcomes of an update check as words.
var outcomeWords = map[string]string{"new_version": "found a new version", "up_to_date": "found no new version",
	"failed": "failed", "none": "found no new version"}

func (t *texter) objectWords(k string, m map[string]any) string {
	get := func(name string) string {
		if v, ok := m[name]; ok && !normal(v) {
			return t.words(name, v)
		}
		return ""
	}
	switch k {
	case "keeper":
		if since := get("since"); since != "" {
			return get("state") + " since " + since
		}
	case "link":
		if path := get("path"); path != "" {
			return get("state") + ": " + path
		}
	case "claude_code":
		s := strings.TrimSpace(get("version") + " " + get("state"))
		if r := get("reason"); r != "" {
			s += " (" + r + ")"
		}
		return s
	case "blocked":
		n := count(m["count"])
		s := fmt.Sprintf("%d %s", n, plural(n, "item", "items"))
		if b, ok := m["bytes"].(float64); ok {
			s += ", " + textfmt.Size(int64(b))
		}
		if o := get("oldest_at"); o != "" {
			s += ", oldest " + o
		}
		return s
	case "logins":
		s := get("state")
		exp := obj(m["expires"])
		early, late := t.scalar(str(exp["earlier"])), t.scalar(str(exp["later"]))
		switch {
		case early == "" || early == "unknown":
			s += ", expiry unknown"
		case early == late:
			s += ", expires " + early
		default:
			s += ", expires between " + early + " and " + late
		}
		if m["account_changed"] == true {
			s += ", account changed"
		}
		return s
	case "claude_update", "nestbox_update":
		s := get("mode")
		if c := get("channel"); c != "" {
			s += ", channel " + c
		}
		if at := get("last_check_at"); at != "" {
			s += "; last check " + at
			if o := outcomeWords[str(m["last_outcome"])]; o != "" {
				s += " " + o
			}
		}
		if w := get("waiting"); w != "" {
			s += "; waiting: " + w
			if r := get("rollout"); r != "" {
				s += " (" + r + ")"
			}
		}
		if m["check_warning"] == true {
			s += "; checks failing"
		}
		return s
	case "usage_recording":
		s := "on"
		if i := get("interval"); i != "" {
			s += ", every " + i
		}
		if l := get("last_record_at"); l != "" {
			s += ", last reading " + l
		}
		return s
	case "last_restart":
		s := get("at")
		if r := str(m["reason"]); r != "" {
			s += ", " + orElse(restartWords[r], strings.ReplaceAll(r, "_", " "))
		}
		return s
	case "claude_logs_outside":
		b, _ := m["bytes"].(float64)
		return textfmt.Size(int64(b)) + " of Claude Code's session files in " + get("path") +
			", outside nestbox's log limits"
	case "start_at_boot":
		s := get("state")
		if str(m["state"]) == "ok" {
			switch str(m["when"]) { // read as is: get leaves "none" out
			case "boot":
				s += " at boot"
			case "none":
				s += ", not at boot"
				if todo := str(m["todo"]); todo != "" {
					s += " (" + todo + ")"
				}
			}
		}
		if at := get("checked_at"); at != "" {
			s += ", checked " + at
		}
		return s
	case "sandbox":
		if src := get("source"); src != "" {
			return "on, from " + src
		}
		return "on"
	}
	// Any other object: its state first, then its members by name.
	var parts []string
	if st := get("state"); st != "" {
		parts = append(parts, st)
	}
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "state" || normal(m[name]) {
			continue
		}
		label := strings.ReplaceAll(strings.TrimSuffix(name, "_at"), "_", " ")
		if b, ok := m[name].(float64); ok && name == "bytes" {
			parts = append(parts, textfmt.Size(int64(b)))
			continue
		}
		parts = append(parts, label+" "+t.words(name, m[name]))
	}
	return strings.Join(parts, ", ")
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// valueText writes any value of the document in one line: times in the
// zone, a limit as its name and text, other objects as sorted key=value.
func valueText(v any, zone *time.Location) string {
	switch x := v.(type) {
	case nil:
		return "none"
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil && strings.Contains(x, "T") {
			return textfmt.Time(t, zone)
		}
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case time.Time:
		return textfmt.Time(x, zone)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = valueText(e, zone)
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		if name, ok := x["name"].(string); ok {
			if text, ok := x["text"].(string); ok && len(x) == 2 {
				return name + ": " + text
			}
		}
		keys := make([]string, 0, len(x))
		for k, e := range x {
			if !normal(e) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = k + "=" + valueText(x[k], zone)
		}
		return strings.Join(parts, " ")
	}
	return fmt.Sprint(v)
}

// EventLine is one event in a line of plain English: its id, whether the
// user must act, the host and folder, when it began, what happened and
// what to do. An event of an unknown code is shown with its code and its text
// as stored.
func EventLine(e EventItem, zone *time.Location) string {
	var b strings.Builder
	b.WriteString(EventName(int64(e.ID)) + " ")
	since := textfmt.Time(e.Started, zone)
	if !e.Known {
		b.WriteString(e.Code + " at " + since + ": " + EventText(e))
		return b.String() + ended(e, zone)
	}
	switch {
	case e.NeedsYou:
		b.WriteString("needs you")
	case e.Kind == "action": // ended, or acknowledged
		b.WriteString("needed you")
	default:
		b.WriteString("recorded")
	}
	b.WriteString(" (" + e.Code + ", " + e.Host)
	if e.Folder != "" {
		b.WriteString("/" + e.Folder)
	}
	b.WriteString(", since " + since + "): " + EventText(e))
	return b.String() + ended(e, zone)
}

// ended says how a closed event closed.
func ended(e EventItem, zone *time.Location) string {
	if e.State == "open" || e.Kind == "record" || e.Ended == nil {
		return ""
	}
	s := " [" + e.State + " " + textfmt.Time(*e.Ended, zone)
	switch {
	case e.MarkedByAddress != "":
		s += " by " + e.MarkedByAddress
	case e.MarkedBy != "":
		s += " by " + e.MarkedBy
	}
	return s + "]"
}

// EventsText lists events, one per line.
func EventsText(items []EventItem, zone *time.Location) string {
	if len(items) == 0 {
		return "No events.\n"
	}
	var b strings.Builder
	for _, e := range items {
		b.WriteString(EventLine(e, zone) + "\n")
	}
	return b.String()
}
