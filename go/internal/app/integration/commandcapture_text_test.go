package integration

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// The rules below read a text output as a person reads it: nothing broken
// as printed (a line that ends in a colon with nothing after it, a value
// printed as Go writes an empty or missing one, a question glued to the end
// of a diff), nothing cut that is read whole (a time), and nothing left out
// that the program states it lists (a list's columns, the status members).

var (
	// Go's own text for a missing value or a bad format verb.
	reGoLeftover = regexp.MustCompile(`<nil>|%!|map\[`)
	// An empty list written inside a sentence, not as a value: a value is
	// written after "=", "from", "to", "->" or ":", or is a table cell.
	reEmptyList  = regexp.MustCompile(`\[\]`)
	reEmptyValue = regexp.MustCompile(`(= |from |to |-> |: |is |currently |^|  )\[\]`)
	// A time cut short: the start of a date, then "...".
	reCutTime = regexp.MustCompile(`(^|[\s(])(\d{4}-[0-9: +-]*|20\d{0,2})\.\.\.`)
	// A line that points to more of the same list, or a hint line.
	reMoreLine = regexp.MustCompile(`(?m)^\s*more:`)
	// The zone the default status's host line ends with.
	reZoneEnd = regexp.MustCompile(`  zone [+-]\d\d:\d\d$`)
	// A question asked on a line of its own.
	reOwnQuestion = regexp.MustCompile(`^[A-Z][^.]*\? \[y/N\]`)
)

// specColumns are the columns each list must show, by command: each is in
// the table's header.
var specColumns = map[string][]string{
	"inbox":   {"ID", "STATE", "FROM", "TO", "RECEIVED", "SESSION", "TEXT"},
	"blocked": {"ID", "FROM", "TO", "TIME", "REASON", "SIZE"},
	"status":  {"FOLDER", "STATE", "SESSIONS", "LAST ACTIVE", "EVENTS", "REASON"},
}

// statusFolderMembers and statusSessionMembers are the members the status
// reference lists for each folder (the entry included) and for each of its
// sessions; statusHostMembers those of the host.
var (
	statusFolderMembers = []string{"folder", "state", "reason", "claude_version", "pending_version", "sessions", "last_restart",
		"memory_mb", "logs_mb", "sandbox", "can_bypass_confirmation", "expires", "expiry_blocked", "hook_broken",
		"needs_restart", "other_account", "other_nestbox_version", "limited", "pending_action", "settings_rolled_back", "served_elsewhere", "adding", "new_computer", "not_read"}
	statusSessionMembers = []string{"id", "address", "title", "activity", "last_signal_at"}
	statusHostMembers    = []string{"schema", "host", "observed_at", "zone", "summary", "nestbox", "claude_code", "keeper", "logins", "inbox", "extensions",
		"changes", "folders", "events", "not_read", "usage", "backup", "install", "resources", "limits", "sources"}
)

// textRules holds a text output (not --json) to the rules above. term says
// the run was on a terminal; wide that its window is the default 120
// columns.
func textRules(c *decl.Command, args []string, term, wide bool, shown string) []string {
	shown = stripEscapes(shown)
	var bad []string
	bad = append(bad, bareColons(shown)...)
	bad = append(bad, leftovers(shown)...)
	if m := reMoreLine.FindString(shown); m != "" {
		bad = append(bad, "a line starts with more:")
	}
	if len(args) > 0 && args[0] == "status" && !slices.ContainsFunc(args, func(a string) bool {
		return a == "-v" || a == "--verbose" || a == "--help"
	}) && !strings.HasPrefix(shown, "error: ") {
		if first, _, _ := strings.Cut(shown, "\n"); !reZoneEnd.MatchString(first) {
			bad = append(bad, fmt.Sprintf("the host line does not end with the zone: %q", first))
		}
	}
	if term {
		bad = append(bad, glued(shown)...)
		if m := reCutTime.FindString(shown); m != "" {
			bad = append(bad, fmt.Sprintf("a time is cut: %q", m))
		}
		if c != nil && c.List != nil {
			bad = append(bad, cutTimeHeads(c.List, shown)...)
		}
	}
	full := len(args) > 0 && args[0] == "status" && slices.Contains(args, "-v") // which has another table
	if len(args) > 0 && !full && (!term || wide) && !slices.Contains(args, "-q") {
		name := args[0]
		if heads, ok := specColumns[name]; ok && (len(args) == 1 || strings.HasPrefix(args[1], "-") || name == "status") {
			bad = append(bad, missingHeads(heads, c, shown)...)
		}
	}
	return bad
}

