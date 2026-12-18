package cli

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// rowsClient answers the things operation with n rows, newest first, and
// every other operation with an empty object.
type rowsClient struct {
	n    int
	reqs []api.Request
}

func (c *rowsClient) Call(req api.Request) (api.Response, error) {
	c.reqs = append(c.reqs, req)
	if req.Op != "things" {
		return api.Reply(map[string]any{})
	}
	type row struct {
		ID      string    `json:"id"`
		State   string    `json:"state"`
		Note    string    `json:"note"`
		Created time.Time `json:"created_at"`
	}
	rows := make([]row, c.n)
	for i := range rows {
		rows[i] = row{ID: fmt.Sprintf("t-%02d", i+1), State: "open", Created: time.Date(2026, 12, 1, 9, i, 0, 0, time.UTC)}
		if i == 0 {
			rows[0].Note = "first"
		}
	}
	return api.Reply(map[string]any{"things": rows})
}

type thingsArgs struct {
	Folder string `json:"folder"`
	Short  string `json:"short"`
	Since  string `json:"since"`
	All    bool   `json:"all"`
	ID     string `json:"id"`
	Full   bool   `json:"verbose"`
}

func listDecls() []*decl.Decl {
	d := decl.New("things")
	d.Op(
		decl.Op{Name: "things", Kind: decl.Query, Args: thingsArgs{}, Reply: struct{}{}},
		decl.Op{Name: "things_run", Kind: decl.Action, Args: struct{}{}, Reply: struct{}{}},
	)
	cols := []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state"}, {Head: "NOTE", Field: "note"},
		{Head: "CREATED", Field: "created_at", Time: true}}
	d.Command(
		decl.Command{Name: "things", Examples: []decl.Example{{Line: "nestbox things --all", Doc: "Show it."}}, Synopsis: "nestbox things [--folder <name>] [--since <t>] [--all] [-v] [--json]",
			Kind: decl.CommandQuery, Op: "things", Group: "t", Help: "List the things.",
			List: &decl.List{Rows: "things", Columns: cols, Limit: 30, Empty: "No things."},
			Flags: []decl.Flag{{Name: "folder", Value: "short", Doc: "only this folder's"},
				{Name: "since", Value: "t", Doc: "only newer"}, {Name: "all", Doc: "every state"},
				{Name: "v", Short: true, Field: "verbose", Doc: "the full list"}}},
		decl.Command{Name: "things show", Synopsis: "nestbox things show <id>", Kind: decl.CommandQuery, Op: "things",
			Group: "t", Help: "Show one thing."},
		decl.Command{Name: "things run", Synopsis: "nestbox things run", Kind: decl.CommandAction, Op: "things_run",
			Group: "t", Help: "Run the things.", Waiting: "Running the things..."},
		decl.Command{Name: "recent", Synopsis: "nestbox recent [--all]", Kind: decl.CommandQuery, Op: "things",
			Group: "t", Help: "List the recent things.",
			List:  &decl.List{Rows: "things", Columns: cols[:2], Limit: 30, CutWith: []string{"all"}},
			Flags: []decl.Flag{{Name: "all", Doc: "every state"}}},
		decl.Command{Name: "view", Synopsis: "nestbox view [-v]", Kind: decl.CommandQuery, Op: "things", Group: "t",
			Help: "A short view, or the full reply.", JSONArg: "verbose", NoFields: true,
			Flags: []decl.Flag{{Name: "v", Short: true, Field: "verbose", Doc: "the full reply"}}},
		decl.Command{Name: "keys", Synopsis: "nestbox keys", Kind: decl.CommandQuery, Op: "things", Group: "t",
			Help: "An unbounded list.", List: &decl.List{Rows: "things", Columns: cols[:2], Footer: "Close a thing with nestbox things run."}},
	)
	return []*decl.Decl{d}
}

func runList(t *testing.T, n int, terminal bool, args ...string) (result, *rowsClient) {
	t.Helper()
	c := &rowsClient{n: n}
	return runWith(t, c, listDecls(), terminal, nil, nil, args...), c
}

