package main

import (
	"os"
	"strings"
	"testing"
)

// A made-up table: one package of each kind that matters, a feature whose
// sub-packages a and b never import each other, a temporary row and a
// planned package.
func madeUpTable() *packageTable {
	return &packageTable{rows: []tableRow{
		{layer: "foundation 1", kind: kindFoundation, level: 1, mayImport: "none of the module",
			pkgs: []tablePackage{{name: "base"}, {name: "future", planned: true}}},
		{layer: "foundation 2", kind: kindFoundation, level: 2, mayImport: "foundation 1",
			pkgs: []tablePackage{{name: "mid", until: "until it is merged into base"}}},
		{layer: "above", kind: kindFoundation, level: 3, mayImport: "foundation 1-2",
			until: "until it runs through the warden", pkgs: []tablePackage{{name: "top"}}},
		{layer: "features", kind: kindFeature, mayImport: "foundation, their own sub-packages",
			pkgs: []tablePackage{{name: "widget", apart: []string{"a", "b"}}, {name: "gadget"}}},
	}}
}

func TestTheTableDecidesClassification(t *testing.T) {
	tbl := madeUpTable()
	const m = "x"
	for _, c := range []struct {
		path string
		kind kind
		name string
	}{
		{m + "/internal/base", kindFoundation, "base"},
		{m + "/internal/future", kindFoundation, "future"},
		{m + "/internal/widget/a", kindFeature, "widget"},
		{m + "/internal/nothing", kindUnknown, ""},
		{m + "/internal/clock", kindUnknown, ""}, // the real table is not consulted
	} {
		u := classifyIn(tbl, m, c.path)
		if u.kind != c.kind || u.name != c.name {
			t.Errorf("%s: got %v %q, want %v %q", c.path, u.kind, u.name, c.kind, c.name)
		}
	}
}

func TestTableLevels(t *testing.T) {
	tbl := madeUpTable()
	const m = "x"
	in := func(n string) string { return m + "/internal/" + n }
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{in("mid"), in("base"), true},
		{in("base"), in("mid"), false},
		{in("top"), in("mid"), true}, // above reaches both lower levels
		{in("top"), in("base"), true},
		{in("mid"), in("top"), false},
		{in("base"), in("top"), false},
		{in("widget"), in("top"), true},
		{in("widget"), in("gadget"), false},
	} {
		if got := importProblemIn(tbl, m, c.from, c.to, false) == ""; got != c.ok {
			t.Errorf("%s -> %s: allowed %v, want %v", c.from, c.to, got, c.ok)
		}
	}
}

// Two named sub-packages of one feature never import each other; the
// feature's other sub-packages and its root keep the usual freedom.
func TestNamedSubPackagesOfAFeatureStayApart(t *testing.T) {
	tbl := madeUpTable()
	const m = "x"
	in := func(n string) string { return m + "/internal/" + n }
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{in("widget/a"), in("widget/b"), false},
		{in("widget/b"), in("widget/a"), false},
		{in("widget/a"), in("widget/c"), true},
		{in("widget/c"), in("widget/b"), true},
		{in("widget"), in("widget/a"), true},
		{in("widget/a"), in("widget/a"), true},
		{in("widget/a/deep"), in("widget/b/deeper/still"), false},
		{in("widget/a/deep"), in("widget/a"), true},
		{in("gadget/a"), in("gadget/b"), true}, // only widget names the pair
	} {
		if got := importProblemIn(tbl, m, c.from, c.to, false) == ""; got != c.ok {
			t.Errorf("%s -> %s: allowed %v, want %v", c.from, c.to, got, c.ok)
		}
	}
	if p := importProblemIn(tbl, m, in("widget/a"), in("widget/b"), false); !strings.Contains(p, "never import each other") {
		t.Errorf("the problem %q does not say the sub-packages stay apart", p)
	}
}

func TestStaleAndPlannedRows(t *testing.T) {
	tbl := madeUpTable()
	const m = "x"
	all := []string{m + "/internal/base", m + "/internal/mid", m + "/internal/top", m + "/internal/gadget/sub", m + "/internal/widget/a", m + "/internal/widget/b"}
	if p := tableProblems(tbl, m, all); len(p) != 0 {
		t.Errorf("a table that matches the tree has problems: %q", p)
	}
	// a listed package that is neither planned nor there
	p := tableProblems(tbl, m, all[:2])
	for _, name := range []string{"top", "widget", "gadget"} {
		if !hasProblem(p, name, "not there") {
			t.Errorf("no stale-row problem for %s: %q", name, p)
		}
	}
	if hasProblem(p, "future", "") {
		t.Errorf("a planned package that is missing is allowed: %q", p)
	}
	// a part that stays apart and is there no more: the mark is stale
	p = tableProblems(tbl, m, all[:5])
	if !hasProblem(p, "b, a part of widget") || len(p) != 1 {
		t.Errorf("want one problem about b, kept apart and not there: %q", p)
	}
	// a planned package that exists: the mark is taken off
	p = tableProblems(tbl, m, append([]string{m + "/internal/future"}, all...))
	if !hasProblem(p, "future", "planned") || len(p) != 1 {
		t.Errorf("want one problem about future being planned yet there: %q", p)
	}
}

