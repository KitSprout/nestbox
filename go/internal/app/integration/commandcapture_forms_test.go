package integration

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
)

// The rules below hold one fact to one form in every output and hold what an
// output says to what the program declares and to what its --json form
// lists. Each is stated where it is checked.

var (
	// A time in a text: the date with its year and the time to the minute,
	// with no zone (the default status gives the zone once). An ISO time
	// with a T, seconds, or an offset after it is another form of the same
	// fact.
	reTextISO  = regexp.MustCompile(`\b\d{4}-\d\d-\d\dT\d\d:\d\d`)
	reTextZone = regexp.MustCompile(`\b\d{4}-\d\d-\d\d \d\d:\d\d(:\d\d| ?[+-]\d\d:?\d\d\b| ?UTC\b| ?Z\b)`)
	// A time with no year: a month and day, then the time.
	reTextNoYear = regexp.MustCompile(`(^|[^\d-])\d\d-\d\d \d\d:\d\d\b`)
	// A duration in whole seconds or minutes that a larger unit writes.
	reWholeUnit = regexp.MustCompile(`(?:^|[\s"(=])(\d+)([smh])\b`)
	// A command a text names: "nestbox" then words, up to the end of the
	// phrase.
	reNamed = regexp.MustCompile("nestbox((?: +(?:<[^>]+>|\\[[^\\]]*\\]|-{1,2}[a-z][a-z-]*|[a-z0-9][\\w./*:-]*|\\|))+)")
	// A placeholder of a help text.
	rePlaceholder = regexp.MustCompile(`<([a-z][a-z-]*)>`)
)

// sharedFlags are the options every command takes, by the table of shared
// options.
var sharedFlags = []string{"json", "plain", "help", "fields", "limit", "q"}

// formRules checks one output for the rules of one form for one fact.
func formRules(args []string, res result, isJSON bool) []string {
	var bad []string
	shown := stripEscapes(res.stdout + res.stderr)
	// logs, time and diag perf keep their own precision: seconds or
	// milliseconds, and the zone in time.
	logs := len(args) > 0 && (args[0] == "logs" || args[0] == "time" || len(args) > 1 && args[0] == "diag" && args[1] == "perf")
	if isJSON {
		// Rule: a time in JSON is RFC 3339 in UTC ("Z"); only the local
		// time of the time command, "now", carries the host's offset.
		walkJSON(jsonDocument(shown), "", func(key string, v any) {
			s, ok := v.(string)
			if !ok || !strings.Contains(s, "T") {
				return
			}
			if _, err := time.Parse(time.RFC3339Nano, s); err == nil && !strings.HasSuffix(s, "Z") && key != "now" {
				bad = append(bad, fmt.Sprintf("the JSON time %s=%q is not in UTC", key, s))
			}
		})
	} else if !logs {
		// Rule: a time in a text is "2026-12-16 18:38": with its year, to
		// the minute, without a zone; never ISO with a T.
		for _, l := range strings.Split(shown, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "{") || strings.HasPrefix(strings.TrimSpace(l), "\"") {
				continue // a JSON document shown on a terminal
			}
			if m := reTextISO.FindString(l); m != "" {
				bad = append(bad, fmt.Sprintf("an ISO time in a text: %q", l))
			}
			if m := reTextZone.FindString(l); m != "" {
				bad = append(bad, fmt.Sprintf("a time with seconds or a zone in a text: %q", l))
			}
			if m := reTextNoYear.FindString(l); m != "" {
				bad = append(bad, fmt.Sprintf("a time without its year in a text: %q", l))
			}
		}
	}
	// Rule: a duration is written in its largest whole unit, up to days:
	// 60s is 1m, 120m is 2h, 48h is 2d. A value the command line gave is
	// shown as given.
	for _, m := range reWholeUnit.FindAllStringSubmatch(shown, -1) {
		n, _ := strconv.Atoi(m[1])
		per := 60
		if m[2] == "h" {
			if isJSON {
				continue // JSON keeps the settings' form
			}
			per = 24
		}
		if n > 0 && n%per == 0 && !slices.Contains(args, m[1]+m[2]) {
			bad = append(bad, fmt.Sprintf("the duration %s%s has a larger whole unit", m[1], m[2]))
		}
	}
	return bad
}

