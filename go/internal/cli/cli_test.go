package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
)

// recorder is a client that answers every request with an empty object and
// keeps what it was sent.
type recorder struct{ reqs []api.Request }

func (r *recorder) Call(req api.Request) (api.Response, error) {
	if req.Op == extform.OpList { // whether a word is an extension's; there is none
		return api.Reply(extform.Listing{Rows: []extform.Listed{}})
	}
	r.reqs = append(r.reqs, req)
	return api.Reply(map[string]any{})
}

type countArgs struct {
	Name  string          `json:"name"`
	N     int             `json:"n"`
	Items []string        `json:"items"`
	Raw   json.RawMessage `json:"raw"`
	Flag  bool            `json:"flag"`
	Mode  string          `json:"mode"`
	Dry   bool            `json:"dry_run"`
}

func syntheticDecls() []*decl.Decl {
	d := decl.New("synth")
	d.Op(
		decl.Op{Name: "count", Kind: decl.Query, Args: countArgs{}, Reply: struct{}{}},
		decl.Op{Name: "count_now", Kind: decl.Action, Args: countArgs{}, Reply: struct{}{}},
		decl.Op{Name: "plain", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}},
	)
	d.Command(
		decl.Command{Name: "count", Synopsis: "nestbox count <name> [<n>] [--mode <m>] [--now] [--dry-run]",
			Kind: decl.CommandQuery, Op: "count", Group: "g", Help: "Count things. More text.",
			Flags: []decl.Flag{{Name: "mode", Value: "m", Doc: "the mode"}, {Name: "now", Doc: "at once"},
				{Name: "dry-run", Doc: "only look"}}},
		decl.Command{Name: "count many", Synopsis: "nestbox count many <items>...", Kind: decl.CommandQuery,
			Op: "count", Group: "g", Help: "Count several."},
		decl.Command{Name: "count raw", Synopsis: "nestbox count raw <raw>", Kind: decl.CommandQuery,
			Op: "count", Group: "g", Help: "Count a JSON value."},
		decl.Command{Name: "plain", Synopsis: "nestbox plain", Kind: decl.CommandQuery, Op: "plain", Group: "h",
			Help: "Do the plain thing."},
	)
	return []*decl.Decl{d}
}

func runSynth(t *testing.T, args ...string) (result, *recorder) {
	t.Helper()
	rec := &recorder{}
	return runWith(t, rec, syntheticDecls(), true, nil, nil, args...), rec
}

func sentArgs(t *testing.T, rec *recorder) (string, map[string]any) {
	t.Helper()
	if len(rec.reqs) != 1 {
		t.Fatalf("%d requests sent, want 1", len(rec.reqs))
	}
	var m map[string]any
	if len(rec.reqs[0].Args) > 0 {
		if err := json.Unmarshal(rec.reqs[0].Args, &m); err != nil {
			t.Fatal(err)
		}
	}
	return rec.reqs[0].Op, m
}

func TestArgumentsAndFlagsFillTheOperationsArguments(t *testing.T) {
	t.Parallel()
	res, rec := runSynth(t, "count", "web", "7", "--mode", "fast", "--dry-run")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	op, a := sentArgs(t, rec)
	if op != "count" || a["name"] != "web" || a["n"] != float64(7) || a["mode"] != "fast" || a["dry_run"] != true {
		t.Errorf("sent %s %v", op, a)
	}
	if rec.reqs[0].CID == "" || !rec.reqs[0].TTY {
		t.Errorf("the request carries no correlation id or terminal mark: %+v", rec.reqs[0])
	}
	// --mode=fast, the optional argument left out, options before arguments.
	_, rec = runSynth(t, "count", "--mode=slow", "web")
	if _, a := sentArgs(t, rec); a["mode"] != "slow" || a["name"] != "web" || a["n"] != nil {
		t.Errorf("sent %v", a)
	}
}

func TestAFlagThatNamesAnOperationSelectsIt(t *testing.T) {
	t.Parallel()
	res, rec := runSynth(t, "count", "web", "--now")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.err)
	}
	if op, _ := sentArgs(t, rec); op != "count_now" {
		t.Errorf("--now went to %q, want count_now", op)
	}
}

func TestACommandWithNoArgumentsSendsNone(t *testing.T) {
	t.Parallel()
	_, rec := runSynth(t, "plain")
	if op, a := sentArgs(t, rec); op != "plain" || a != nil || len(rec.reqs[0].Args) != 0 {
		t.Errorf("sent %s %v %s", op, a, rec.reqs[0].Args)
	}
}