func TestAListPrintsOneTableWithAHeaderAndDashesForEmptyValues(t *testing.T) {
	res, _ := runList(t, 3, false, "things")
	if res.code != 0 || res.err != "" {
		t.Fatalf("%+v", res)
	}
	lines := strings.Split(strings.TrimRight(res.out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d lines, want a header and 3 rows:\n%s", len(lines), res.out)
	}
	if strings.Fields(lines[0])[0] != "ID" || strings.Contains(res.out, "|") || strings.Contains(res.out, "---") {
		t.Errorf("header or borders: %q", lines[0])
	}
	if got := strings.Fields(lines[1]); strings.Join(got, " ") != "t-01 open first 2026-12-01 09:00" {
		t.Errorf("first row %q", lines[1])
	}
	if got := strings.Fields(lines[2]); got[2] != "-" {
		t.Errorf("an empty value is not a dash: %q", lines[2])
	}
}

func TestAnEmptyListSaysSoInOneLine(t *testing.T) {
	res, _ := runList(t, 0, false, "things")
	if res.out != "" || res.err != "No things.\n" || res.code != 0 {
		t.Errorf("%+v", res)
	}
	if res, _ = runList(t, 0, false, "keys"); !strings.HasPrefix(res.out, "ID") || strings.Count(res.out, "\n") != 1 {
		t.Errorf("an empty list with no text prints its header: %q", res.out)
	}
}

func TestQuietPrintsOnlyTheKeyOfEachRow(t *testing.T) {
	res, _ := runList(t, 3, false, "things", "-q")
	if res.out != "t-01\nt-02\nt-03\n" {
		t.Errorf("%q", res.out)
	}
	if res, _ = runList(t, 3, false, "things", "-q", "--json"); res.code != api.ExitUsage {
		t.Errorf("-q with --json exits %d, want 2", res.code)
	}
	if res, _ = runList(t, 3, false, "things", "show", "t-01", "-q"); res.code != api.ExitUsage {
		t.Errorf("-q on a command that is no list exits %d, want 2", res.code)
	}
}

func TestAGrowingListIsCutByDefaultAndTheCutIsTold(t *testing.T) {
	res, _ := runList(t, 42, false, "things")
	if n := strings.Count(res.out, "\n"); n != 31 {
		t.Errorf("%d lines on standard output, want the header and 30 rows", n)
	}
	if res.err != "... 12 more (--limit 0 for all)\n" {
		t.Errorf("standard error %q", res.err)
	}
	res, _ = runList(t, 42, false, "things", "--limit", "0")
	if n := strings.Count(res.out, "\n"); n != 43 || res.err != "" {
		t.Errorf("--limit 0: %d lines, standard error %q", n, res.err)
	}
	res, _ = runList(t, 42, false, "things", "--limit", "5")
	if n := strings.Count(res.out, "\n"); n != 6 || res.err != "... 37 more (--limit 0 for all)\n" {
		t.Errorf("--limit 5: %d lines, standard error %q", n, res.err)
	}
	res, _ = runList(t, 30, false, "things")
	if res.err != "" {
		t.Errorf("a list that fits says %q", res.err)
	}
	for _, bad := range []string{"-1", "many"} {
		if res, _ = runList(t, 3, false, "things", "--limit", bad); res.code != api.ExitUsage {
			t.Errorf("--limit %s exits %d, want 2", bad, res.code)
		}
	}
	if res, _ = runList(t, 3, false, "keys", "--limit", "2"); res.code != api.ExitUsage {
		t.Errorf("--limit on a list that is not cut exits %d, want 2", res.code)
	}
}

func TestACutListCarriesTruncatedAndTotalInJSON(t *testing.T) {
	res, _ := runList(t, 42, false, "things", "--json")
	var v struct {
		Things    []map[string]any `json:"things"`
		Truncated bool             `json:"truncated"`
		Total     int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Things) != 30 || !v.Truncated || v.Total != 42 {
		t.Errorf("%v %d rows, truncated %v, total %d", err, len(v.Things), v.Truncated, v.Total)
	}
	if res.err != "... 12 more (--limit 0 for all)\n" {
		t.Errorf("standard error %q", res.err)
	}
	res, _ = runList(t, 4, false, "things", "--json")
	v.Things, v.Truncated, v.Total = nil, true, 0
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Things) != 4 || v.Truncated || v.Total != 4 {
		t.Errorf("an uncut list: %v %d rows, truncated %v, total %d", err, len(v.Things), v.Truncated, v.Total)
	}
	if res, _ = runList(t, 4, false, "keys", "--json"); strings.Contains(res.out, "truncated") {
		t.Errorf("a list that is never cut carries truncated: %s", res.out)
	}
}

