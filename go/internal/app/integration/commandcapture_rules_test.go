package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/docgen"
	"nestbox/internal/manifest/envelope"
)

// capture collects what the scenario ran, for the file the capture variable
// names.
type capture struct {
	t     *testing.T
	m     *host
	mu    sync.Mutex
	text  strings.Builder
	lines int
	// offset is the staged host's zone.
	offset string
}

func newCapture(t *testing.T, m *host, offset string) *capture {
	c := &capture{t: t, m: m, offset: offset}
	fmt.Fprintf(&c.text, "nestbox output capture: every command form the program declares, run on one staged host\n"+
		"(a temporary home, the stand-in Claude Code, open events of the program's own codes and texts, folders web and docs,\n"+
		"sessions, messages, a refused message, pending changes, a backup). Lines starting '$ nestbox' are command lines\n"+
		"('[terminal]' when run on a pseudo-terminal of 120 columns, '[terminal, 80 columns]' and the like on a narrower one;\n"+
		"escape codes removed), '[exit n]' their exit\n"+
		"codes; a line starting '2> ' came from standard error. Temporary paths are written <home>, <data> (the data location), <build> and <tmp>;\n"+
		"message, change and kept-item ids\n"+
		"are written with <id>.\n\n")
	return c
}

var (
	tempPath   = regexp.MustCompile(`(/private)?(/tmp/[^\s"'<>,;)\]]*|/var/folders/[^\s"'<>,;)\]]*)`)
	randomID   = regexp.MustCompile(`\b(msg|blk|chg)-([0-9A-Z]{4,}|[0-9a-f]{8})\b`)
	escapeCode = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]|\x1b\\][^\x07]*\x07")
)

// normal writes temporary paths and random ids as fixed words, so two
// captures compare.
func (c *capture) normal(s string) string {
	home := c.m.home
	// The data location differs by system; it is written <data>.
	data := c.m.p.dataLocation(home)
	for _, d := range []string{"/private" + data, data} {
		s = strings.ReplaceAll(s, d, "<data>")
	}
	// A text writes a path under the home folder in its ~ form.
	if rel, ok := strings.CutPrefix(data, home+"/"); ok {
		s = strings.ReplaceAll(s, "~/"+rel, "<data>")
	}
	for _, h := range []string{"/private" + home, home} {
		s = strings.ReplaceAll(s, h, "<home>")
	}
	if buildDir != "" {
		for _, b := range []string{"/private" + buildDir, buildDir} {
			s = strings.ReplaceAll(s, b, "<build>")
		}
	}
	s = tempPath.ReplaceAllStringFunc(s, func(p string) string {
		if strings.Contains(p, "<") {
			return p
		}
		return "<tmp>"
	})
	// The host is named from its hostname; the texts are written as on a
	// host named studio, the same on every host.
	if hostname := plantHost(); hostname != stagedHost {
		s = regexp.MustCompile(`\b`+regexp.QuoteMeta(hostname)+`\b`).ReplaceAllString(s, stagedHost)
	}
	return randomID.ReplaceAllString(s, "$1-<id>")
}

// stagedHost is the host name the captured texts and the expected
// files are written with.
const stagedHost = "studio"

func (c *capture) add(args []string, term bool, r result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines++
	c.text.WriteString(c.block(args, term, r) + "\n")
	c.expectView(args, term, r)
}

// block is one run as the capture writes it: the command line, its output
// with standard error's lines marked 2>, and its exit code.
func (c *capture) block(args []string, term bool, r result) string {
	var b strings.Builder
	mark := ""
	if term {
		mark = " [terminal]"
		for _, kv := range c.m.termEnv {
			if w, ok := strings.CutPrefix(kv, "COLUMNS="); ok && w != "120" {
				mark = " [terminal, " + w + " columns]"
			}
		}
	}
	fmt.Fprintf(&b, "$ nestbox %s%s\n", c.normal(strings.Join(args, " ")), mark)
	body := func(prefix, s string) {
		s = stripEscapes(strings.TrimRight(c.normal(s), "\n"))
		if s == "" {
			return
		}
		for _, l := range strings.Split(s, "\n") {
			fmt.Fprintf(&b, "%s%s\n", prefix, l)
		}
	}
	body("", r.stdout)
	body("2> ", r.stderr)
	fmt.Fprintf(&b, "[exit %d]\n", r.code)
	return b.String()
}

// viewsDir holds the expected output of the views of one item and of help
// all, one run per file as the capture writes it, with each time written
// <time> and no read time in a source's brackets.
const viewsDir = "../testdata/views"