func TestTheRestArgumentsAndJSONValues(t *testing.T) {
	t.Parallel()
	_, rec := runSynth(t, "count", "many", "a", "b", "c")
	if _, a := sentArgs(t, rec); len(a["items"].([]any)) != 3 {
		t.Errorf("sent %v", a)
	}
	_, rec = runSynth(t, "count", "raw", `{"x":[1,2]}`)
	if _, a := sentArgs(t, rec); a["raw"].(map[string]any)["x"] == nil {
		t.Errorf("JSON text was not taken as JSON: %v", a)
	}
	_, rec = runSynth(t, "count", "raw", "not json")
	if _, a := sentArgs(t, rec); a["raw"] != "not json" {
		t.Errorf("other text was not taken as a string: %v", a)
	}
	_, rec = runSynth(t, "count", "--", "--odd")
	if _, a := sentArgs(t, rec); a["name"] != "--odd" {
		t.Errorf("text after -- was not an argument: %v", a)
	}
}

func TestUsageErrorsExitTwoAndSendNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"nope"}, `unknown command "nope"`},
		{[]string{"count"}, "missing <name>"},
		{[]string{"count", "a", "1", "extra"}, `unexpected argument "extra"`},
		{[]string{"count", "a", "x"}, "not a whole number"},
		{[]string{"count", "a", "--bogus"}, "unknown option --bogus"},
		{[]string{"count", "a", "-x"}, "unknown option -x"},
		{[]string{"count", "a", "--mode"}, "needs a value"},
		{[]string{"count", "a", "--now=1"}, "takes no value"},
	}
	for _, c := range cases {
		res, rec := runSynth(t, c.args...)
		if res.code != api.ExitUsage || len(rec.reqs) != 0 {
			t.Errorf("%v: exit %d, %d requests sent", c.args, res.code, len(rec.reqs))
		}
		contains(t, strings.Join(c.args, " "), res.err, c.want)
		if res.out != "" {
			t.Errorf("%v: printed on standard output: %q", c.args, res.out)
		}
	}
	res, _ := runSynth(t, "count", "a")
	if res.code != 0 {
		t.Errorf("a plain run exits %d: %s", res.code, res.err)
	}
}

func TestAMissingArgumentShowsTheCommandsForm(t *testing.T) {
	t.Parallel()
	res, _ := runSynth(t, "count")
	contains(t, "usage", res.err, "Usage: nestbox count <name> [<n>]")
}

func TestAFlagThatServesNothingIsAUsageError(t *testing.T) {
	t.Parallel()
	d := decl.New("m")
	d.Op(decl.Op{Name: "do", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "do", Synopsis: "nestbox do [--mode auto|off]", Kind: decl.CommandQuery, Op: "do",
		Flags: []decl.Flag{{Name: "mode", Value: "auto|off"}}})
	res := runWith(t, &recorder{}, []*decl.Decl{d}, true, nil, nil, "do", "--mode", "auto")
	if res.code != api.ExitUsage {
		t.Errorf("exit %d", res.code)
	}
	contains(t, "message", res.err, "--mode")
}

func TestAGroupWordListsItsCommands(t *testing.T) {
	t.Parallel()
	d := decl.New("m")
	d.Op(decl.Op{Name: "a", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "inbox list", Synopsis: "nestbox inbox list", Op: "a"},
		decl.Command{Name: "inbox read", Synopsis: "nestbox inbox read <id>", Op: "a"})
	res := runWith(t, &recorder{}, []*decl.Decl{d}, true, nil, nil, "inbox")
	if res.code != api.ExitUsage {
		t.Errorf("exit %d", res.code)
	}
	contains(t, "message", res.err, "nestbox inbox list", "nestbox inbox read <id>")
}

func TestHelpAllListsTheCommandsOutsideTheEverydayListAndACommandsHelpHasTheOneSkeleton(t *testing.T) {
	t.Parallel()
	res, rec := runSynth(t, "help")
	if res.code != 0 || len(rec.reqs) != 0 {
		t.Fatalf("exit %d, %d requests", res.code, len(rec.reqs))
	}
	contains(t, "help", res.out, "Usage: nestbox <command> [options]\n", "  status  ", "Others, listed by 'nestbox help all':\n  ")
	res, _ = runSynth(t, "help", "all")
	contains(t, "help all", res.out, "The commands outside the everyday list.\n\nUsage: nestbox <command> [options]\n\nCommands:\n",
		"  count <name> [<n>]", "  plain", "\nRun 'nestbox help' for the everyday commands.\nRun 'nestbox help <command>' for more about a command.\n")
	lacks(t, "help all", res.out, "More text", "--mode", "--plain", "Options:")
	if res, _ := runSynth(t, "help", "g"); res.code != api.ExitUsage {
		t.Errorf("help of a group's name, which is no command, exits %d", res.code)
	}
	res, _ = runSynth(t, "help", "count")
	contains(t, "help count", res.out, "Count things.\n\nUsage: nestbox count <name> [<n>]", "\nCommands:\n", "\nArguments:\n",
		"\nOptions:\n", "--mode <m>", "the mode", "-h, --help  usage and examples")
	lacks(t, "help count", res.out, "More text")
	res, _ = runSynth(t, "count", "--help")
	if res.code != 0 {
		t.Errorf("--help exits %d", res.code)
	}
	contains(t, "--help", res.out, "--dry-run")
	if res, _ := runSynth(t, "help", "zzz"); res.code != api.ExitUsage {
		t.Errorf("help of an unknown command exits %d", res.code)
	}
}