func TestSharedOptionsMayComeBeforeTheCommandWord(t *testing.T) {
	res, _ := runList(t, 2, false, "--plain", "things")
	if res.code != 0 || !strings.Contains(res.out, "t-01") {
		t.Errorf("--plain things: %+v", res)
	}
	res, _ = runList(t, 2, false, "--json", "--plain", "things")
	var v struct {
		Things []map[string]any `json:"things"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Things) != 2 {
		t.Errorf("--json --plain things: %v %+v", err, res)
	}
	res, _ = runList(t, 2, false, "--bogus", "things")
	if res.code != api.ExitUsage {
		t.Errorf("an unknown option first: %+v", res)
	}
}

func TestFieldsKeepsOnlyTheNamedMembersAndNeedsJSON(t *testing.T) {
	res, _ := runList(t, 2, false, "things", "--json", "--fields", "id,state")
	var v struct {
		Things []map[string]any `json:"things"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Things) != 2 || len(v.Things[0]) != 2 ||
		v.Things[0]["id"] != "t-01" || v.Things[0]["state"] != "open" {
		t.Errorf("%v %s", err, res.out)
	}
	res, _ = runList(t, 2, false, "things", "--fields", "id")
	if res.code != api.ExitUsage || !strings.Contains(res.err, "--fields") {
		t.Errorf("--fields without --json: %+v", res)
	}
	res, _ = runList(t, 2, false, "things", "show", "t-01", "--json", "--fields", "things")
	if res.code != 0 || strings.Contains(res.out, "truncated") {
		t.Errorf("--fields of a single reply: %+v", res)
	}
}

func TestSharedFilterOptionsReachTheOperation(t *testing.T) {
	_, c := runList(t, 1, false, "things", "--folder", "web", "--since", "2h", "--all", "-v")
	var a map[string]any
	if err := json.Unmarshal(c.reqs[0].Args, &a); err != nil || a["folder"] != "web" || a["since"] != "2h" ||
		a["all"] != true || a["verbose"] != true {
		t.Errorf("sent %s (%v)", c.reqs[0].Args, err)
	}
}

func TestANounThatTakesNoObjectAnswersAnUnknownVerb(t *testing.T) {
	res, c := runList(t, 1, false, "things", "mystery")
	if res.code != api.ExitUsage || !strings.Contains(res.err, `unknown command "things mystery"`) || len(c.reqs) != 0 {
		t.Errorf("%+v, %d requests", res, len(c.reqs))
	}
	if res, _ = runList(t, 1, false, "things", "show"); res.code != api.ExitUsage {
		t.Errorf("a verb with its object missing exits %d", res.code)
	}
}

func TestARemovedFormAnswersAnErrorAndTheUsageLineOfTheNewFormAndSendsNothing(t *testing.T) {
	for args, want := range map[string]string{
		"changes list":                     "nestbox changes",
		"changes status chg-1":             "nestbox changes show <id>",
		"settings show web":                "nestbox settings [--folder <name>]",
		"settings --keys":                  "nestbox settings keys",
		"set backup.keep_count 3":          "nestbox settings set <key> <value>",
		"claude-set permissions.deny x":    "nestbox settings claude-set",
		"update --now":                     "nestbox update run",
		"update --mode off":                "nestbox settings set update.claude auto|off",
		"backup --now":                     "nestbox backup run",
		"restore chg-1":                    "nestbox backup restore",
		"login status":                     "nestbox login",
		"context cse_a --json":             "nestbox sessions <address-or-id>",
		"update --json --now":              "nestbox update run",
		"changes list --json":              "nestbox changes",
		"settings show --effective --json": "nestbox settings [--folder <name>]",
	} {
		res, c := runList(t, 1, false, strings.Fields(args)...)
		if strings.Contains(args, "--json") {
			// With --json the one line is the JSON error object.
			var e struct {
				Error struct{ Message, Usage string }
			}
			if err := json.Unmarshal([]byte(res.out), &e); err != nil || res.code != api.ExitUsage || res.err != "" ||
				!strings.Contains(e.Error.Message, "is no longer a command") || !strings.HasPrefix(e.Error.Usage, want) || len(c.reqs) != 0 {
				t.Errorf("%s: %+v, %d requests", args, res, len(c.reqs))
			}
			continue
		}
		if res.code != api.ExitUsage || res.out != "" || len(c.reqs) != 0 {
			t.Errorf("%s: %+v, %d requests", args, res, len(c.reqs))
			continue
		}
		if strings.Count(res.err, "\n") != 2 || !strings.HasPrefix(res.err, "error: ") || !strings.Contains(res.err, "\nUsage: "+want) {
			t.Errorf("%s: standard error %q, want the error line and the usage line naming %q", args, res.err, want)
		}
	}
	// The new forms are not caught by the table.
	for _, args := range []string{"changes", "update run", "update", "backup run", "settings keys", "logs --folder web"} {
		if f, ok := movedTo(strings.Fields(args)); ok {
			t.Errorf("%q is a current form but the table answers %+v", args, f)
		}
	}
}