// views are the runs of the scenario whose output is held to an expected
// file, by their command line as the capture writes it.
var views = map[string]string{
	"status -v":                        "status-v.txt",
	"changes show chg-<id>":            "changes-show.txt",
	"inbox read msg-<id>":              "inbox-read.txt",
	"blocked read blk-<id> [terminal]": "blocked-read.txt",
	"backup":                           "backup.txt",
	"login":                            "login.txt",
	"help all":                         "help-all.txt",
}

// viewTime is a time as a view writes it.
var viewTime = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2} \d{2}:\d{2}\b`)

// viewReading are a folder's memory and log use in the full status, with the numbers of
// its sessions and events behind them, and viewHidden the count of values not shown.
var (
	viewReading     = regexp.MustCompile(`(?m)  (?:\d+ MB|-|unknown)  (?:\d+ MB|-|unknown)  (\d+  (?:\d+|-)  .*)$`)
	viewHidden      = regexp.MustCompile(`\b\d+ values at their normal state`)
	viewLimits      = regexp.MustCompile(`\b\d+ limits apply`)
	viewEvent       = regexp.MustCompile(`evt-\d+`)
	viewBlockedSize = regexp.MustCompile(`(?m)^(  Blocked content: +\d+ items?, )\d+ [KMG]?B(, )`)
	viewSysService  = regexp.MustCompile(`, system service \S+`)
)

// expectView compares a run with its expected file, if it has one; with
// the variable NESTBOX_WRITE_VIEWS set it writes the file instead.
func (c *capture) expectView(args []string, term bool, r result) {
	key := c.normal(strings.Join(args, " "))
	if term {
		key += " [terminal]"
	}
	file, ok := views[key]
	if !ok {
		return
	}
	// A value read at another time than its block's names that time in
	// its source; whether it does depends on the run's timing, so the
	// comparison leaves it out.
	got := strings.ReplaceAll(viewTime.ReplaceAllString(c.block(args, term, r), "<time>"), ", <time>]", "]")
	// A folder's memory and log use are readings of the live host, taken
	// every minute: whether one is there yet, and its value, depend on the
	// host and its load, and with them how many values are not shown.
	got = regexp.MustCompile(`(?m)^  (Memory|Logs) unknown, from .*\n`).ReplaceAllString(got, "")
	got = viewHidden.ReplaceAllString(viewReading.ReplaceAllString(got, "  <mb>  <mb>  $1"), "<n> values at their normal state")
	// The size of kept blocked content holds the message as stored, whose
	// length follows the run's temporary paths and names.
	got = viewBlockedSize.ReplaceAllString(got, "${1}<size>${2}")
	// The system service's name follows the platform and, away from the
	// account's default data location, the run's temporary place.
	got = viewSysService.ReplaceAllString(got, ", system service <name>")
	// The limits that apply differ by system (the keychain's are macOS's).
	got = viewLimits.ReplaceAllString(got, "<n> limits apply")
	// The computer's own disk or memory can take the first of the numbers.
	got = viewEvent.ReplaceAllString(got, "evt-<n>")
	// The staged host's own zone, as the expected files name it.
	got = strings.ReplaceAll(got, "  zone "+c.offset+"\n", "  zone "+viewOffset+"\n")
	path := filepath.Join(viewsDir, file)
	if os.Getenv("NESTBOX_WRITE_VIEWS") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			c.t.Error(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		c.t.Error(err)
		return
	}
	if got != string(want) {
		c.t.Errorf("%s: the program prints\n%s\nthe expected file is\n%s", file, got, want)
	}
}

// finish writes the capture when the variable names a file.
func (c *capture) finish() {
	path := os.Getenv(captureEnv)
	if path == "" {
		return
	}
	if err := os.WriteFile(path, []byte(c.text.String()), 0o644); err != nil {
		c.t.Errorf("writing the capture: %v", err)
	}
}

// runChecked runs one run of the table on the staged host, records it and
// checks the rules on its output. c is the declaration of the form, nil for a
// line that is not a declared command.
func (s *capStage) runChecked(cp *capture, c *decl.Command, r capRun) {
	t := s.m.t
	t.Helper()
	args := r.args(s)
	if r.columns != "" {
		old := s.m.termEnv
		s.m.termEnv = []string{"COLUMNS=" + r.columns}
		defer func() { s.m.termEnv = old }()
	}
	if r.answer != "" {
		old := s.m.termAnswer
		s.m.termAnswer = r.answer
		defer func() { s.m.termAnswer = old }()
	}
	warden := 0
	if r.settle {
		warden = s.m.wardenPID()
	}
	var res result
	if r.term {
		out, code := s.m.onTerminal(args...)
		res = result{stdout: out, code: code}
	} else {
		res = s.m.command(args...)
	}
	cp.add(args, r.term, res)
	if r.settle {
		// The one that answered ends a moment later; until then it still answers some requests.
		if !eventually(func() bool { w := s.m.wardenPID(); return w != 0 && w != warden }) {
			t.Fatalf("nestbox %s: the same warden runs on", strings.Join(args, " "))
		}
		s.m.waitStatus()
	}
	if r.applied {
		var last result
		if !eventually(func() bool {
			last = s.m.command("changes", "--all", "--limit", "1")
			return last.code == 0 && strings.Contains(last.stdout, "applied")
		}) {
			t.Fatalf("nestbox %s is not applied: %s", strings.Join(args, " "), last)
		}
	}
	s.checkOutput(cp, c, args, r, res)
}

var (
	reEventID  = regexp.MustCompile(`\bevt-[^\s"',;:)\]]*`)
	reDuration = regexp.MustCompile(`\b\d+(h0m0s|h0m|m0s)\b`)
	reCutID    = regexp.MustCompile(`\b(evt|msg|blk|chg)-[0-9A-Za-z]*\.\.\.`)
	reEvtForm  = regexp.MustCompile(`^evt-\d+$`)
	// reOtherTerminalCause is a wording of the refusal's cause other than
	// decl.NotOwnTerminal.
	reOtherTerminalCause = regexp.MustCompile(`(?i)not (a real|your own|an own) terminal`)
)