func TestACommandWithNoOperationNeedsNoWarden(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	w.down = &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
	res := w.run(false, nil, "sample", "hello")
	if res.code != 0 || !strings.Contains(res.out, "hello from the sample module") || len(w.calls) != 0 {
		t.Errorf("%+v, %d calls", res, len(w.calls))
	}
}

func TestEveryDeclaredCommandCanBeRun(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	problems := Check(w.h.W.Declarations())
	for _, p := range problems {
		t.Errorf("declarations: %v", p)
	}
	d := decl.New("m")
	d.Command(decl.Command{Name: "x", Synopsis: "nestbox x <id>", Op: "ghost"})
	d.Op(decl.Op{Name: "y", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "y", Synopsis: "nestbox y <id> [--zz]", Op: "y", Flags: []decl.Flag{{Name: "zz"}}})
	if got := Check([]*decl.Decl{d}); len(got) != 3 {
		t.Errorf("Check found %v, want the undeclared operation, the argument and the flag", got)
	}
}

func TestNoticesComeFirstAndLeaveJSONClean(t *testing.T) {
	t.Parallel()
	c := clientFunc(func(req api.Request) (api.Response, error) {
		r, _ := api.Reply(map[string]any{"changes": []any{}})
		r.Notices = []string{"Claude Code is older than 2.1.339; services were not started."}
		return r, nil
	})
	decls := coreLikeDecls()
	res := runWith(t, c, decls, true, nil, nil, "changes")
	if !strings.HasPrefix(res.err, "warning: Claude Code is older than 2.1.339; services were not started\n") || strings.Contains(res.out, "Claude Code is older") {
		t.Errorf("standard error %q does not start with the warning, or the notice is on standard output", res.err)
	}
	res = runWith(t, c, decls, true, nil, nil, "changes", "--json")
	var v map[string]any
	if err := json.Unmarshal([]byte(res.out), &v); err != nil {
		t.Errorf("--json output is not JSON: %q", res.out)
	}
	contains(t, "standard error", res.err, "Claude Code is older than")
}

type clientFunc func(api.Request) (api.Response, error)

func (f clientFunc) Call(r api.Request) (api.Response, error) { return f(r) }

// coreLikeDecls declares the core's changes command with the core's
// operation names, for the tests that need no warden.
func coreLikeDecls() []*decl.Decl {
	d := decl.New("core")
	d.Op(decl.Op{Name: "changes_list", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "changes", Synopsis: "nestbox changes", Kind: decl.CommandQuery, Op: "changes_list",
		List: &decl.List{Rows: "changes", Columns: []decl.Column{{Head: "ID", Field: "id"}}}})
	return []*decl.Decl{d}
}

func TestAnErrorPrintsItsMessageAndExitsWithItsCode(t *testing.T) {
	t.Parallel()
	c := clientFunc(func(req api.Request) (api.Response, error) {
		return api.Fail(&api.Error{Code: "custom", Message: "It broke.", Where: "Try elsewhere.", Exit: 5}), nil
	})
	res := runWith(t, c, coreLikeDecls(), true, nil, nil, "changes")
	if res.code != 5 || res.err != "error: it broke; try elsewhere\n" || res.out != "" {
		t.Errorf("%+v", res)
	}
	res = runWith(t, c, coreLikeDecls(), true, nil, nil, "changes", "--json")
	var v struct {
		Error api.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || v.Error.Code != "custom" || v.Error.Exit != 5 || res.err != "" {
		t.Errorf("--json error: %+v %v", res, err)
	}
	bad := clientFunc(func(req api.Request) (api.Response, error) {
		return api.Fail(&api.Error{Code: "x", Message: "Odd.", Exit: 0}), nil
	})
	if res := runWith(t, bad, coreLikeDecls(), true, nil, nil, "changes"); res.code != 1 {
		t.Errorf("an error with no exit code exits %d, want 1", res.code)
	}
}

func TestNoWardenIsExitFourWithWhatToDo(t *testing.T) {
	t.Parallel()
	down := clientFunc(func(req api.Request) (api.Response, error) {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown,
			Message: "nestbox's background process is not running.", Where: "The keeper starts it again by itself."}
	})
	res := runWith(t, down, coreLikeDecls(), true, nil, nil, "changes")
	if res.code != api.ExitWardenDown {
		t.Errorf("exit %d, want 4", res.code)
	}
	contains(t, "message", res.err, "error: nestbox's background process is not running; the keeper starts it again")
}