func TestEveryRemovedFormIsAnsweredFromOneTableWithNoAliasAndAnExistingNewForm(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range RemovedForms() {
		key := strings.Join(f.Words, " ") + "|" + f.Flag
		if seen[key] {
			t.Errorf("%s is in the table twice", key)
		}
		seen[key] = true
		if f.Now == "" || !strings.HasPrefix(f.Now, "nestbox ") {
			t.Errorf("%s: the new form %q", key, f.Now)
		}
	}
}

func TestHelpShowsJSONAndVersionOnce(t *testing.T) {
	res, _ := runList(t, 1, false, "help", "all")
	if res.code != 0 || strings.Count(res.out, "--json") != 0 {
		t.Errorf("help all names --json %d times; a command's help names it:\n%s", strings.Count(res.out, "--json"), res.out)
	}
	res, _ = runList(t, 1, false, "help", "things")
	if res.code != 0 {
		t.Fatalf("%+v", res)
	}
	res, _ = runList(t, 1, false, "things", "--help")
	if strings.Count(res.out, "[--json]") != 0 || strings.Count(res.out, "  --json  ") != 1 {
		t.Errorf("--help names the option --json once, never in the usage line:\n%s", res.out)
	}
	contains(t, "help", res.out, "Usage: nestbox things [--folder <name>]", "Examples:", "--limit <n>", "--fields <a,b,c>", "-q", "-v", "--folder <name>")
	if strings.Contains(res.out, "[--json] [--json]") {
		t.Errorf("--json twice in the usage line: %s", res.out)
	}
}

func TestJSONIsIndentedOnlyOnATerminal(t *testing.T) {
	res, _ := runList(t, 1, false, "things", "show", "t-01", "--json")
	if strings.Count(strings.TrimRight(res.out, "\n"), "\n") != 0 || res.out[0] != '{' {
		t.Errorf("not a terminal: %q", res.out)
	}
	res, _ = runList(t, 1, true, "things", "show", "t-01", "--json")
	if strings.Count(res.out, "\n") < 3 || !strings.Contains(res.out, "\n  \"") {
		t.Errorf("a terminal: %q", res.out)
	}
}

func TestAnErrorInJSONFollowsTheSameIndentRule(t *testing.T) {
	c := errClient{}
	res := runWith(t, c, listDecls(), false, nil, nil, "things", "--json")
	if strings.Count(strings.TrimRight(res.out, "\n"), "\n") != 0 || !strings.Contains(res.out, `"error"`) {
		t.Errorf("%q", res.out)
	}
}

type errClient struct{}

func (errClient) Call(api.Request) (api.Response, error) {
	return api.Response{OK: false, Error: &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "No."}}, nil
}

type pointerArgs struct {
	Limit *int     `json:"limit,omitempty"`
	On    *bool    `json:"on,omitempty"`
	Name  *string  `json:"name,omitempty"`
	Ratio *float64 `json:"ratio,omitempty"`
}

