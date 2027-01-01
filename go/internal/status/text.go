package status

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// Text is the full status for people, in the zone given (the host's): the host line, the
// host's values a line each, the folders as one table, the services of extensions, and
// below them how much is listed elsewhere. A value at its normal state is left out and
// counted; a value read well before its block is followed by when it was read, and one
// that could not be read by where it is read from.
func Text(d Doc, zone *time.Location) string {
	var b strings.Builder
	WriteText(textfmt.New(&b, textfmt.Plain, 0), d, zone, "")
	return b.String()
}

// WriteText writes the full status to out. A folder that was named has lines of its own in
// place of the table, and the changes that wait are left out.
func WriteText(out decl.Out, d Doc, zone *time.Location, folder string) {
	d = plain(d)
	at, _ := timeOf(d.Host["observed_at"])
	t := &texter{zone: zone, doc: d, out: out, at: at}
	out.Heading(hostLine(d) + "  zone " + textfmt.Zone(at, zone))
	out.Blank()
	t.host()
	if folder == "" {
		t.folders()
	} else {
		t.folder()
	}
	t.serviceTables()
	t.counts(folder)
}

type texter struct {
	zone *time.Location
	doc  Doc
	out  decl.Out
	at   time.Time // when the status was made
	left int       // the values at their normal state, which are not shown
	// shared are the marks that every folder has, by their words: a line of the host.
	shared []string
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

// normal tells whether a value is at its normal state: nothing, an empty text or list,
// false, zero, or an object whose members are all so.
func normal(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		for k, e := range x {
			if k != decl.NotRead && !normal(e) {
				return false
			}
		}
		return true
	}
	return false
}

// StaleAfter is how much earlier than its block a value must have been read for
// its line to say when: a value sampled a minute or two before is as current as
// the block.
//
//nestbox:fixed status_stale_after
const StaleAfter = 5 * time.Minute

// readNote is ", read <time>" for the value at a path that was read well before the
// status was made, else nothing.
func (t *texter) readNote(path string) string {
	src, own := t.doc.Sources[path]
	if object, _, in := strings.Cut(path, "."); in && !own {
		src = t.doc.Sources[object] // it was read with its object
	}
	if src.ReadAt.IsZero() || t.at.Sub(src.ReadAt) < StaleAfter {
		return ""
	}
	return ", read " + t.time(src.ReadAt)
}

// silent is what stands for the value at a path that could not be read.
func (t *texter) silent(path string) string { return unknownFrom(t.doc, path) + t.readNote(path) }

func (t *texter) time(v any) string {
	at, ok := timeOf(v)
	if !ok {
		return ""
	}
	return textfmt.Time(at, t.zone)
}

func homePath(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		return textfmt.HomePath(path, home)
	}
	return path
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// spaced is a code in words.
func spaced(code string) string { return strings.ReplaceAll(code, "_", " ") }

// line is one line of a block.
type line struct{ label, value string }

// lines writes a block's lines, their values aligned.
func (t *texter) lines(ls []line) {
	width := 0
	for _, l := range ls {
		width = max(width, len(l.label)+1)
	}
	for _, l := range ls {
		t.out.Line(2, width+3, fmt.Sprintf("%-*s %s", width, l.label+":", l.value))
	}
}

// host writes the host's lines.
func (t *texter) host() {
	t.out.Heading("Host, read " + t.time(t.at))
	var ls []line
	for _, x := range hostLines {
		in, name := t.doc.Host, x.path
		if object, member, deeper := strings.Cut(x.path, "."); deeper {
			in, name = obj(t.doc.Host[object]), member
		}
		v, given := in[name]
		switch {
		case !given:
		case unread(in, name):
			ls = append(ls, line{x.label, t.silent(x.path)})
		default:
			said := x.says(t, v, in)
			if l := kindOf(in).LastSwitch; strings.HasSuffix(x.path, ".last_switch") && l != nil {
				x.label = strings.Replace(x.label, "switch", textfmt.SwitchWord(l.From, l.To), 1)
			}
			for i, s := range said {
				if i == len(said)-1 {
					s += t.readNote(x.path)
				}
				ls = append(ls, line{x.label, s})
			}
		}
	}
	t.countHost()
	ls = append(ls, t.others()...)
	ls = append(ls, t.everywhere()...)
	t.lines(ls)
}

// hostValue is a line of the host's block: its label, the value it is of, by its path, and
// what is said of that, a line for each text; none for a value at its normal state. in is
// the object that the value stands in.
type hostValue struct {
	label, path string
	says        func(t *texter, v any, in map[string]any) []string
}