func TestAReplyThatCannotBeUnderstoodIsAnErrorNotAPanic(t *testing.T) {
	t.Parallel()
	c := clientFunc(func(req api.Request) (api.Response, error) {
		return api.Response{V: 1, OK: true, Data: json.RawMessage(`"text"`)}, nil
	})
	d := coreLikeDecls()
	if res := runWith(t, c, d, true, nil, nil, "changes"); res.code != 1 {
		t.Errorf("exit %d for a reply of the wrong shape", res.code)
	}
}

type fakeKey struct{ name string }

func (k fakeKey) Name() string           { return k.name }
func (fakeKey) Scope() decl.Scope        { return decl.Host }
func (fakeKey) Confirm() decl.Confirm    { return decl.AtOnce }
func (fakeKey) Effect() decl.Effect      { return decl.Now }
func (fakeKey) Default() string          { return "10m" }
func (fakeKey) Doc() string              { return "A thing." }
func (fakeKey) Values() string           { return "text" }
func (fakeKey) Details() string          { return "" }
func (fakeKey) Examples() []decl.Example { return nil }
func (fakeKey) OffAllowed() bool         { return false }
func (fakeKey) Reserved() string         { return "" }

func TestACommandWithNoOperationGetsTheDeclaredKeys(t *testing.T) {
	t.Parallel()
	d := decl.New("keys")
	d.Key(fakeKey{"usage.interval"}, fakeKey{"usage.record"})
	d.Command(decl.Command{Name: "settings keys", Synopsis: "nestbox settings keys", Kind: decl.CommandQuery, Group: "g",
		Help: "List the keys.", List: &decl.List{Rows: "keys", Key: "name", Columns: []decl.Column{{Head: "KEY", Field: "name"},
			{Head: "DEFAULT", Field: "default"}, {Head: "MEANING", Field: "description"}}}})
	res := runWith(t, &recorder{}, []*decl.Decl{d}, true, nil, nil, "settings", "keys", "--json")
	var answer struct {
		Schema int
		Keys   []map[string]string
	}
	if err := json.Unmarshal([]byte(res.out), &answer); err != nil || len(answer.Keys) != 2 || answer.Schema != 1 {
		t.Fatalf("%v %q", err, res.out)
	}
	rows := answer.Keys
	want := map[string]string{"name": "usage.interval", "default": "10m", "scope": "host", "confirmation": "A", "effect": "now", "description": "A thing."}
	for k, v := range want {
		if rows[0][k] != v {
			t.Errorf("%s = %q, want %q", k, rows[0][k], v)
		}
	}
	res = runWith(t, &recorder{}, []*decl.Decl{d}, false, nil, nil, "settings", "keys")
	lines := strings.Split(strings.TrimRight(res.out, "\n"), "\n")
	if len(lines) != 3 || strings.Fields(lines[0])[0] != "KEY" || !strings.HasPrefix(lines[1], "usage.interval") ||
		!strings.Contains(lines[2], "10m") || !strings.HasSuffix(lines[2], "A thing.") {
		t.Errorf("the key table: %q", res.out)
	}
	if res = runWith(t, &recorder{}, []*decl.Decl{d}, false, nil, nil, "settings", "keys", "-q"); res.out != "usage.interval\nusage.record\n" {
		t.Errorf("-q: %q", res.out)
	}
}

func TestNestboxAlonePrintsTheHelp(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	res, help := w.run(false, nil), w.run(false, nil, "help")
	if res.code != api.ExitOK || res.err != "" || res.out != help.out || !strings.Contains(res.out, "Usage: nestbox <command>") {
		t.Errorf("%+v", res)
	}
}