func TestAnOptionOfAPointerFieldIsReadAndSentAsItsValue(t *testing.T) {
	d := decl.New("pointers")
	d.Op(decl.Op{Name: "pointed", Kind: decl.Query, Args: pointerArgs{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "pointed", Synopsis: "nestbox pointed [--limit <n>] [--on <b>] [--name <s>] [--ratio <x>]",
		Kind: decl.CommandQuery, Op: "pointed", Group: "p", Help: "Take pointers.",
		Flags: []decl.Flag{{Name: "limit", Value: "n", Doc: "a number"}, {Name: "on", Value: "b", Doc: "a yes or no"},
			{Name: "name", Value: "s", Doc: "a text"}, {Name: "ratio", Value: "x", Doc: "a number"}}})
	for _, c := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"pointed", "--limit", "0"}, map[string]any{"limit": 0.0}},
		{[]string{"pointed", "--limit", "5", "--on", "true", "--name", "x", "--ratio", "0.5"},
			map[string]any{"limit": 5.0, "on": true, "name": "x", "ratio": 0.5}},
	} {
		cl := &rowsClient{}
		res := runWith(t, cl, []*decl.Decl{d}, false, nil, nil, c.args...)
		if res.code != 0 || len(cl.reqs) != 1 {
			t.Fatalf("%v: %+v, %d requests", c.args, res, len(cl.reqs))
		}
		var got map[string]any
		if err := json.Unmarshal(cl.reqs[0].Args, &got); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: sent %s, want %v", c.args, cl.reqs[0].Args, c.want)
		}
	}
}

func TestJSONSetsTheArgumentANamedCommandAsksTheFullReplyWith(t *testing.T) {
	_, c := runList(t, 1, false, "view")
	if len(c.reqs) != 1 || strings.Contains(string(c.reqs[0].Args), "verbose") {
		t.Fatalf("the plain view asked %s", c.reqs[0].Args)
	}
	_, c = runList(t, 1, false, "view", "--json")
	if len(c.reqs) != 1 || !strings.Contains(string(c.reqs[0].Args), `"verbose":true`) {
		t.Fatalf("--json asked %s", c.reqs[0].Args)
	}
}

func TestAListWithCutOptionsIsCutOnlyWhenOneOfThemIsGiven(t *testing.T) {
	res, _ := runList(t, 42, false, "recent")
	if n := strings.Count(res.out, "\n"); n != 43 || res.err != "" {
		t.Errorf("a plain listing: %d lines, standard error %q", n, res.err)
	}
	res, _ = runList(t, 42, false, "recent", "--json")
	var v struct {
		Things    []map[string]any `json:"things"`
		Truncated bool             `json:"truncated"`
		Total     int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Things) != 42 || v.Truncated || v.Total != 42 {
		t.Errorf("a plain listing in JSON: %v %d rows, truncated %v, total %d", err, len(v.Things), v.Truncated, v.Total)
	}
	res, _ = runList(t, 42, false, "recent", "--all")
	if n := strings.Count(res.out, "\n"); n != 31 || res.err != "... 12 more (--limit 0 for all)\n" {
		t.Errorf("with a cut option: %d lines, standard error %q", n, res.err)
	}
	res, _ = runList(t, 42, false, "recent", "--limit", "5")
	if n := strings.Count(res.out, "\n"); n != 6 {
		t.Errorf("--limit on a plain listing: %d lines", n)
	}
}