// reHintLine is a hint line of the label form; reCountLine starts a count
// line, which is a hint line when it ends in a hint ("51 more keys at their
// defaults; run ..."). A result line that ends in a hint stays a result line.
var (
	reHintLine  = regexp.MustCompile(`^(Next|What to do|When done|When one is done|To answer one): \S`)
	reCountLine = regexp.MustCompile(`^(\d+|\.\.\. \d+) `)
)

// streamRules holds the two streams of a run to what each carries.
func streamRules(c *decl.Command, res result) []string {
	var bad []string
	out := strings.Split(strings.TrimRight(stripEscapes(res.stdout), "\n"), "\n")
	for _, l := range out {
		if reHintLine.MatchString(l) || reCountLine.MatchString(l) && textfmt.EndsInHint(l) {
			bad = append(bad, fmt.Sprintf("a hint line is on standard output: %q", l))
		}
	}
	if c != nil && c.List != nil && len(out) == 1 && regexp.MustCompile(`^No [^.]*\.$`).MatchString(out[0]) {
		bad = append(bad, fmt.Sprintf("an empty list's line is on standard output: %q", out[0]))
	}
	errText := stripEscapes(res.stderr)
	if c != nil && c.List != nil && len(tableHeads(c.List, errText)) > 0 {
		bad = append(bad, "a table is on standard error")
	}
	for _, l := range strings.Split(errText, "\n") {
		for _, sev := range []string{"error: ", "warning: "} {
			if s, ok := strings.CutPrefix(l, sev); ok && s != textfmt.DiagnosticText(s) {
				bad = append(bad, fmt.Sprintf("%snot one lower-case line without a final period: %q", sev, l))
			}
		}
	}
	return bad
}

// tableHeads are the header lines of the tables of a list in a text: a line
// whose cells, two or more spaces apart, are all heads of the list, by the
// first cell. A free-text column, which a terminal may print under each row
// instead, is left out of the header compared.
func tableHeads(l *decl.List, text string) map[string]string {
	var heads, free []string
	for _, c := range l.Columns {
		heads = append(heads, c.Head)
		if c.Text {
			free = append(free, c.Head)
		}
	}
	out := map[string]string{}
	for _, ln := range strings.Split(text, "\n") {
		cells := regexp.MustCompile(`\s{2,}`).Split(strings.TrimSpace(ln), -1)
		if len(cells) > 1 && !slices.ContainsFunc(cells, func(c string) bool { return !slices.Contains(heads, c) }) {
			out[cells[0]] = strings.Join(slices.DeleteFunc(cells, func(c string) bool { return slices.Contains(free, c) }), "  ")
		}
	}
	return out
}

// bareColons finds a line that ends in a colon with nothing under it: the
// next line is not indented further (a heading's list is).
func bareColons(text string) []string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }
	var bad []string
	for i, l := range lines {
		t := strings.TrimRight(l, " ")
		// "[~/notes]:" is a question with its present value, answered after it.
		if !strings.HasSuffix(t, ":") || strings.HasSuffix(t, "]:") || strings.HasPrefix(t, "$ ") {
			continue
		}
		// A heading's list is indented under it; an indented text that
		// goes on at the same indent was wrapped there.
		if next := i + 1; next < len(lines) && strings.TrimSpace(lines[next]) != "" &&
			(indent(lines[next]) > indent(l) || indent(l) > 0 && indent(lines[next]) == indent(l)) {
			continue
		}
		bad = append(bad, fmt.Sprintf("a line ends in a colon with nothing after it: %q", t))
	}
	return bad
}

// leftovers finds Go's text for a missing value and an empty list written
// inside a sentence ("(now []) now").
func leftovers(text string) []string {
	var bad []string
	for _, l := range strings.Split(text, "\n") {
		if m := reGoLeftover.FindString(l); m != "" {
			bad = append(bad, fmt.Sprintf("%q is printed: %q", m, l))
		}
		if n := len(reEmptyList.FindAllString(l, -1)); n > len(reEmptyValue.FindAllString(l, -1)) {
			bad = append(bad, fmt.Sprintf("an empty list is printed inside a sentence: %q", l))
		}
	}
	return bad
}