func hasProblem(problems []string, parts ...string) bool {
	for _, p := range problems {
		ok := true
		for _, s := range parts {
			ok = ok && strings.Contains(p, s)
		}
		if ok {
			return true
		}
	}
	return false
}

func TestTheStepFindsStaleRowsInAWholeTree(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"go/go.mod":                  fixtureGoMod,
		"go/main.go":                 "package main\n\nimport _ \"nestbox/internal/app\"\n\nfunc main() {}\n",
		"go/internal/app/app.go":     "package app\n",
		"go/internal/clock/clock.go": "package clock\n",
	}
	e := fixture(t, files)
	var r report
	stepImports(e, &r)
	wantNoFailures(t, &r) // the fixtures of the other tests hold few packages

	e = fixture(t, files)
	e.partial = false
	r = report{}
	stepImports(e, &r)
	wantFailure(t, &r, "folders", "not there")
	wantNoFailureAbout(t, &r, "clock is")
	wantNoFailureAbout(t, &r, "summaries") // planned and missing
}

func wantNoFailureAbout(t *testing.T, r *report, part string) {
	t.Helper()
	for _, f := range r.failures {
		if strings.Contains(f, part) {
			t.Errorf("unexpected failure about %s: %q", part, f)
		}
	}
}

func TestRowsAreRenderedForTheReadme(t *testing.T) {
	rows := tableRows(madeUpTable())
	want := [][]string{
		{"foundation 1", "`base`, `future`", "none of the module", "`future`: planned"},
		{"foundation 2", "`mid`", "foundation 1", "`mid`: until it is merged into base"},
		{"above", "`top`", "foundation 1-2", "until it runs through the warden"},
		{"features", "`widget`, `gadget`", "foundation, their own sub-packages", "`a` and `b` of `widget` never import each other"},
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %q", len(rows), len(want), rows)
	}
	for i := range want {
		for j := range want[i] {
			if rows[i][j] != want[i][j] {
				t.Errorf("row %d column %d: got %q, want %q", i, j, rows[i][j], want[i][j])
			}
		}
	}
}

func TestCompareTablesBothWays(t *testing.T) {
	code := tableRows(madeUpTable())
	if p := compareRows(code, code); len(p) != 0 {
		t.Errorf("equal tables differ: %q", p)
	}
	// the README lacks a row of the code, holds one the code lacks, and has a changed cell
	readme := [][]string{code[0], {"foundation 2", "`mid`, `extra`", code[1][2], code[1][3]}, {"ghost", "`g`", "x", ""}, code[2]}
	p := compareRows(code, readme)
	if p := compareRows(code, append([][]string{{code[0][0], "`other`", "", ""}}, code...)); !hasProblem(p, "stands twice") {
		t.Errorf("a second row of a layer passed: %q", p)
	}
	for _, parts := range [][]string{{"features", "missing from the README"}, {"ghost", "not in the code"}, {"foundation 2", "differs"}} {
		if !hasProblem(p, parts...) {
			t.Errorf("no problem with %q: %q", parts, p)
		}
	}
}

func TestParseReadmeTable(t *testing.T) {
	text := "text\n\n" + tableStart + "\n| Layer | Packages | May import | Until or planned |\n| --- | --- | --- | --- |\n| a | `x`, `y` | none | |\n| b | `z` | a | `z`: planned |\n" + tableEnd + "\nmore\n"
	rows, err := parseReadmeTable(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0][1] != "`x`, `y`" || rows[0][3] != "" || rows[1][3] != "`z`: planned" {
		t.Errorf("rows %q", rows)
	}
	if _, err := parseReadmeTable("no markers"); err == nil {
		t.Error("a README without the table passed")
	}
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsTheTableOfTheCode(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseReadmeTable(string(b))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRows(tableRows(defaultTable), readme) {
		t.Error(p)
	}
}

func TestTheDefaultTable(t *testing.T) {
	// the extension row stays above foundation 5, and who may import it as before
	const m = "nestbox"
	in := func(n string) string { return m + "/internal/" + n }
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{in("folders"), in("extension"), true},
		{in("core"), in("extension"), true},
		{in("app"), in("extension"), true},
		{in("events"), in("extension"), false},
		{in("store"), in("extension"), false},
		{in("cli"), in("extension"), true}, // any foundation package, as before
		{in("keeper"), in("extension"), true},
		{in("logx"), in("extension"), false},
		{in("extension"), in("store"), true},
		{in("extension"), in("fsx"), true},
	} {
		if got := importProblem(m, c.from, c.to, false) == ""; got != c.ok {
			t.Errorf("%s -> %s: allowed %v, want %v", c.from, c.to, got, c.ok)
		}
	}
}