func TestAColumnCanNameAMemberInsideAnObjectOfTheRow(t *testing.T) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"context":{"percent":42.5},"nothing":null}`), &row); err != nil {
		t.Fatal(err)
	}
	if got := string(member(row, "context.percent")); got != "42.5" {
		t.Errorf("nested member %q", got)
	}
	for _, f := range []string{"nothing.percent", "context.absent", "absent.percent"} {
		if got := member(row, f); len(got) != 0 && string(got) != "null" {
			t.Errorf("%s gave %q", f, got)
		}
	}
}

// A count column reads in thousands and writes its share in parentheses
// when the row has one; JSON keeps the numbers.
func TestACountColumnWritesItsShareInParenthesesWhenThereIsOne(t *testing.T) {
	col := decl.Column{Head: "CONTEXT", Field: "context.used_tokens", Count: true, Share: "context.percent"}
	for in, want := range map[string]string{
		`{"context":{"used_tokens":102345,"percent":51.1}}`: "102k (51.1%)",
		`{"context":{"used_tokens":850,"percent":0.4}}`:     "850 (0.4%)",
		`{"context":{"used_tokens":102345,"percent":null}}`: "102k",
		`{"context":null}`: "",
	} {
		var row map[string]json.RawMessage
		if err := json.Unmarshal([]byte(in), &row); err != nil {
			t.Fatal(err)
		}
		if got := (&run{}).noted(row, col); got != want {
			t.Errorf("%s gives %q, want %q", in, got, want)
		}
	}
}

// cutClient answers the cuts operation like a list that cuts its own rows: it
// reads the limit it is sent (0: every row) and tells the whole count.
type cutClient struct {
	total int
	reqs  []api.Request
}

func (c *cutClient) Call(req api.Request) (api.Response, error) {
	c.reqs = append(c.reqs, req)
	var a struct {
		Limit int `json:"limit"`
	}
	_ = json.Unmarshal(req.Args, &a)
	n := c.total
	if a.Limit > 0 && a.Limit < n {
		n = a.Limit
	}
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = map[string]any{"id": fmt.Sprintf("c-%02d", i+1)}
	}
	return api.Reply(map[string]any{"cuts": rows, "total": c.total, "truncated": n < c.total})
}

func cutDecls() []*decl.Decl {
	d := decl.New("cuts")
	d.Op(decl.Op{Name: "cuts", Kind: decl.Query, Args: struct {
		Limit int `json:"limit,omitempty"`
	}{}, Reply: struct{}{}})
	d.Command(decl.Command{Name: "cuts", Examples: []decl.Example{{Line: "nestbox cuts", Doc: "Show it."}}, Synopsis: "nestbox cuts", Kind: decl.CommandQuery,
		Op: "cuts", Group: "c", Help: "List the cuts.",
		List: &decl.List{Rows: "cuts", Limit: 5, Columns: []decl.Column{{Head: "ID", Field: "id"}}, LimitArg: true}})
	return []*decl.Decl{d}
}

func TestAListThatCutsItsOwnRowsIsSentTheCutAndTellsTheTotalFromTheReply(t *testing.T) {
	for _, c := range []struct {
		args  []string
		limit float64
		rows  int
		err   string
	}{
		{[]string{"cuts"}, 5, 5, "... 95 more (--limit 0 for all)\n"},
		{[]string{"cuts", "--limit", "7"}, 7, 7, "... 93 more (--limit 0 for all)\n"},
		{[]string{"cuts", "--limit", "0"}, 0, 100, ""},
	} {
		cl := &cutClient{total: 100}
		res := runWith(t, cl, cutDecls(), false, nil, nil, c.args...)
		var sent map[string]any
		if len(cl.reqs) == 1 && len(cl.reqs[0].Args) > 0 {
			_ = json.Unmarshal(cl.reqs[0].Args, &sent)
		}
		if len(cl.reqs) != 1 || c.limit == 0 && sent["limit"] != nil || c.limit != 0 && sent["limit"] != c.limit {
			t.Errorf("%v: sent %v", c.args, cl.reqs)
		}
		if n := strings.Count(res.out, "\n"); n != c.rows+1 || res.err != c.err {
			t.Errorf("%v: %d lines, standard error %q", c.args, n, res.err)
		}
	}
	cl := &cutClient{total: 100}
	res := runWith(t, cl, cutDecls(), false, nil, nil, "cuts", "--json")
	var v struct {
		Cuts      []map[string]any `json:"cuts"`
		Truncated bool             `json:"truncated"`
		Total     int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(res.out), &v); err != nil || len(v.Cuts) != 5 || !v.Truncated || v.Total != 100 {
		t.Errorf("%v %d rows, truncated %v, total %d", err, len(v.Cuts), v.Truncated, v.Total)
	}
}

func TestAListsFooterEndsTheTableButNotAnEmptyListNorQuietNorJSON(t *testing.T) {
	const footer = "Close a thing with nestbox things run."
	res, _ := runList(t, 2, false, "keys")
	if res.err != "\n"+footer+"\n" {
		t.Errorf("the table does not end with the footer: %q", res.out)
	}
	for _, args := range [][]string{{"keys", "-q"}, {"keys", "--json"}} {
		if res, _ = runList(t, 2, false, args...); strings.Contains(res.out, footer) {
			t.Errorf("%v prints the footer: %q", args, res.out)
		}
	}
	if res, _ = runList(t, 0, false, "keys"); strings.Contains(res.out, footer) {
		t.Errorf("an empty list prints the footer: %q", res.out)
	}
}