// checkOutput holds one output to the rules that hold for every output. Each
// rule is stated where it is checked; a failure names the command line.
func (s *capStage) checkOutput(cp *capture, c *decl.Command, args []string, r capRun, res result) {
	full := slices.Contains(args, "-v") || slices.Contains(args, "--verbose")
	c = withColumnsShown(c, full)
	t := s.m.t
	t.Helper()
	line := "nestbox " + strings.Join(args, " ")
	bad := func(format string, a ...any) {
		t.Helper()
		t.Errorf("%s: %s\n%s", line, fmt.Sprintf(format, a...), res)
	}
	isJSON := slices.Contains(args, "--json")
	// A terminal shows the two streams together, with the typed code and the
	// confirmation text, so on a terminal the JSON is the document in it and
	// the rules about which stream carries what are read on the runs that
	// are not on a terminal.
	shown := res.stdout + res.stderr
	jsonText := res.stdout
	if r.term {
		jsonText = jsonDocument(stripEscapes(res.stdout))
	}

	// Rule: the exit code is one the command's situation allows (the exit
	// code table: 0 success, 1 error, 2 usage, 3 not allowed here, 4 no
	// warden, 5 no Claude Code). A run names its allowed codes; the staged
	// success cases allow 0 only.
	allowed := r.exit
	if len(allowed) == 0 {
		allowed = []int{0}
	}
	if !slices.Contains(allowed, res.code) {
		bad("exit %d; the situation allows %v", res.code, allowed)
	}

	// Rule: the first line of an output is its answer: no run, at a
	// terminal or not, starts with an empty line.
	if first, _, _ := strings.Cut(strings.ReplaceAll(stripEscapes(shown), "\r", ""), "\n"); shown != "" &&
		strings.TrimSpace(first) == "" {
		bad("the output starts with an empty line")
	}

	// Rule: a --json output is valid JSON (a single document, or JSON
	// Lines), or empty where the run may be empty; with --json an error is
	// the JSON error object on standard output, whose exit member is the
	// process's exit code.
	if isJSON {
		out := strings.TrimSpace(jsonText)
		switch {
		case out == "":
			if res.code == 0 && !r.empty && !strings.HasPrefix(strings.Join(args, " "), "logs") {
				bad("--json printed nothing")
			}
			if res.code != 0 {
				bad("--json failed with no JSON error object")
			}
		case json.Valid([]byte(out)):
		default:
			for _, l := range strings.Split(out, "\n") {
				if l != "" && !json.Valid([]byte(l)) {
					bad("--json output is not JSON: %q", l)
					break
				}
			}
		}
		// The check of an extension keeps the form of its answer in every
		// version, also where the extension cannot be installed.
		var checked struct {
			OK       *bool    `json:"ok"`
			Problems []string `json:"problems"`
		}
		found := len(args) > 1 && args[0] == "extensions" && args[1] == "check" && res.code == 1 &&
			json.Unmarshal([]byte(out), &checked) == nil && checked.OK != nil && !*checked.OK && len(checked.Problems) > 0
		// A request of the contract with extensions is answered by its envelope, which
		// says by its error which exit code goes with it.
		if len(args) > 1 && args[0] == "api" && args[1] != "people" && (args[1] != "progress" || slices.Contains(args, "--message-id")) &&
			(args[1] != "send" || slices.Contains(args, "--extension")) {
			got, refused := envelope.Decode([]byte(out))
			if a, ok := got.Body.(*envelope.Answer); refused != nil || !ok || a.Error.Exit() != res.code {
				bad("a request with --json is not answered by the envelope of exit %d", res.code)
			}
			found = true
		}
		if res.code != 0 && out != "" && !found {
			var e struct {
				Error *struct {
					Message string `json:"message"`
					Exit    int    `json:"exit"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(out), &e); err != nil || e.Error == nil || e.Error.Message == "" || e.Error.Exit != res.code {
				bad("an error with --json is not the JSON error object (message, exit %d)", res.code)
			}
		}
		// Rule: an answer that is an object has its schema, and one whose
		// form docs/json.md documents has each documented field, of its
		// type, unless --fields chose others.
		chosen := slices.ContainsFunc(args, func(a string) bool { return a == "--fields" || strings.HasPrefix(a, "--fields=") })
		if c != nil && c.JSONLines && res.code == 0 && out != "" && !chosen && !slices.Contains(args, "--debug") {
			for _, l := range strings.Split(out, "\n") {
				if err := docgen.CheckJSON(*c, []byte(l), false); err != nil {
					bad("a line not as docs/json.md says: %v", err)
					break
				}
			}
		}
		if res.code == 0 && strings.HasPrefix(out, "{") && json.Valid([]byte(out)) && !chosen &&
			!strings.HasPrefix(strings.Join(args, " "), "logs") {
			var doc map[string]any
			if _ = json.Unmarshal([]byte(out), &doc); doc["schema"] == nil {
				bad("the JSON has no schema")
			}
			if c != nil && c.JSON != nil {
				if err := docgen.CheckJSON(*c, []byte(out), full || c.WholeWith != "" && len(args) > 1 && !strings.HasPrefix(args[1], "-")); err != nil {
					bad("not as docs/json.md says: %v", err)
				}
			}
		}
	}

	// Rule: a plain output (a run that is not on a terminal) has no escape
	// codes: plain text is no bold, nothing cut, nothing wrapped.
	if !r.term && escapeCode.MatchString(shown) {
		bad("a plain output holds an escape code")
	}

	// Rule: an error of a command is one line on standard error that starts
	// "error: " (and, for a usage error, the Usage line); standard output
	// carries no "error:" line. Read on runs not on a terminal and without
	// --json.
	if !r.term && !isJSON && res.code != 0 {
		if !regexp.MustCompile(`(?m)^error: .+`).MatchString(res.stderr) && len(args) > 0 {
			bad("a failing command prints no `error: <sentence>` line on standard error")
		}
		if regexp.MustCompile(`(?m)^error: `).MatchString(res.stdout) {
			bad("an error line is on standard output")
		}
		// A usage error is its error line and one Usage line after it, which
		// is its what-to-do part: the error line has no second part.
		if res.code == 2 && (!regexp.MustCompile(`(?m)^error: .+\nUsage: nestbox .+$`).MatchString(res.stderr) ||
			strings.Count(res.stderr, "\nUsage: ") != 1) {
			bad("a usage error is not its error line and one Usage line after it")
		}
		if res.code == 2 && regexp.MustCompile(`(?m)^error: .*; run '`).MatchString(res.stderr) {
			bad("a usage error's line carries a what-to-do part besides its Usage line")
		}
	}

	// Rule: no line of a list is cut in a column a later command takes back
	// (an id, an address, a short name, a key): that cell never ends in
	// "...". Read from the header line of a command that declares a list,
	// and for an id of any kind anywhere in the output.
	text := stripEscapes(res.stdout)
	// Rule: one cause has one phrase: a refusal for want of a terminal of
	// your own says so in those words, in errors and records alike.
	if m := reOtherTerminalCause.FindString(shown); m != "" {
		bad("the refusal's cause reads %q, not %q", m, decl.NotOwnTerminal)
	}
	if reCutID.MatchString(shown) {
		bad("an id is cut with ...: %s", reCutID.FindString(shown))
	}
	// Rule: a sentence a reader needs (an event's message, a change's
	// description, a limit's meaning) is never cut at a terminal, whatever
	// its width: one too long for its row is written whole under it.
	if r.term && !isJSON {
		for _, cell := range cutSentences(text) {
			bad("a sentence is cut: %q", cell)
		}
	}
	if c != nil && c.List != nil && !isJSON && r.term {
		for _, col := range cutColumns(c.List, text) {
			bad("a cell of the column %s is cut: %q", col.head, col.cell)
		}
		// Rule: every declared column is in the header, in its place, and
		// no heading is cut; only rows are cut, never moved.
		for _, b := range tableDepartures(c.List, text) {
			bad("%s", b)
		}
	}

	// Rule: the STATE of a session is its activity while it is active,
	// else ended, archived or folder_removed; "-" only for one opened by hand,
	// which has no address.
	if len(args) > 0 && args[0] == "sessions" && !isJSON && !slices.Contains(args, "-q") {
		addresses := columnCells(text, "ADDRESS", "ADDRESS")
		for i, cell := range columnCells(text, "ADDRESS", "STATE") {
			if (cell == "-" || cell == "") && addresses[i] != "-" {
				bad("a session's STATE is %q", cell)
			}
		}
	}

	// Rule: a default that is empty reads "-" in settings keys, as every
	// empty value of a table, never a word for nothing.
	if len(args) > 1 && args[0] == "settings" && args[1] == "keys" && !isJSON && !slices.Contains(args, "-q") {
		for _, cell := range columnCells(text, "KEY", "DEFAULT") {
			if slices.Contains([]string{"none", "unset", "empty", `""`}, cell) {
				bad("a default reads %q", cell)
			}
		}
	}

	// Rules of the two streams, read on runs not on a terminal and without
	// --json: hint lines and an empty list's line are on standard error, a
	// table on standard output; an error or a warning is one line of the
	// form `error: <what happened>; <what to do>`, lower case, no final
	// period.
	if !r.term && !isJSON {
		for _, b := range streamRules(c, res) {
			bad("%s", b)
		}
	}

	// Rule: a command's table has the same header in every run of that
	// command, in a window wide enough for it (a narrow one may cut a
	// heading).
	if c != nil && c.List != nil && !isJSON && r.columns == "" && res.code == 0 {
		if s.heads == nil {
			s.heads = map[string]string{}
		}
		for first, h := range tableHeads(c.List, text) {
			k := fmt.Sprintf("%s\x00%v\x00%s", c.Name, full, first)
			if was, ok := s.heads[k]; ok && was != h {
				bad("the table's header is %q, another run of %s printed %q", h, c.Name, was)
			}
			s.heads[k] = h
		}
	}

	// Rule: an event id is written evt-<n>; a value the command was given
	// is shown as it was given.
	for _, id := range reEventID.FindAllString(shown, -1) {
		if !reEvtForm.MatchString(id) && !slices.Contains(args, id) {
			bad("an event id is %q, not evt-<n>", id)
		}
	}

	// Rule: a duration is in the form the settings write ("3m", "2160h"),
	// with no zero tail such as "3m0s".
	if d := reDuration.FindString(shown); d != "" {
		bad("a duration with a zero tail: %q", d)
	}

	// Rules of one form for one fact: times, durations (commandcapture_forms_test.go).
	for _, b := range formRules(args, res, isJSON) {
		bad("%s", b)
	}
	// Rule: every command an output names is a declared form with declared
	// options; a help text's placeholders are the declared argument names.
	if s.declared == nil {
		s.declared = declaredForms()
		s.placeholders = declaredPlaceholders(s.declared)
	}
	for _, b := range namedCommands(s.declared, stripEscapes(shown)) {
		bad("%s", b)
	}
	if slices.Contains(args, "--help") || len(args) > 0 && args[0] == "help" {
		for _, b := range helpPlaceholders(s.placeholders, shown) {
			bad("%s", b)
		}
	}
	// Rule: the count lines of a text agree with what its --json form lists.
	key := strings.Join(slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" }), " ")
	if !isJSON && !r.term && res.code == 0 {
		text := res.stdout
		for _, l := range strings.Split(strings.TrimRight(res.stderr, "\n"), "\n") {
			if l != "" {
				text += "2> " + l + "\n"
			}
		}
		if s.plainOut == nil {
			s.plainOut = map[string]string{}
		}
		s.plainOut[key] = text
	}
	if isJSON && !r.term && res.code == 0 {
		if text, ok := s.plainOut[key]; ok {
			for _, b := range countRules(c, text, res.stdout) {
				bad("%s", b)
			}
		}
	}

	// Rules of what a person reads (commandcapture_reader_test.go): no
	// internal operation name, a folder change's result naming the folder,
	// a next step naming a list of the refused name's form, the short
	// statement of a terminal change.
	if s.ops == nil {
		s.ops = internalOps()
	}
	if !isJSON {
		for _, b := range internalNames(s.ops, args, shown) {
			bad("%s", b)
		}
	}
	for _, b := range resultNamesFolder(args, res, isJSON) {
		bad("%s", b)
	}
	for _, b := range nextStepShapes(s.plainOut, c, args, res) {
		bad("%s", b)
	}
	for _, b := range statementRules(args, r.term, shown) {
		bad("%s", b)
	}
	// Rules of a text as printed (commandcapture_text_test.go): no line
	// ending in a bare colon, no Go leftover, the question on its own line
	// after a statement of several lines, no time cut, every column the
	// list must show; and every status member the reference lists.
	if !isJSON {
		for _, b := range textRules(c, args, r.term, r.columns == "", shown) {
			bad("%s", b)
		}
	}
	if isJSON && len(args) > 0 && args[0] == "status" && res.code == 0 && slices.Contains(args, "-v") {
		for _, b := range statusMembers(jsonText) {
			bad("%s", b)
		}
	}

	// Rule: no output is empty where the command is declared to print: a
	// successful run, not --json, prints something unless the run may be
	// empty.
	if res.code == 0 && !isJSON && !r.empty && strings.TrimSpace(shown) == "" {
		bad("the output is empty")
	}

	// Rule: no output holds a temporary path of the test, other than under
	// the host's own home and as a value the command or the staging gave.
	for _, p := range tempPath.FindAllString(shown, -1) {
		p = strings.TrimPrefix(p, "/private")
		if strings.HasPrefix(p, s.m.home) || s.givenPath(p, args) {
			continue
		}
		bad("the output names a temporary path of the test: %q", p)
	}
}

// givenPath says whether p is, or lies under, a value the staging or the
// command line gave the host, or the program the test started.
func (s *capStage) givenPath(p string, args []string) bool {
	for _, g := range append(slices.Clone(s.given), args...) {
		g = strings.TrimPrefix(g, "/private")
		if g != "" && strings.HasPrefix(p, g) {
			return true
		}
	}
	return buildDir != "" && strings.HasPrefix(p, strings.TrimPrefix(buildDir, "/private"))
}

// jsonDocument is the JSON document a terminal showed: from the first line
// that starts one to its end, "" when there is none.
func jsonDocument(shown string) string {
	off := 0
	for _, l := range strings.SplitAfter(shown, "\n") {
		if strings.HasPrefix(l, "{") || strings.HasPrefix(l, "[") {
			var raw json.RawMessage
			if json.NewDecoder(strings.NewReader(shown[off:])).Decode(&raw) == nil {
				return string(raw)
			}
		}
		off += len(l)
	}
	return ""
}

func stripEscapes(s string) string {
	return strings.ReplaceAll(escapeCode.ReplaceAllString(s, ""), "\r", "")
}

type cutCell struct{ head, cell string }

// cutColumns finds, in a table printed by a command that declares list l, the
// cells of the columns a later command takes back that end in "...".
func cutColumns(l *decl.List, text string) []cutCell {
	var heads []string
	for _, c := range l.Columns {
		heads = append(heads, c.Head)
	}
	lines := strings.Split(text, "\n")
	split := regexp.MustCompile(`\s{2,}`)
	taken := map[string]bool{"ID": true, "NAME": true, "FOLDER": true, "KEY": true, "ADDRESS": true, heads[0]: true}
	for _, c := range l.Columns {
		taken[c.Head] = taken[c.Head] || c.Key || c.Time
	}
	for i, ln := range lines {
		cells := split.Split(strings.TrimSpace(ln), -1)
		if len(cells) == 0 || !headerOf(cells, heads) {
			continue
		}
		// The columns the header shows, in order: the declared heads that
		// appear (a column may be left out when it is empty).
		var shown []string
		for _, c := range cells {
			shown = append(shown, c)
		}
		var out []cutCell
		start := columnStarts(ln, shown)
		for _, row := range lines[i+1:] {
			if strings.TrimSpace(row) == "" || strings.HasPrefix(strings.TrimSpace(row), "...") || strings.HasPrefix(row, " ") {
				continue
			}
			for k, h := range shown {
				if !taken[h] || k >= len(start) {
					continue
				}
				end := len(row)
				if k+1 < len(start) && start[k+1] <= len(row) {
					end = start[k+1]
				}
				if start[k] > len(row) {
					continue
				}
				cell := strings.TrimSpace(row[start[k]:end])
				if strings.HasSuffix(cell, "...") {
					out = append(out, cutCell{h, cell})
				}
			}
		}
		return out
	}
	return nil
}

// withColumnsShown is the command with the columns alone that its list shows, in the short
// text or in the full one.
func withColumnsShown(c *decl.Command, full bool) *decl.Command {
	if c == nil || c.List == nil {
		return c
	}
	cp, l := *c, *c.List
	l.Columns = l.Shown(full)
	cp.List = &l
	return &cp
}

// tableDepartures holds a table printed at a terminal by a command that
// declares list l to its layout: the header line holds every declared column,
// in its place, and no heading is cut; a row is one line, and only a
// sentence too long for its row is written on indented lines under it.
func tableDepartures(l *decl.List, text string) []string {
	var heads []string
	sentence := false
	for _, c := range l.Columns {
		heads = append(heads, c.Head)
		sentence = sentence || c.Sentence
	}
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if !strings.HasPrefix(ln, heads[0]+" ") && ln != heads[0] {
			continue
		}
		var bad []string
		cells := regexp.MustCompile(`\s{2,}`).Split(strings.TrimSpace(ln), -1)
		if !slices.Equal(cells, heads) {
			bad = append(bad, fmt.Sprintf("the header %q is not the declared columns %q", ln, strings.Join(heads, "  ")))
		}
		for _, c := range cells {
			if strings.HasSuffix(c, "...") {
				bad = append(bad, fmt.Sprintf("the heading %q is cut", c))
			}
		}
		for _, row := range lines[i+1:] {
			if strings.TrimSpace(row) == "" {
				break
			}
			if strings.HasPrefix(row, " ") && !sentence {
				bad = append(bad, fmt.Sprintf("a line under a row is not a row: %q", row))
			}
		}
		return bad
	}
	return nil
}

// sentenceHeads are the headings of the columns that hold a sentence a
// reader needs whole: an event's message, a change's description, a limit's
// meaning.
var sentenceHeads = []string{"MESSAGE", "DESCRIPTION", "MEANING"}

// cutSentences finds, in every table of a terminal's output whose header
// names a sentence column, the sentences cut with "...": a cell of that
// column in its row, or a sentence written under its row.
func cutSentences(text string) []string {
	split := regexp.MustCompile(`\s{2,}`)
	lines := strings.Split(text, "\n")
	var out []string
	for i, ln := range lines {
		cells := split.Split(strings.TrimSpace(ln), -1)
		k := slices.IndexFunc(cells, func(c string) bool { return slices.Contains(sentenceHeads, c) })
		if len(cells) < 2 || k < 0 || strings.HasPrefix(ln, " ") {
			continue
		}
		start := columnStarts(ln, cells)
		if k >= len(start) {
			continue
		}
		for _, row := range lines[i+1:] {
			if strings.TrimSpace(row) == "" {
				break
			}
			cell := strings.TrimSpace(row)
			if !strings.HasPrefix(row, " ") {
				if start[k] >= len(row) {
					continue
				}
				end := len(row)
				if k+1 < len(start) && start[k+1] < len(row) {
					end = start[k+1]
				}
				cell = strings.TrimSpace(row[start[k]:end])
			}
			if strings.HasSuffix(cell, "...") {
				out = append(out, cells[k]+": "+cell)
			}
		}
	}
	return out
}

// headerOf says whether cells are a table header made of the list's heads.
func headerOf(cells, heads []string) bool {
	if len(cells) < 2 {
		return false
	}
	for _, c := range cells {
		// A head may itself be cut in a narrow window.
		cutHead := strings.HasSuffix(c, "...") && slices.ContainsFunc(heads, func(h string) bool {
			return strings.HasPrefix(h, strings.TrimSuffix(c, "..."))
		})
		if !slices.Contains(heads, c) && !cutHead {
			return false
		}
	}
	return true
}

// columnStarts are the offsets where each head starts in the header line.
func columnStarts(header string, heads []string) []int {
	var starts []int
	from := 0
	for _, h := range heads {
		i := strings.Index(header[from:], h)
		if i < 0 {
			break
		}
		starts = append(starts, from+i)
		from += i + len(h)
	}
	return starts
}

// TestTheOutputRulesCatchWhatTheyAreMadeFor holds each rule that reads text
// to a good and a bad sample, so a rule that stopped matching would fail
// here and not pass every output unseen.
func TestTheOutputRulesCatchWhatTheyAreMadeFor(t *testing.T) {
	for _, c := range []struct {
		re   *regexp.Regexp
		bad  string
		good string
	}{
		{reCutID, "msg-01M9Z...  unread", "msg-01M9ZABC  unread  a text that is cut..."},
		{reDuration, "waits up to 3m0s", "waits up to 3m"},
		{reDuration, "keep 2160h0m0s", "keep 2160h"},
		{reDuration, "after 1h0m", "after 90m"},
		{tempPath, "see /private/tmp/nbi123/x", "see /home/user/x"},
		{escapeCode, "\x1b[1mbold\x1b[22m", "plain"},
		{reOtherTerminalCause, "refused: not a real terminal.", "refused: not from a terminal of your own (pid 3)."},
	} {
		if !c.re.MatchString(c.bad) || c.re.MatchString(c.good) {
			t.Errorf("%v: bad %q matches %v, good %q matches %v", c.re, c.bad, c.re.MatchString(c.bad), c.good, c.re.MatchString(c.good))
		}
	}
	for id, ok := range map[string]bool{"evt-5": true, "evt-12": true, "evt-ABC": false, "evt-": false, "evt-5x": false} {
		if reEvtForm.MatchString(id) != ok {
			t.Errorf("%q: event id form %v, want %v", id, !ok, ok)
		}
	}

	list := &decl.List{Columns: []decl.Column{{Head: "ID"}, {Head: "STATE"}, {Head: "TEXT"}}}
	cut := "ID          STATE   TEXT\nmsg-01M...  unread  hello\n"
	whole := "ID           STATE   TEXT\nmsg-01MABCD  unread  a long text that is cut...\n"
	if got := cutColumns(list, cut); len(got) != 1 || got[0].head != "ID" {
		t.Errorf("a cut id cell was not found: %v", got)
	}
	if got := cutColumns(list, whole); len(got) != 0 {
		t.Errorf("a cut text cell is not a taken-back column: %v", got)
	}

	if got := columnCells("ADDRESS  TITLE  STATE  TURNS\nks/web/1  -  -  0\nks/docs/1  a title  ended  1\n", "ADDRESS", "STATE"); !slices.Equal(got, []string{"-", "ended"}) {
		t.Errorf("the cells of a column: %q", got)
	}
	if got := tableDepartures(list, "ID     STATE   TEXT\nmsg-1  unread  hi...\n"); len(got) != 0 {
		t.Errorf("a table with every column and a cut row: %v", got)
	}
	if got := tableDepartures(list, "ID     STATE\nmsg-1  unread\n    hi\n"); len(got) != 2 {
		t.Errorf("a column moved under its row: %v", got)
	}
	sentences := &decl.List{Columns: []decl.Column{{Head: "ID"}, {Head: "STATE"}, {Head: "MESSAGE", Sentence: true}}}
	if got := tableDepartures(sentences, "ID     STATE   MESSAGE\nevt-1  open\n  A sentence too long for its row.\n"); len(got) != 0 {
		t.Errorf("a sentence written under its row: %v", got)
	}
	if got := cutSentences("ID     STATE  MESSAGE\nevt-1  open   A sentence that was c...\nevt-2  open\n  Another that was...\n" +
		"evt-3  open   Whole.\n"); len(got) != 2 {
		t.Errorf("the cut sentences: %q", got)
	}
	if got := cutSentences("ID     CODE     FOLDER  STATE  CREATED           MESSAGE\nevt-1  a_b_c    -       open   2026-12-17 10:08  Whole: run 'x'.\n"); len(got) != 0 {
		t.Errorf("a whole sentence was taken for a cut one: %q", got)
	}
	if got := tableDepartures(list, "ID     ST...  TEXT\nmsg-1  unr... hi\n"); len(got) != 2 {
		t.Errorf("a cut heading: %v", got)
	}
	if d := jsonDocument("Enable docs: its service starts again now. [y/N] y\n{\n  \"a\": 1\n}\nmore\n"); d != "{\n  \"a\": 1\n}" {
		t.Errorf("the document in a terminal's output: %q", d)
	}
	if d := jsonDocument("no document here\n"); d != "" {
		t.Errorf("a document where there is none: %q", d)
	}
}

// columnCells are the cells under the heading head of the table whose header
// starts with first: the rows split where two or more spaces part the cells.
func columnCells(text, first, head string) []string {
	split := regexp.MustCompile(`\s{2,}`)
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if !strings.HasPrefix(ln, first+" ") {
			continue
		}
		k := slices.Index(split.Split(strings.TrimSpace(ln), -1), head)
		if k < 0 {
			return nil
		}
		var out []string
		for _, row := range lines[i+1:] {
			if strings.TrimSpace(row) == "" {
				break
			}
			if cells := split.Split(strings.TrimSpace(row), -1); k < len(cells) {
				out = append(out, cells[k])
			}
		}
		return out
	}
	return nil
}