// glued finds a [y/N] at the end of a statement of more than one line (a
// diff, a note): the question is then a line of its own. A line wrapped at
// the window continues indented and is no line of its own; a diff's lines
// start with "+", "-" or a space.
func glued(shown string) []string {
	i := strings.Index(shown, "[y/N]")
	if i < 0 {
		return nil
	}
	start := strings.LastIndex(shown[:i], "\n") + 1
	asked := shown[start:]
	if reOwnQuestion.MatchString(asked) {
		return nil
	}
	n := 0
	for _, l := range strings.Split(strings.TrimRight(shown[:start], "\n"), "\n") {
		if l == "" || strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "  -") || strings.HasPrefix(l, "warning: ") {
			continue
		}
		n++
	}
	if n == 0 {
		return nil
	}
	end := strings.Index(asked, "\n")
	if end < 0 {
		end = len(asked)
	}
	return []string{fmt.Sprintf("[y/N] ends a statement of %d lines: %q", n+1, asked[:end])}
}

// cutTimeHeads finds the header of a time column cut short: the column is
// shown whole or not at all.
func cutTimeHeads(l *decl.List, text string) []string {
	var bad []string
	for _, col := range l.Columns {
		if !col.Time {
			continue
		}
		for _, ln := range strings.Split(text, "\n") {
			if !strings.HasPrefix(ln, l.Columns[0].Head+" ") {
				continue
			}
			for _, cell := range regexp.MustCompile(`\s{2,}`).Split(strings.TrimSpace(ln), -1) {
				if strings.HasSuffix(cell, "...") && strings.HasPrefix(col.Head, strings.TrimSuffix(cell, "...")) {
					bad = append(bad, fmt.Sprintf("the time column %s is cut to %q", col.Head, cell))
				}
			}
			break
		}
	}
	return bad
}

// missingHeads lists the columns of specColumns that the table
// does not show: not in the header, and not a free text moved under rows.
func missingHeads(heads []string, c *decl.Command, text string) []string {
	var header string
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, heads[0]+" ") || c != nil && c.List != nil && strings.HasPrefix(ln, c.List.Columns[0].Head+" ") {
			header = ln
			break
		}
	}
	if header == "" {
		return nil // an empty list, which prints its empty line
	}
	var bad []string
	for _, h := range heads {
		if !regexp.MustCompile(`(^|\s)` + regexp.QuoteMeta(h) + `(\s|$)`).MatchString(header) {
			bad = append(bad, fmt.Sprintf("the column %s the list must show is not in the header %q", h, header))
		}
	}
	return bad
}

// statusMembers lists the members the status reference names that a
// status -v --json answer lacks; a member there with its empty value counts.
func statusMembers(doc string) []string {
	var host map[string]json.RawMessage
	var d struct {
		Folders []map[string]json.RawMessage `json:"folders"`
	}
	if json.Unmarshal([]byte(doc), &d) != nil || json.Unmarshal([]byte(doc), &host) != nil {
		return []string{"the status JSON does not read"}
	}
	var bad []string
	for _, m := range statusHostMembers {
		if _, ok := host[m]; !ok {
			bad = append(bad, "the host has no member "+m)
		}
	}
	for _, f := range d.Folders {
		var short string
		_ = json.Unmarshal(f["folder"], &short)
		for _, m := range statusFolderMembers {
			if _, ok := f[m]; !ok {
				bad = append(bad, fmt.Sprintf("folder %s has no member %s", short, m))
			}
		}
		var sessions []map[string]json.RawMessage
		_ = json.Unmarshal(f["sessions"], &sessions)
		for _, s := range sessions {
			for _, m := range statusSessionMembers {
				if _, ok := s[m]; !ok {
					bad = append(bad, fmt.Sprintf("a session of folder %s has no member %s", short, m))
				}
			}
		}
	}
	return bad
}