// hostLines are the lines of the host's block, in their order.
var hostLines = []hostValue{
	{"Keeper", "keeper.state", func(t *texter, v any, in map[string]any) []string {
		if v == Unknown {
			return []string{t.silent("keeper")}
		}
		if since := t.time(in["since"]); since != "" {
			return []string{str(v) + " since " + since}
		}
		return []string{str(v)}
	}},
	{claudeName, "claude_code.state", func(_ *texter, v any, in map[string]any) []string {
		if str(v) == "ok" || str(v) == "" {
			return nil
		}
		return []string{strings.TrimPrefix(str(in["version"])+", ", ", ") + spaced(str(v))}
	}},
	{"Nestbox updates", "nestbox.mode", (*texter).updates},
	{"Nestbox switch", "nestbox.switch", (*texter).switching},
	{"Last nestbox switch", "nestbox.last_switch", (*texter).switched},
	{"Claude Code updates", "claude_code.mode", (*texter).updates},
	{"Claude Code switch", "claude_code.switch", (*texter).switching},
	{"Last Claude Code switch", "claude_code.last_switch", (*texter).switched},
	{"Claude Code lacks", "claude_code.missing", func(_ *texter, v any, _ map[string]any) (out []string) {
		for _, m := range list(v) {
			out = append(out, str(obj(m)["what"])+", so "+str(obj(m)["instead"]))
		}
		return out
	}},
	{"Login", "logins", (*texter).logins},
	{"Inbox", "inbox.unread", func(t *texter, _ any, in map[string]any) []string { return said(inboxWords(in, t.out.Address)) }},
	{"Entry sees senders only", "inbox.entry_sender_only", yes},
	{"Blocked content", "inbox.blocked", func(t *texter, v any, _ map[string]any) []string {
		m := obj(v)
		n := count(m["count"])
		if n == 0 {
			return nil
		}
		s := fmt.Sprintf("%d %s, %s", n, plural(n, "item", "items"), textfmt.Size(int64(count(m["bytes"]))))
		if oldest := t.time(m["oldest_at"]); oldest != "" {
			s += ", oldest " + oldest
		}
		return []string{s}
	}},
	{"Extensions in problem", "extensions.problem", names},
	{"Reports late for", "extensions.late_reports", names},
	{"Usage history", "usage.recording", func(t *texter, v any, _ map[string]any) []string {
		m := obj(v)
		if m == nil {
			return nil
		}
		if !is(m["on"]) {
			return []string{off}
		}
		s := "on, every " + str(m["interval"])
		if unread(m, "last_record_at") {
			s += ", last reading unknown"
		} else if last := t.time(m["last_record_at"]); last != "" {
			s += ", last reading " + last
		}
		return []string{s}
	}},
	{"Backup", "backup.destination", func(_ *texter, v any, _ map[string]any) []string {
		if str(v) == "" {
			return []string{off}
		}
		return []string{homePath(str(v))}
	}},
	{"Command link", "install.link", func(_ *texter, v any, _ map[string]any) []string {
		m := obj(v)
		if path := str(m["path"]); path != "" {
			return []string{str(m["state"]) + ": " + homePath(path)}
		}
		return nil
	}},
	{"Start at boot", "install.start_at_boot", (*texter).boot},
	{"Claude Code's files", "resources.claude_logs_outside", func(t *texter, v any, _ map[string]any) []string {
		if t.fewFiles(v) {
			return nil
		}
		return []string{textfmt.Size(int64(count(obj(v)["bytes"]))) + " of sessions in " + homePath(str(obj(v)["path"])) + ", outside nestbox's log limits"}
	}},
}

// off is a feature that is turned off, whatever else is known of it.
const off = "off"

