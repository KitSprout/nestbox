package decl

import (
	"encoding/json"
	"strings"
	"testing"
)

type testKey struct {
	name  string
	scope Scope
}

func (k testKey) Name() string      { return k.name }
func (k testKey) Scope() Scope      { return k.scope }
func (k testKey) Confirm() Confirm  { return AtOnce }
func (k testKey) Effect() Effect    { return Now }
func (k testKey) Default() string   { return `"10m"` }
func (k testKey) Doc() string       { return "Recording interval." }
func (k testKey) OffAllowed() bool  { return false }
func (k testKey) Reserved() string  { return "" }
func (testKey) Values() string      { return "text" }
func (testKey) Details() string     { return "" }
func (testKey) Examples() []Example { return nil }

type testCode struct{ name string }

func (c testCode) Name() string     { return c.name }
func (c testCode) Kind() EventKind  { return ActionEvent }
func (c testCode) Doc() string      { return "A folder is down." }
func (c testCode) Shared() bool     { return false }
func (c testCode) Brief() string    { return "" }
func (testCode) Messages() []string { return nil }

type statusReply struct {
	State string `json:"state"`
}

func sample(module string) *Decl {
	d := New(module)
	d.Key(testKey{"usage.interval", Host})
	d.Code(testCode{"folder_down"})
	d.Op(Op{Name: "status_show", Kind: Query, Reply: statusReply{}, Doc: "The host's status."})
	d.Tool(Tool{Name: "status_show", Op: "status_show", Command: "status", Description: "Show the host's status.", Group: "status",
		Schema: json.RawMessage(`{"type":"object"}`)})
	d.Command(Command{Name: "status", Synopsis: "nestbox status [--json]", Kind: CommandQuery, Op: "status_show",
		Flags: []Flag{{Name: "wide", Short: false, Doc: "Print more."}}, Examples: []Example{{Line: "nestbox status", Doc: "Show it."}},
		Render: func(reply json.RawMessage, out Out) error { out.Verbatim(string(reply)); return nil }})
	d.Table("status_marks")
	d.Migration(Migration{Version: 1, SQL: "CREATE TABLE status_marks (id INTEGER PRIMARY KEY)"})
	d.Limit(Limit{Name: "no_boot_service", Text: "The host starts nestbox only at login.", Environments: []string{"macos"}})
	return d
}

func TestDeclCollectsWhatAModuleDeclares(t *testing.T) {
	d := sample("status")
	if d.Module() != "status" {
		t.Fatalf("module %q", d.Module())
	}
	if len(d.Keys()) != 1 || len(d.Codes()) != 1 || len(d.Ops()) != 1 || len(d.Tools()) != 1 ||
		len(d.Commands()) != 1 || len(d.Tables()) != 1 || len(d.Migrations()) != 1 || len(d.Limits()) != 1 {
		t.Fatalf("declarations not all collected: %+v", d)
	}
	var out verbatimOut
	if err := d.Commands()[0].Render(json.RawMessage(`{"state":"ok"}`), &out); err != nil || out.text != `{"state":"ok"}` {
		t.Fatalf("render %q %v", out.text, err)
	}
	if errs := Check(d); len(errs) != 0 {
		t.Fatalf("a valid declaration set has problems: %v", errs)
	}
}