// walkJSON calls f for every member of a JSON document (or of each line of
// JSON Lines) with its key.
func walkJSON(doc, key string, f func(key string, v any)) {
	var v any
	if json.Unmarshal([]byte(doc), &v) != nil {
		for _, l := range strings.Split(doc, "\n") {
			if json.Unmarshal([]byte(l), &v) == nil {
				walkValue(v, key, f)
			}
		}
		return
	}
	walkValue(v, key, f)
}

func walkValue(v any, key string, f func(string, any)) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			walkValue(e, k, f)
		}
	case []any:
		for _, e := range x {
			walkValue(e, key, f)
		}
	default:
		f(key, v)
	}
}

// namedCommands checks every command a text names ("nestbox <words>", a
// to-do, a next step, an example): its words are a declared command form,
// and each option it writes is one that command declares or every command
// takes. Prose that only starts with the word nestbox ("nestbox keeps")
// names no command and is left alone.
func namedCommands(declared map[string]decl.Command, text string) []string {
	first := map[string]bool{}
	for n := range declared {
		first[strings.Fields(n)[0]] = true
	}
	var bad []string
	for _, m := range reNamed.FindAllStringSubmatch(text, -1) {
		words := strings.Fields(m[1])
		if len(words) == 0 || !first[words[0]] {
			continue
		}
		name := ""
		for i := len(words); i > 0; i-- {
			if _, ok := declared[strings.Join(words[:i], " ")]; ok {
				name = strings.Join(words[:i], " ")
				words = words[i:]
				break
			}
		}
		if name == "" {
			bad = append(bad, fmt.Sprintf("%q names no declared command", "nestbox"+m[1]))
			continue
		}
		c := declared[name]
		for _, w := range words {
			if w == "|" {
				break // a synopsis's other form
			}
			if !strings.HasPrefix(w, "-") {
				continue
			}
			flag := strings.TrimLeft(w, "-")
			ok := slices.Contains(sharedFlags, flag) || c.PassArgs || // another program's options
				flag == "verbose" && c.JSON != nil && !c.JSONLines // every query with a form of its JSON takes it
			for _, f := range c.Flags {
				ok = ok || f.Name == flag
			}
			if !ok {
				bad = append(bad, fmt.Sprintf("%q gives %s, which nestbox %s does not declare", "nestbox"+m[1], w, name))
			}
		}
	}
	return bad
}

// declaredPlaceholders are the argument names the declarations use: the
// placeholders of every synopsis and every option's value.
func declaredPlaceholders(declared map[string]decl.Command) map[string]bool {
	out := map[string]bool{}
	for _, c := range declared {
		for _, m := range rePlaceholder.FindAllStringSubmatch(c.Synopsis, -1) {
			out[m[1]] = true
		}
		for _, f := range c.Flags {
			if f.Value != "" {
				out[f.Value] = true
			}
		}
	}
	return out
}

// helpPlaceholders checks that every placeholder a help text writes is one of
// the declared argument names: <folder> where the declarations say <name> is
// another name for the same thing.
func helpPlaceholders(known map[string]bool, text string) []string {
	var bad []string
	for _, m := range rePlaceholder.FindAllStringSubmatch(text, -1) {
		if !known[m[1]] && m[1] != "command" && m[1] != "noun" {
			bad = append(bad, fmt.Sprintf("the placeholder <%s> is no declared argument name", m[1]))
		}
	}
	return bad
}