func said(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func yes(_ *texter, v any, _ map[string]any) []string {
	if is(v) {
		return []string{"yes"}
	}
	return nil
}

func names(_ *texter, v any, _ map[string]any) []string { return said(strings.Join(texts(v), ", ")) }

// kindOf is how the versions of a program stand, read back from its object.
func kindOf(in map[string]any) (k api.KindVersions) {
	_ = into(in, &k)
	return k
}

// updates is how the updates of a program stand: the mode, what the last check found, when
// it was, and since when the checks fail, with a warning once that is long.
func (t *texter) updates(v any, in map[string]any) []string {
	if str(v) == "" {
		return nil
	}
	if str(v) == off {
		return []string{off}
	}
	s := str(v)
	if channel := str(in["channel"]); channel != "" {
		s += ", channel " + channel
	}
	if str(in["updated_by"]) == "platform" {
		s += ", installed by the platform"
	}
	k := kindOf(in)
	if k.Switch == nil {
		s += "; " + k.StandingOf(str(in["version"])).Text()
		if last := str(in["last_try"]); last != "" {
			s += "; " + last
		}
	}
	if last := t.time(k.LastCheckAt); last != "" {
		s += "; last check " + last
	}
	if since, failing := timeOf(k.CheckFailedSince); failing {
		s += "; "
		if t.at.Sub(since) >= t.doc.CheckFailedAfter {
			s += "warning: "
		}
		s += "no check has succeeded since " + t.time(since)
	}
	return []string{s}
}

func (t *texter) switching(v any, in map[string]any) []string {
	if v == nil {
		return nil
	}
	return []string{textfmt.SwitchText(kindOf(in), t.zone)}
}

func (t *texter) switched(v any, in map[string]any) []string {
	l := kindOf(in).LastSwitch
	if l == nil {
		return nil
	}
	s := textfmt.LastSwitchText(l, t.zone, t.out.Address)
	if n := len(l.Notes); n > 0 {
		s += fmt.Sprintf("; nestbox version has %d %s on it", n, plural(n, "note", "notes"))
	}
	return []string{s}
}

func (t *texter) logins(v any, _ map[string]any) (out []string) {
	for _, x := range list(v) {
		m := obj(x)
		s := str(m["state"])
		if s == Unknown {
			out = append(out, t.silent("logins"))
			continue
		}
		e := obj(m["expires"])
		switch early, late := t.time(e["earlier"]), t.time(e["later"]); {
		case e["earlier"] == Unknown || e["later"] == Unknown:
			s += ", expiry unknown"
		case early == "":
		case early == late:
			s += ", expires " + early
		default:
			s += ", expires between " + early + " and " + late
		}
		if account := str(m["account"]); account != "" {
			s += ", account " + account
		}
		if is(m["account_changed"]) {
			s += ", another account than before"
		}
		out = append(out, s)
	}
	return out
}

func (t *texter) boot(v any, in map[string]any) []string {
	m := obj(v)
	if m == nil {
		return nil
	}
	s := spaced(str(m["state"]))
	if str(m["state"]) == "ok" {
		switch str(m["when"]) {
		case "boot":
			s += " at boot"
		case "none":
			s += ", not at boot"
			if todo := str(m["todo"]); todo != "" {
				s += " (" + todo + ")"
			}
		}
	}
	if by := str(m["by"]); by != "" {
		s += ", started by " + by
	}
	if checked := t.time(m["checked_at"]); checked != "" {
		s += ", checked " + checked
	}
	// The system service's name, to find it in launchctl or systemctl.
	if name := str(obj(in["system_service"])["name"]); name != "" {
		s += ", system service " + name
	}
	return []string{s}
}

// countHost counts the host's values that are at their normal state and not shown, each
// member of an object for itself. A feature that is off is shown, and so are the lists.
func (t *texter) countHost() {
	each := func(before string, in map[string]any) {
		for k, v := range in {
			switch path := before + k; {
			case k == decl.NotRead, unread(in, k), before == "" && isObject(k):
			case path == "limits", path == "logins", path == "backup.destination", path == "usage.recording", path == "install.start_at_boot":
			case normal(v), path == "claude_code.state" && v == "ok", path == "nestbox.updated_by" && v == "nestbox",
				path == "resources.claude_logs_outside" && t.fewFiles(v):
				t.left++
			}
		}
	}
	each("", t.doc.Host)
	for k, v := range t.doc.Host {
		if isObject(k) {
			each(k+".", obj(v))
		}
	}
}

// fewFiles says that Claude Code's files outside the data location are at their normal
// state: below the cap that nestbox's own logs have as set.
func (t *texter) fewFiles(v any) bool {
	m := obj(v)
	limit, capped := m["limit_mb"].(float64)
	b, _ := m["bytes"].(float64)
	return !capped || b < limit*(1<<20)
}

// others are lines for what a module gives and the answer's form does not have.
func (t *texter) others() (out []line) {
	for _, path := range Unplaced(t.doc.Host) {
		in, name := t.doc.Host, path
		if object, member, deeper := strings.Cut(path, "."); deeper {
			in, name = obj(t.doc.Host[object]), member
		}
		switch {
		case name == rowsField: // it has a block of its own
		case unread(in, name):
			out = append(out, line{path, t.silent(path)})
		case !normal(in[name]):
			out = append(out, line{path, asText(in[name], t.zone) + t.readNote(path)})
		}
	}
	return out
}

// asText writes a value of which nothing is known in one line.
func asText(v any, zone *time.Location) string {
	switch x := v.(type) {
	case string:
		if at, ok := timeOf(x); ok {
			return textfmt.Time(at, zone)
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = asText(e, zone)
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		var parts []string
		for _, k := range orderedKeys(x, nil) {
			if k != decl.NotRead && !normal(x[k]) {
				parts = append(parts, spaced(k)+" "+asText(x[k], zone))
			}
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprint(v)
}
