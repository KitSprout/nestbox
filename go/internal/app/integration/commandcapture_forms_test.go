package integration

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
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
	if doc["claude_code"] != nil && doc["keeper"] != nil {
		doc = statusDocument(doc)
		host, _ := doc["host"].(map[string]any)
		if n, ok := count(`(\d+) limits? appl`); ok {
			if l, _ := host["limits"].([]any); len(l) != n {
				bad = append(bad, fmt.Sprintf("%d limits counted, %d in the JSON", n, len(l)))
			}
		}
		// The count line of each block of the full status.
		blocks := strings.Split(text, "\n\n")
		folders, _ := doc["folders"].([]any)
		for _, b := range blocks {
			n, ok := countIn(b)
			if !ok {
				continue
			}
			var obj map[string]any
			version := ""
			if strings.HasPrefix(b, "Host, read ") {
				obj = host
			} else {
				for _, f := range folders {
					fm, _ := f.(map[string]any)
					if strings.HasPrefix(b, fmt.Sprint(fm["short"])+", read ") {
						obj = fm
					}
				}
				cc, _ := host["claude_code"].(map[string]any)
				version, _ = cc["version"].(string)
			}
			if obj == nil {
				continue
			}
			if want := normalCount(obj, version); want != n {
				bad = append(bad, fmt.Sprintf("a block counts %d values at their normal state, the JSON holds %d:\n%s", n, want, b))
			}
			// A feature that is off is one word, off.
			for k, v := range obj {
				if on, has := switchOn(k, v); has && !on && !regexp.MustCompile(`(?m)^  `+k+`: +off(: | +\[|$)`).MatchString(b) {
					bad = append(bad, fmt.Sprintf("%s is off in the JSON and not the one word off in the text", k))
				}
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

// statusDocument is the document the full text is made from, of what
// nestbox status --json --verbose gives: the host's values in a section of
// their own, the members under the names of the document, unknown for a value
// that was not read.
func statusDocument(answer map[string]any) map[string]any {
	section := func(m map[string]any, names map[string]string) map[string]any {
		out := map[string]any{}
		unread, _ := m["not_read"].([]any)
		for k, v := range m {
			name := k
			if n, ok := names[k]; ok {
				name = n
			}
			if name != "" {
				if out[name] = v; slices.Contains(unread, any(k)) {
					out[name] = "unknown"
				}
			}
		}
		return out
	}
	host := map[string]any{}
	part := func(object string, labels map[string]string) { // the values of an object that have a line of their own
		m, _ := answer[object].(map[string]any)
		for k, v := range section(m, map[string]string{"not_read": ""}) {
			if label, ok := labels[k]; ok {
				host[label] = v
			}
		}
	}
	rest := func(label, object string, without map[string]string) {
		if m, ok := answer[object].(map[string]any); ok {
			without["not_read"] = ""
			host[label] = section(m, without)
		}
	}
	for label, field := range map[string]string{"name": "host", "summary": "summary", "observed_at": "observed_at", "keeper": "keeper", "logins": "logins", "limits": "limits"} {
		host[label] = answer[field]
	}
	part("claude_code", map[string]string{"missing": "claude_missing"})
	part("extensions", map[string]string{"problem": "extension_problem", "late_reports": "late_reports"})
	part("install", map[string]string{"link": "link", "start_at_boot": "start_at_boot"})
	part("usage", map[string]string{"recording": "usage_recording"})
	part("resources", map[string]string{"claude_logs_outside": "claude_logs_outside"})
	part("inbox", map[string]string{"entry_sender_only": "entry_sender_only", "blocked": "blocked"})
	rest("extensions", "extensions", map[string]string{"problem": "", "late_reports": ""})
	rest("backup", "backup", map[string]string{})
	rest("inbox", "inbox", map[string]string{"entry_sender_only": "", "blocked": ""})
	cc, _ := answer["claude_code"].(map[string]any)
	host["claude_code"] = map[string]any{"state": cc["state"], "version": cc["version"]}
	for label, object := range map[string]string{"claude_update": "claude_code", "nestbox_update": "nestbox"} {
		if m, _ := answer[object].(map[string]any); m["mode"] != nil {
			host[label] = m
		}
	}
	folders := []any{}
	list, _ := answer["folders"].([]any)
	for _, f := range list {
		m, _ := f.(map[string]any)
		folders = append(folders, section(m, map[string]string{"folder": "short", "claude_version": "version", "not_read": ""}))
	}
	return map[string]any{"host": host, "folders": folders}
}

func countIn(block string) (int, bool) {
	m := regexp.MustCompile(`(?m)^  (\d+) values? at (?:their|its) normal state (?:are|is) not shown`).FindStringSubmatch(block)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	return n, true
}

// statusSwitches are the fields of the full status that hold a feature's
// switch, and how its JSON says the feature is on.
var statusSwitches = map[string]func(any) (on, has bool){
	"usage_recording":   memberIs("on", func(x any) bool { return x == true }),
	"sandbox":           memberIs("in_effect", func(x any) bool { return x == true }),
	"backup":            memberIs("destination", func(x any) bool { return x != nil }),
	"claude_update":     memberIs("mode", func(x any) bool { return x != "off" }),
	"nestbox_update":    memberIs("mode", func(x any) bool { return x != "off" }),
	"entry_sender_only": func(v any) (bool, bool) { b, ok := v.(bool); return b, ok },
}

func memberIs(name string, on func(any) bool) func(any) (bool, bool) {
	return func(v any) (bool, bool) {
		m, ok := v.(map[string]any)
		if !ok {
			return false, false
		}
		x, ok := m[name]
		return on(x), ok
	}
}

func switchOn(k string, v any) (on, has bool) {
	if f, ok := statusSwitches[k]; ok {
		return f(v)
	}
	return false, false
}

// normalCount counts the values of a status block at their normal state, as
// the JSON holds them: nothing, false, zero, empty, "not set" or "none", an
// object all of whose members are so; a switch is never one.
// normalCount counts the values of a block at their normal state; of a
// folder (hostVersion set) the state online and a Claude Code version
// equal to the host's are too.
func normalCount(obj map[string]any, hostVersion string) int {
	n := 0
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "observed_at" || k == "limits" {
			continue
		}
		if hostVersion != "" && (k == "state" && obj[k] == "online" || k == "version" && obj[k] == hostVersion) {
			n++
			continue
		}
		if _, sw := switchOn(k, obj[k]); sw {
			continue
		}
		// Claude Code's files outside the data location are at their
		// normal state below the log total cap they carry, whatever their
		// path, and always with the cap off.
		if m, ok := obj[k].(map[string]any); ok && k == "claude_logs_outside" {
			if b, _ := m["bytes"].(float64); m["limit_mb"] == nil || b < m["limit_mb"].(float64)*(1<<20) {
				n++
				continue
			}
		}
		if isNormal(obj[k]) {
			n++
		}
	}
	return n
}

func isNormal(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == "" || x == "not set" || x == "none"
	case bool:
		return !x
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		for _, e := range x {
			if !isNormal(e) {
				return false
			}
		}
		return true
	}
	return false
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
	doc := `{"host":"m","nestbox":{"version":"1"},"claude_code":{"version":"2","missing":[{}]},"keeper":{"state":"running"},"summary":"online",` +
		`"extensions":{"late_reports":["a"]},"limits":[{},{}],"logins":[{"state":"valid"}],` +
		`"usage":{"recording":{"on":false,"interval":"10m"}},"backup":{"destination":"/b"},` +
		`"inbox":{"entry_sender_only":false,"blocked":{"count":0}},"not_read":[],"folders":[]}`
	if got := countRules(status, "m  online\n\nHost, read 2026-12-16 18:00\n  usage_recording:   off  [s]\n  entry_sender_only: off\n  3 values at their normal state are not shown.\n\n2 limits apply; run 'nestbox status --json --verbose' to list them.\n", doc); len(got) != 0 {
		t.Errorf("a good status: %v", got)
	}
	if got := countRules(status, "m  online\n\nHost, read 2026-12-16 18:00\n  usage_recording: interval 10m\n  4 values at their normal state are not shown.\n\n3 limits apply; run 'nestbox status --json --verbose' to list them.\n", doc); len(got) != 4 {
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