func TestOnlyTheProgramsOwnHelpNamesThePageOfTheCommands(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	const link = "https://kitsprout.github.io/nestbox/commands/\n"
	for _, args := range [][]string{{"help"}, {"help", "all"}} {
		if res := w.run(false, nil, args...); !strings.HasSuffix(res.out, link) {
			t.Errorf("%v does not end with the link: %q", args, res.out)
		}
	}
	if res := w.run(false, nil, "help", "changes"); res.code != api.ExitOK || strings.Contains(res.out, "https://") {
		t.Errorf("a command's help: %+v", res)
	}
}

func TestEveryUsageErrorIsItsErrorLineAndOneUsageLine(t *testing.T) {
	t.Parallel()
	d := decl.New("m")
	d.Op(decl.Op{Name: "a", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "inbox list", Synopsis: "nestbox inbox list", Op: "a"},
		decl.Command{Name: "inbox read", Synopsis: "nestbox inbox read <id>", Op: "a"})
	for _, c := range []struct {
		args       []string
		err, usage string
	}{
		{[]string{"bogus"}, `error: unknown command "bogus"`, "Usage: nestbox <command> [options]"},
		{[]string{"--bogus"}, `error: unknown option "--bogus"`, "Usage: nestbox <command> [options]"},
		{[]string{"inbox"}, `error: "inbox" needs a command`, "Usage: nestbox inbox list; nestbox inbox read <id>"},
		{[]string{"inbox", "read"}, "error: missing <id>", "Usage: nestbox inbox read <id>"},
		{[]string{"inbox", "read", "x", "--bogus"}, "error: unknown option --bogus", "Usage: nestbox inbox read <id>"},
	} {
		res := runWith(t, &recorder{}, []*decl.Decl{d}, true, nil, nil, c.args...)
		if want := c.err + "\n" + c.usage + "\n"; res.code != api.ExitUsage || res.err != want || res.out != "" {
			t.Errorf("%v: exit %d, standard error %q, want %q; standard output %q", c.args, res.code, res.err, want, res.out)
		}
	}
}

func TestAUsageErrorTheWardenFindsKeepsOnlyWhatHappenedBeforeTheUsageLine(t *testing.T) {
	t.Parallel()
	d := decl.New("m")
	d.Op(decl.Op{Name: "a", Kind: decl.Query, Args: struct {
		Key string `json:"key"`
	}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "put", Synopsis: "nestbox put <key>", Op: "a"})
	c := clientFunc(func(req api.Request) (api.Response, error) {
		return api.Response{Error: &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: "nestbox has no setting x; run 'nestbox settings keys' to list settings."}}, nil
	})
	res := runWith(t, c, []*decl.Decl{d}, true, nil, nil, "put", "x")
	if want := "error: nestbox has no setting x\nUsage: nestbox put <key>\n"; res.code != api.ExitUsage || res.err != want {
		t.Errorf("exit %d, %q, want %q", res.code, res.err, want)
	}
	res = runWith(t, c, []*decl.Decl{d}, true, nil, nil, "put", "x", "--json")
	var e struct{ Error api.Error }
	if json.Unmarshal([]byte(res.out), &e) != nil || e.Error.Message != "nestbox has no setting x; usage: nestbox put <key>" || e.Error.Exit != api.ExitUsage {
		t.Errorf("JSON %q", res.out)
	}
}

func TestDashHIsTheShortFormOfHelpInEveryCommand(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	for _, c := range console.NewTable(w.h.W.Declarations()).Cmds {
		long := w.run(false, nil, append(strings.Fields(c.Name), "--help")...)
		short := w.run(false, nil, append(strings.Fields(c.Name), "-h")...)
		if short.code != 0 || short.out != long.out || short.out == "" {
			t.Errorf("%s -h: exit %d, %q; --help %q", c.Name, short.code, short.out, long.out)
		}
	}
	if long, short := w.run(false, nil, "--help"), w.run(false, nil, "-h"); short.out != long.out || short.code != 0 {
		t.Errorf("nestbox -h: %q", short.out)
	}
}

func TestAUsageErrorWithJSONIsTheJSONErrorObject(t *testing.T) {
	t.Parallel()
	w := newWarden(t)
	for _, args := range [][]string{{"nosuchcommand", "--json"}, {"--json", "nosuchcommand"}, {"changes", "show", "--json"},
		{"settings", "--json", "--fields", "a"}, {"changes", "--json", "-q"}, {"changes", "--bogus", "--json"},
		{"changes", "--json", "--bogus"}} {
		res := w.run(false, nil, args...)
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Exit    int    `json:"exit"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(res.out), &e); err != nil || e.Error.Exit != api.ExitUsage || e.Error.Message == "" || res.code != api.ExitUsage {
			t.Errorf("%v: %+v %v", args, res, err)
		}
	}
}