// countRules holds the count lines of a text output to the --json form of the
// same command line: a table's rows (with a cut's "... n more") to the rows
// the JSON lists, and each count line to the items it counts.
func countRules(c *decl.Command, text, jsonText string) []string {
	var bad []string
	var doc map[string]any
	var arr []any
	if json.Unmarshal([]byte(jsonText), &doc) != nil && json.Unmarshal([]byte(jsonText), &arr) != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if c != nil && c.List != nil {
		rows := arr
		if member := c.List.Rows; member != "" {
			if c.Shaped() {
				member = decl.Rows
			}
			rows, _ = doc[member].([]any)
		}
		total := len(rows)
		if t, ok := doc["total"].(float64); ok {
			total = int(t)
		}
		head := c.List.Columns[0].Head + " "
		n, more, ended := -1, 0, false
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, head) && n < 0:
				n = 0
			case strings.HasPrefix(l, "2> ... "):
				fmt.Sscanf(strings.TrimPrefix(l, "2> ... "), "%d more", &more)
			case l == "" && n >= 0 && c.List.Below != nil:
				ended = true // the paragraphs below the table are no rows
			case n >= 0 && !ended && strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "2> ") && l != c.List.Footer.Line(""):
				n++
			}
		}
		if n >= 0 && n+more != total {
			bad = append(bad, fmt.Sprintf("the table has %d rows and %d more, the JSON %d", n, more, total))
		}
	}
	count := func(re string) (int, bool) {
		m := regexp.MustCompile(re).FindStringSubmatch(text)
		if m == nil {
			return 0, false
		}
		n, _ := strconv.Atoi(m[1])
		return n, true
	}
	if doc["claude_code"] != nil && strings.Contains(text, "\n\nHost, read ") { // the full status
		length := func(v any) int { l, _ := v.([]any); return len(l) }
		active := 0
		folders, _ := doc["folders"].([]any)
		for _, f := range folders {
			m, _ := f.(map[string]any)
			sessions, _ := m["sessions"].([]any)
			for _, s := range sessions {
				if s, _ := s.(map[string]any); s["activity"] != nil {
					active++
				}
			}
			if row := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(fmt.Sprint(m["folder"])) + `(  |, read )`); strings.Contains(text, "\nFolders, read ") && !row.MatchString(text) {
				bad = append(bad, fmt.Sprintf("the folder %v has no row", m["folder"]))
			}
		}
		for re, want := range map[string]int{`(\d+) limits? appl`: length(doc["limits"]), `(\d+) open events?;`: length(doc["events"]), `(\d+) active sessions?;`: active} {
			if n, _ := count(re); n != want {
				bad = append(bad, fmt.Sprintf("%d counted by %s, %d in the JSON", n, re, want))
			}
		}
		// A feature that is off is one word, off.
		for label, path := range map[string][]string{"Usage history": {"usage", "recording", "on"}, "Backup": {"backup", "destination"},
			"Nestbox updates": {"nestbox", "mode"}, "Claude Code updates": {"claude_code", "mode"}} {
			v := any(doc)
			for _, k := range path {
				m, _ := v.(map[string]any)
				v = m[k]
			}
			if isOff := v == nil || v == false || v == "off"; isOff != regexp.MustCompile(`(?m)^  `+label+`: +off$`).MatchString(text) {
				bad = append(bad, fmt.Sprintf("%s is %v in the JSON, and off in the text otherwise", label, v))
			}
		}
	}
	claude, _ := doc["claude_code"].(map[string]any)
	if files, ok := claude["files"].([]any); ok {
		absent := 0
		for _, f := range files {
			if fm, _ := f.(map[string]any); fm["state"] == "absent" {
				absent++
			}
		}
		if n, ok := count(`(\d+) files? absent`); ok && n != absent {
			bad = append(bad, fmt.Sprintf("%d files absent counted, %d in the JSON", n, absent))
		}
		if n, ok := count(`(\d+) settings at their default`); ok {
			def := 0
			nb, _ := doc["nestbox"].([]any)
			for _, s := range nb {
				if sm, _ := s.(map[string]any); sm["level"] == "default" {
					def++
				}
			}
			if n != def {
				bad = append(bad, fmt.Sprintf("%d settings at their default counted, %d in the JSON", n, def))
			}
		}
	}
	if n, ok := count(`(\d+) allow rules? nestbox wrote`); ok {
		// The settings in effect count those in effect; the settings by
		// file those of the files.
		counted := jsonText
		if e := claude["effective"]; e != nil {
			b, _ := json.Marshal(e)
			counted = string(b)
		}
		own := strings.Count(counted, `"mcp__plugin_nestbox_`)
		if n != own {
			bad = append(bad, fmt.Sprintf("%d own allow rules counted, %d in the JSON", n, own))
		}
	}
	return bad
}

