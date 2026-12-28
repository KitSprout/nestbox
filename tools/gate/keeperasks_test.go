package main

import (
	"os"
	"slices"
	"testing"
)

// keeperTree is a small program: the messages, the core with its ways to the keeper, and
// one package that asks in each way.
func keeperTree(asker, source string) map[string]string {
	return map[string]string{
		"go/go.mod": fixtureGoMod,
		"go/internal/ipc/ipc.go": `package ipc

type Service struct{ Kind, Name string }

type Message struct {
	Type string
	Service
}

const (
	TypeStop    = "stop"
	TypeHealth  = "health"
	TypeOutput  = "output"
	TypeHello   = "hello"
)

func Send(Message) {}

func Known(string) bool { return false }
`,
		"go/internal/core/facts/facts.go": `package facts

import "nestbox/internal/ipc"

type Facts struct{}

func (f *Facts) Service(ipc.Service) bool { return false }
func (f *Facts) Online(ipc.Service) bool  { return false }

type Table struct{ Facts }
`,
		"go/internal/core/core.go": `package core

import "nestbox/internal/ipc"

type Services struct{}

func (Services) Keeper(ipc.Message)     {}
func (Services) StartFirst(ipc.Service) {}
func (Services) Hold(ipc.Service)       {}

func OnKeeper(func(ipc.Message)) {}
`,
		"go/internal/" + asker + "/asker.go": source,
	}
}

func TestAPackageThatAsksTheKeeperItselfIsSeenByWhatItCalls(t *testing.T) {
	for name, c := range map[string]struct {
		asker, body string
		want        []string // of the one failure; none: none
	}{
		"a stop":                       {"online", `core.Services{}.Keeper(ipc.Message{Type: ipc.TypeStop})`, []string{"internal/online asks the keeper itself (stop)", "asker.go:10:"}},
		"a stop by a variable":         {"online", `m := ipc.Message{}; m.Type = ipc.TypeStop; core.Services{}.Keeper(m)`, []string{"internal/online asks the keeper itself (stop)"}},
		"the process, by the facts":    {"login", `(&facts.Table{}).Service(ipc.Service{})`, []string{"internal/login asks the keeper itself (service facts)"}},
		"a method taken as a value":    {"login", `ask := new(facts.Facts).Service; ask(ipc.Service{})`, []string{"internal/login asks the keeper itself (service facts)"}},
		"its messages":                 {"online", `core.OnKeeper(nil)`, []string{"internal/online asks the keeper itself (its messages)"}},
		"the first service":            {"online", `core.Services{}.StartFirst(ipc.Service{})`, []string{"internal/online asks the keeper itself (first service)"}},
		"more than its row":            {"extensions", `core.Services{}.Keeper(ipc.Message{Type: ipc.TypeHealth})`, []string{"internal/extensions asks the keeper itself (health)"}},
		"a type in a text":             {"extensions", `core.Services{}.Keeper(ipc.Message{Type: "st" + "op"})`, []string{"one of ipc's constants"}},
		"a type given later":           {"extensions", `m := ipc.Message{}; m.Type = "st" + "op"; core.Services{}.Keeper(m)`, []string{"one of ipc's constants"}},
		"a type that is found out":     {"extensions", `for _, s := range []string{ipc.TypeStop} { core.Services{}.Keeper(ipc.Message{Type: s}) }`, []string{"one of ipc's constants"}},
		"fields without their names":   {"extensions", `core.Services{}.Keeper(ipc.Message{ipc.TypeStop, ipc.Service{}})`, []string{"one of ipc's constants"}},
		"what its row has":             {"extensions", `core.Services{}.Keeper(ipc.Message{Type: ipc.TypeStop}); new(facts.Facts).Service(ipc.Service{})`, nil},
		"an answer, a hold, a verdict": {"online", `ipc.Send(ipc.Message{Type: ipc.TypeOutput}); core.Services{}.Hold(ipc.Service{}); new(facts.Facts).Online(ipc.Service{})`, nil},
		"the keeper":                   {"keeper", `ipc.Send(ipc.Message{Type: ipc.TypeStop})`, nil},
		"the test support":             {"coretest", `ipc.Send(ipc.Message{Type: ipc.TypeStop})`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := c.asker
			e := fixture(t, keeperTree(c.asker, "package "+pkg+`

import (
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

func ask() {
	`+c.body+`
}

var _, _, _ = core.OnKeeper, facts.Table{}, ipc.TypeHello
`))
			// The line that keeps the imports in use asks for the keeper's messages too.
			tm, err := loadTyped(e)
			if err != nil {
				t.Fatal(err)
			}
			problems, _ := checkKeeperAsks(e, tm)
			if name != "its messages" {
				problems = slices.DeleteFunc(problems, func(p string) bool { return hasProblem([]string{p}, "(its messages)") })
			}
			if c.want == nil && len(problems) != 0 || c.want != nil && (len(problems) != 1 || !hasProblem(problems, c.want...)) {
				t.Errorf("problems %q, want one with %q", problems, c.want)
			}
		})
	}
}

func TestAMessageTypeThatNoListHasFails(t *testing.T) {
	files := keeperTree("online", "package online\n")
	files["go/internal/ipc/more.go"] = "package ipc\n\nconst TypePause = \"pause\"\n\nconst TypesKept = 4\n"
	e := fixture(t, files)
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := checkKeeperAsks(e, tm); len(p) != 1 || !hasProblem(p, "ipc.TypePause", "neither list") {
		t.Errorf("problems %q", p)
	}
}

func TestKeeperAskProblems(t *testing.T) {
	table := []keeperAsk{{"extensions", []string{"start", "stop"}, "its own"}, {"resources", []string{"log_debug"}, "its log"}}
	found := map[string]map[string]string{"extensions": {"start": "a.go:1:1", "stop": "a.go:2:1"}, "resources": {"log_debug": "b.go:1:1"}}
	if p := keeperAskProblems(table, found, true); len(p) != 0 {
		t.Errorf("a table that matches the program has problems: %q", p)
	}
	delete(found["extensions"], "stop")
	delete(found, "resources")
	p := keeperAskProblems(table, found, true)
	if len(p) != 2 || !hasProblem(p, "internal/extensions", `"stop" no more`) || !hasProblem(p, "internal/resources", `"log_debug" no more`) {
		t.Errorf("want one problem for each ask that is gone: %q", p)
	}
	if p := keeperAskProblems(table, found, false); len(p) != 0 {
		t.Errorf("a tree that holds only some packages lacks asks: %q", p)
	}
	if p := keeperAskProblems(append(table, table[0]), found, false); len(p) != 1 || !hasProblem(p, "stands twice") {
		t.Errorf("a package listed twice: %q", p)
	}
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsWhoAsksTheKeeper(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), keeperAsksStart, keeperAsksEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("package that asks the keeper", keeperAskRows(defaultKeeperAsks), readme) {
		t.Error(p)
	}
	for _, row := range defaultKeeperAsks {
		if !slices.IsSorted(row.asks) {
			t.Errorf("the asks of %s are not sorted: %q", row.pkg, row.asks)
		}
	}
}