func TestCheckFindsEveryNameDeclaredTwice(t *testing.T) {
	a, b := sample("status"), sample("online")
	b.Table("other") // tables differ; everything else repeats
	got := joined(Check(a, b))
	for _, want := range []string{
		`settings key "usage.interval" is declared by status and online`,
		`event code "folder_down" is declared by status and online`,
		`operation "status_show" is declared by status and online`,
		`tool "status_show" is declared by status and online`,
		`command "status" is declared by status and online`,
		`table "status_marks" is declared by status and online`,
		`limit "no_boot_service" is declared by status and online`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if New("x").Module() != "x" || len(Check(New("status"), New("status"))) == 0 {
		t.Error("two declarations of one module were accepted")
	}
}

func TestCheckFindsBadShapesAndDanglingReferences(t *testing.T) {
	d := New("bad")
	d.Key(testKey{"Usage Interval", Host})
	d.Code(testCode{"Folder-Down"})
	d.Op(Op{Name: "status", Kind: 0})
	d.Tool(Tool{Name: "show", Op: "missing_op", Description: "shows things"})
	d.Tool(Tool{Name: "list", Op: "status", Description: "List things. Then more."})
	d.Tool(Tool{Name: "ask", Op: "status", Description: "Lists things? Then more."})
	d.Command(Command{Name: "status", Op: "missing_op", Kind: CommandQuery})
	d.Migration(Migration{Version: 2}, Migration{Version: 2})
	got := joined(Check(d))
	for _, want := range []string{
		`settings key "Usage Interval": not a dotted lowercase name`,
		`event code "Folder-Down": not a lowercase name`,
		`operation "status": no kind`,
		`tool "show": operation "missing_op" is not declared`,
		`tool "show": the description must be one sentence`,
		`tool "list": the description must be one sentence`,
		`tool "ask": the description must be one sentence`,
		`tool "show": no group, or a group that is not a lowercase name`,
		`command "status": operation "missing_op" is not declared`,
		`bad: migration versions must rise from 1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func joined(errs []error) string {
	var s []string
	for _, e := range errs {
		s = append(s, e.Error())
	}
	return strings.Join(s, "\n")
}

func TestEnumerationsHaveNames(t *testing.T) {
	names := []string{
		Host.String(), Folder.String(), Entry.String(), Rules.String(),
		Confirmed.String(), AtOnce.String(),
		Now.String(), AtRestart.String(), AtNextStart.String(), WhenIdle.String(),
		ActionEvent.String(), RecordEvent.String(),
		Query.String(), Read.String(), Action.String(), Change.String(), HookRequest.String(), ToolCall.String(),
		ToolProcess.String(), Hook.String(), Terminal.String(), Other.String(),
		NoConfirm.String(), Propose.String(), Asks.String(),
		CommandQuery.String(), CommandRead.String(), CommandAction.String(), CommandChange.String(),
		CommandConfirm.String(), CommandInstall.String(), CommandInternal.String(),
	}
	want := "host folder entry rules C A now r s i action record query read action change hook tool " +
		"tool hook terminal other none propose asks query read action change confirm install internal"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("names\n got %s\nwant %s", got, want)
	}
}

func TestWhoMayCallWhat(t *testing.T) {
	cases := []struct {
		class        Class
		kind         OpKind
		realTerminal bool
		may          bool
	}{
		{Terminal, Query, false, true},
		{Terminal, Change, true, true},
		{Terminal, Change, false, false},
		{Terminal, Action, true, true},
		{Terminal, Read, true, true},
		{Terminal, Read, false, false},
		{Terminal, HookRequest, true, false},
		{Terminal, ToolCall, true, false},
		{Other, Query, false, true},
		{Other, Action, true, false},
		{Other, Change, true, false},
		{Other, HookRequest, false, false},
		{Other, ToolCall, false, false},
		// The hook program sends hook signals and asks for its texts; it
		// makes no tool calls.
		{Hook, HookRequest, false, true},
		{Hook, ToolCall, false, false},
		{Hook, Query, false, false},
		{Hook, Change, true, false},
		// The tool process makes tool calls; it sends no hook signals.
		{ToolProcess, ToolCall, false, true},
		{ToolProcess, HookRequest, false, false},
		{ToolProcess, Change, false, false},
		{ToolProcess, Query, false, false},
		{Terminal, OpKind(0), true, false},
	}
	for _, c := range cases {
		if got := MayCall(c.class, c.kind, c.realTerminal); got != c.may {
			t.Errorf("MayCall(%v, %v, terminal %v) = %v, want %v", c.class, c.kind, c.realTerminal, got, c.may)
		}
	}
}

func TestWhoMayCallAnActionWithoutATerminal(t *testing.T) {
	marked, plain := Op{Name: "a", Kind: Action, Unattended: true}, Op{Name: "b", Kind: Action}
	for _, c := range []struct {
		class   Class
		op      Op
		allowed bool
		may     bool
	}{
		{Terminal, marked, true, true},
		{Terminal, marked, false, false},
		{Terminal, plain, true, false},
		{Other, marked, true, false}, // a command a session runs
		{Hook, marked, true, false},
		{ToolProcess, marked, true, false},
	} {
		if got := MayCallUnattended(c.class, c.op, c.allowed); got != c.may {
			t.Errorf("MayCallUnattended(%v, %s, %v) = %v, want %v", c.class, c.op.Name, c.allowed, got, c.may)
		}
	}
}

func TestCheckRefusesAnythingButAnActionWithoutATerminal(t *testing.T) {
	d := New("m")
	d.Op(Op{Name: "one", Kind: Change, Unattended: true}, Op{Name: "two", Kind: Action, Unattended: true})
	if errs := Check(d); len(errs) != 1 || !strings.Contains(errs[0].Error(), `"one"`) {
		t.Fatalf("%v", errs)
	}
}

func TestCheckRequiresAToolOfAChangeOperationToBeEntryOnly(t *testing.T) {
	d := New("m")
	d.Op(Op{Name: "values_open", Kind: Change}, Op{Name: "values_entry", Kind: Change}, Op{Name: "values_show", Kind: Query})
	d.Tool(
		Tool{Name: "values_open", Op: "values_open", Alone: "it is a test", Description: "Set a value.", Group: "values"},
		Tool{Name: "values_entry", Op: "values_entry", Alone: "it is a test", Description: "Set a value from the entry.", EntryOnly: true, Group: "values"},
		Tool{Name: "values_show", Op: "values_show", Alone: "it is a test", Description: "Show a value.", Group: "values"},
	)
	got := joined(Check(d))
	if !strings.Contains(got, `tool "values_open": a tool of the change operation "values_open" must be entry-only`) {
		t.Errorf("the open change tool was accepted:\n%s", got)
	}
	for _, name := range []string{"values_entry", "values_show"} {
		if strings.Contains(got, `"`+name+`"`) {
			t.Errorf("%s was refused:\n%s", name, got)
		}
	}
}

func TestCheckFindsCommandOptionsAndListsThatBreakTheSharedRules(t *testing.T) {
	cmd := func(c Command) []error {
		d := New("m")
		d.Op(Op{Name: "op", Kind: Query})
		c.Name, c.Op, c.Kind = "things", "op", CommandQuery
		c.Examples = []Example{{Line: "nestbox things", Doc: "List the things."}}
		d.Command(c)
		return Check(d)
	}
	list := &List{Rows: "things", Columns: []Column{{Head: "ID", Field: "id"}}}
	for name, c := range map[string]Command{
		"--json is the command line's":      {Flags: []Flag{{Name: "json"}}},
		"--fields is the command line's":    {Flags: []Flag{{Name: "fields", Value: "a"}}},
		"-q is the command line's":          {Flags: []Flag{{Name: "q", Short: true}}},
		"--limit beside a list":             {List: list, Flags: []Flag{{Name: "limit", Value: "n"}}},
		"a short option of two letters":     {Flags: []Flag{{Name: "vv", Short: true}}},
		"a list without columns":            {List: &List{Rows: "things"}},
		"a default limit with no rows name": {List: &List{Columns: list.Columns, Limit: 30}},
		"a column without a field":          {List: &List{Rows: "x", Columns: []Column{{Head: "ID"}}}},
	} {
		if errs := cmd(c); len(errs) != 1 {
			t.Errorf("%s: %v, want one problem", name, errs)
		}
	}
	for name, c := range map[string]Command{
		"--limit without a list (an operation's own)": {Flags: []Flag{{Name: "limit", Value: "n"}}},
		"a short option":          {Flags: []Flag{{Name: "v", Short: true, Field: "verbose"}}},
		"a list with a limit":     {List: &List{Rows: "things", Columns: list.Columns, Limit: 30}},
		"a list that is an array": {List: &List{Columns: list.Columns}},
	} {
		if errs := cmd(c); len(errs) != 0 {
			t.Errorf("%s: %v", name, errs)
		}
	}
}

// verbatimOut is an Out that keeps what was written verbatim.
type verbatimOut struct{ text string }

func (o *verbatimOut) Do(Hint)                                                 {}
func (o *verbatimOut) Address(a string) string                                 { return a }
func (o *verbatimOut) Heading(string)                                          {}
func (o *verbatimOut) Line(int, int, string)                                   {}
func (o *verbatimOut) Detail(int, int, string)                                 {}
func (o *verbatimOut) Fields([][2]string)                                      {}
func (o *verbatimOut) Grid([]string, [][]string)                               {}
func (o *verbatimOut) GridKeys([]string, [][]string, ...int)                   {}
func (o *verbatimOut) GridText([]string, [][]string, []int, []int)             {}
func (o *verbatimOut) GridSentence([]string, [][]string, int, ...int)          {}
func (o *verbatimOut) GridNotes([]string, [][]string, [][]string, int, ...int) {}
func (o *verbatimOut) Entries(int, [][2]string)                                {}
func (o *verbatimOut) Verbatim(text string)                                    { o.text += text }
func (o *verbatimOut) Blank()                                                  {}
func (o *verbatimOut) Hint(string)                                             {}
func (o *verbatimOut) Notice(string)                                           {}

func TestCheckWantsAnExampleThatStartsWithTheCommand(t *testing.T) {
	for name, ex := range map[string][]Example{
		"none":                    nil,
		"another command":         {{Line: "nestbox other", Doc: "List the others."}},
		"a longer command's name": {{Line: "nestbox thingsome", Doc: "List the things."}},
		"no description":          {{Line: "nestbox things"}},
		"two sentences":           {{Line: "nestbox things", Doc: "List the things. Then stop."}},
		"no full stop":            {{Line: "nestbox things", Doc: "List the things"}},
	} {
		d := New("m")
		d.Op(Op{Name: "op", Kind: Query})
		d.Command(Command{Name: "things", Op: "op", Kind: CommandQuery, Examples: ex})
		if errs := Check(d); len(errs) != 1 {
			t.Errorf("%s: %v, want one problem", name, errs)
		}
	}
	d := New("m")
	d.Command(Command{Name: "hook", Kind: CommandInternal})
	if errs := Check(d); len(errs) != 0 {
		t.Errorf("an internal command needs no example: %v", errs)
	}
}

func TestCheckWantsDetailsInWholeParagraphs(t *testing.T) {
	for details, want := range map[string]int{
		"":                            0,
		"One thing. Another.":         0,
		"One paragraph.\n\nA second.": 0,
		"No full stop":                1,
		"One paragraph.\n\n":          1,
		"A line.\nIts next line.":     1,
		" A space first.":             1,
	} {
		d := New("m")
		d.Command(Command{Name: "things", Kind: CommandQuery, Details: details,
			Examples: []Example{{Line: "nestbox things", Doc: "List the things."}}})
		if errs := Check(d); len(errs) != want {
			t.Errorf("%q: %v, want %d problems", details, errs, want)
		}
	}
}