// TestTheFormRulesCatchWhatTheyAreMadeFor holds each new rule to a good and
// a bad sample.
func TestTheFormRulesCatchWhatTheyAreMadeFor(t *testing.T) {
	for _, c := range []struct {
		out  string
		json bool
		bad  bool
	}{
		{"refused at 2026-12-16T10:38:18Z because", false, true},
		{"Next: 2026-12-17 03:30\n", false, false},
		{"Next: 2026-12-17 03:30 +08:00\n", false, true},
		{"Next: 2026-12-17 03:30 UTC\n", false, true},
		{"2026-12-16 18:38:26, time zone X", false, true},
		{"2026-12-16 18:38:26+08:00, time zone X", false, true},
		{"since 12-16 18:38\n", false, true},
		{`{"created_at":"2026-12-16T18:38:18.86+08:00"}`, true, true},
		{`{"created_at":"2026-12-16T10:38:18.86Z","now":"2026-12-16T18:38:26+08:00"}`, true, false},
		{`DEFAULT "60s"`, false, true},
		{`DEFAULT "1m" and 90s`, false, false},
		{"waits 120m", false, true},
		{"keep_age = 2160h", false, true},
		{"keep_age = 90d, waits 36h", false, false},
	} {
		got := formRules([]string{"x"}, result{stdout: c.out}, c.json)
		if (len(got) > 0) != c.bad {
			t.Errorf("%q: %v", c.out, got)
		}
	}
	declared := map[string]decl.Command{
		"events ack": {Name: "events ack"}, "events": {Name: "events", Flags: []decl.Flag{{Name: "all"}}},
		"status": {Name: "status", Synopsis: "nestbox status [<name>] [-v]", Flags: []decl.Flag{{Name: "v", Short: true}}},
	}
	for text, bad := range map[string]bool{
		"Acknowledge an event with nestbox events ack <id>.": false,
		"nestbox events --all --json lists them":             false,
		"nestbox events --every lists them":                  true,
		"nestbox evnts lists them":                           false, // not a command word: prose
		"nestbox events acknowledge evt-1":                   false,
		"Run nestbox status -v":                              false,
		"nestbox keeps a service running":                    false,
	} {
		if got := namedCommands(declared, text); (len(got) > 0) != bad {
			t.Errorf("%q: %v", text, got)
		}
	}
	known := declaredPlaceholders(declared)
	if len(helpPlaceholders(known, "restart <folder>")) == 0 || len(helpPlaceholders(known, "status <name>")) != 0 {
		t.Error("the placeholder rule")
	}
	status := &decl.Command{Name: "status"}
	doc := `{"host":"m","nestbox":{"version":"1","mode":"off"},"claude_code":{"version":"2","mode":"auto"},"keeper":{"state":"running"},"limits":[{},{}],` +
		`"usage":{"recording":{"on":false,"interval":"10m"}},"backup":{"destination":null},"events":[{}],` +
		`"folders":[{"folder":"web","sessions":[{"activity":"idle"},{"activity":null}]}]}`
	const head = "m  online\n\nHost, read 2026-12-16 18:00\n  Nestbox updates:     off\n  Claude Code updates: auto\n"
	if got := countRules(status, head+"  Usage history:       off\n  Backup:              off\n\nFolders, read 2026-12-16 18:00\nFOLDER  MARKS\nweb  -\n\n"+
		"1 open event; run 'nestbox events' to list it.\n1 active session; run 'nestbox sessions' to list it.\n3 values at their normal state are not shown, and 2 limits apply; run 'nestbox status --json --verbose' to list them.\n", doc); len(got) != 0 {
		t.Errorf("a good status: %v", got)
	}
	if got := countRules(status, head+"  Usage history:       off, every 10m\n\nFolders, read 2026-12-16 18:00\nFOLDER  MARKS\n\n2 active sessions; run 'nestbox sessions' to list them.\n3 limits apply; run 'nestbox status --json --verbose' to list them.\n", doc); len(got) != 6 {
		t.Errorf("a bad status: %v", got)
	}
	list := &decl.Command{Name: "blocked", List: &decl.List{Rows: "entries", Columns: []decl.Column{{Head: "ID"}}}}
	if got := countRules(list, "ID  FROM\nblk-1  a\n", `{"entries":[{},{}],"total":2}`); len(got) != 1 {
		t.Errorf("a short table: %v", got)
	}
	list.List.Below = func([]map[string]json.RawMessage) []string { return nil }
	below := "ID  FROM\nblk-1  a\nblk-2  a\n\na: What happened.\n"
	for rows, want := range map[string]int{`[{},{}]`: 0, `[{},{},{}]`: 1} {
		if got := countRules(list, below, `{"entries":`+rows+`}`); len(got) != want {
			t.Errorf("a table with paragraphs below and the rows %s: %v", rows, got)
		}
	}
}