// TestTheTextRulesCatchWhatTheyAreMadeFor holds each rule above to a good
// and a bad sample.
func TestTheTextRulesCatchWhatTheyAreMadeFor(t *testing.T) {
	if got := bareColons("chg-1  applied  remove cleanupPeriodDays:\nchg-2  applied  x\n"); len(got) != 1 {
		t.Errorf("a row ending in a colon was not found: %v", got)
	}
	if got := bareColons("nestbox settings:\n  a = 1\nOpen events:\n  evt-1 x\n"); len(got) != 0 {
		t.Errorf("a heading with its list under it was found: %v", got)
	}
	if got := leftovers("Set a to [\"x\"] for the host (now []) now.\nv: <nil>\n"); len(got) != 2 {
		t.Errorf("the leftovers were not both found: %v", got)
	}
	if got := leftovers("  folder.deliver = []\nSet a for the host from [] to [\"x\"] now.\nblacklist.flags: [] -> [\"--beta\"]\nweb  -  []  x\n"); len(got) != 0 {
		t.Errorf("an empty list as a value was found: %v", got)
	}
	if got := glued("Set x in f (a new file).\n+{\n+  \"x\": 1\n+} [y/N] y\n"); len(got) != 1 {
		t.Errorf("a [y/N] glued to a diff was not found: %v", got)
	}
	for _, good := range []string{
		"Enable docs: its service starts again now. [y/N] y\n",
		"Set x in f (a new file).\n+{\n+}\nGo ahead? [y/N] y\n",
	} {
		if got := glued(good); len(got) != 0 {
			t.Errorf("%q: found %v", good, got)
		}
	}
	for bad, cut := range map[string]bool{"LAST S...  2026-1...  pid:1": true, "2026-12...": true, "2026-12-16 20:57": false, "session pid:209...": false} {
		if reCutTime.MatchString(bad) != cut {
			t.Errorf("%q: a cut time %v, want %v", bad, !cut, cut)
		}
	}
	l := &decl.List{Columns: []decl.Column{{Head: "ADDRESS"}, {Head: "LAST SIGNAL", Time: true}}}
	if got := cutTimeHeads(l, "ADDRESS  LAST S...\nks/web/1  2026-...\n"); len(got) != 1 {
		t.Errorf("a cut time header was not found: %v", got)
	}
	if got := missingHeads(specColumns["inbox"], nil, "ID  STATE  FROM  TO  RECEIVED  TEXT\nmsg-1  unread  a  b  c  d\n"); len(got) != 1 {
		t.Errorf("the missing SESSION was not found: %v", got)
	}
	if !reMoreLine.MatchString("a\nmore: nestbox x --all\n") || reMoreLine.MatchString("no more: here\n") {
		t.Errorf("the more: line rule")
	}
	if !reZoneEnd.MatchString("box  online  login ok  zone +08:00") || reZoneEnd.MatchString("box  online  login ok") {
		t.Errorf("the zone rule")
	}
	sample := &decl.Command{List: &decl.List{Columns: []decl.Column{{Head: "ID"}, {Head: "CODE"}}}}
	if got := streamRules(sample, result{stdout: "No open events.\n"}); len(got) != 1 {
		t.Errorf("an empty list's line on standard output was not found: %v", got)
	}
	if got := streamRules(sample, result{stdout: "ID  CODE\nevt-1  x\n", stderr: "\nWhen done: nestbox events ack evt-1\n"}); len(got) != 0 {
		t.Errorf("a good run: %v", got)
	}
	if got := streamRules(nil, result{stdout: "x\nNext: nestbox add <path>\n", stderr: "error: No folder named x.\n"}); len(got) != 2 {
		t.Errorf("a hint on standard output and a capitalised error were not both found: %v", got)
	}
	if got := streamRules(nil, result{stdout: "51 more keys at their defaults; run 'nestbox settings keys' to list them.\n"}); len(got) != 1 {
		t.Errorf("a count line ending in a hint on standard output was not found: %v", got)
	}
	if got := streamRules(nil, result{stdout: "journal was added, but its service is not online yet; run 'nestbox status' to check.\n"}); len(got) != 0 {
		t.Errorf("a result line ending in a hint was taken for a hint line: %v", got)
	}
	if h := tableHeads(&decl.List{Columns: []decl.Column{{Head: "ID"}, {Head: "CODE"}}}, "ID  CODE\nevt-1  x\n"); h["ID"] != "ID  CODE" {
		t.Errorf("the table header was not found: %v", h)
	}
	if got := statusMembers(`{"host":"m","folders":[{"folder":"web","sessions":[{"id":"x"}]}]}`); len(got) < 3 {
		t.Errorf("the missing status members were not found: %v", got)
	}
}
