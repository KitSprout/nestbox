package main

import (
	"os"
	"slices"
	"testing"
)

func TestContributorProblems(t *testing.T) {
	table := []contributor{{"StatusPart", "status part", "fields"}, {"SpecPart", "spec part", "options"}}
	if p := contributorProblems(table, []string{"SpecPart", "StatusPart"}, true); len(p) != 0 {
		t.Errorf("a table that matches the core has problems: %q", p)
	}
	p := contributorProblems(table, []string{"SpecPart", "UsagePart"}, true)
	if len(p) != 2 || !hasProblem(p, "core.StatusPart", "take its line out") || !hasProblem(p, "core.UsagePart", "no contributor of the table") {
		t.Errorf("want one problem about each side: %q", p)
	}
	if p := contributorProblems(table, nil, false); len(p) != 0 {
		t.Errorf("a tree that holds only some packages lacks contributors: %q", p)
	}
	if p := contributorProblems(append(table, table[0]), []string{"SpecPart", "StatusPart"}, true); len(p) != 1 || !hasProblem(p, "stands twice") {
		t.Errorf("a contributor listed twice: %q", p)
	}
}

// A planted function of the core that returns its Part fails the step; one of
// another package, one that is not exported and a method are none.
func TestDefinitionsStepFindsAContributorOfNoKind(t *testing.T) {
	e := fixture(t, withStubs(map[string]string{
		"go/internal/folders/folders.go": cleanModule,
		"go/internal/core/parts.go": `package core

type Part struct{}

func StatusPart(fn func()) Part { return Part{} }

func UsagePart(fn func()) Part { return Part{} }

func NamedPart(name string) (string, *Part) { return "", nil }

func own() Part { return Part{} }

func (w *Warden) Mine() Part { return own() }

func Take(p Part) {}
`,
		"go/internal/core/statusdoc/statusdoc.go": "package statusdoc\n\ntype Part struct{}\n\nfunc Other() Part { return Part{} }\n",
	}))
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, n := checkContributors(e, tm); n != 3 {
		t.Errorf("%d contributors, want 3", n)
	}
	var r report
	stepDefinitions(e, &r)
	wantFailure(t, &r, "core.UsagePart returns a Part")
	wantFailure(t, &r, "core.NamedPart returns a Part")
	if len(r.failures) != 2 {
		t.Errorf("failures: %q", r.failures)
	}
	// In a whole tree every row has its function.
	e.partial = false
	r = report{}
	stepDefinitions(e, &r)
	wantFailure(t, &r, "core.SpecPart is in the table", "take its line out")
	wantNoFailureAbout(t, &r, "core.StatusPart")
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsTheContributorsOfTheCode(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), contributorsStart, contributorsEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("contributor", contributorRows(defaultContributors), readme) {
		t.Error(p)
	}
	if slices.ContainsFunc(readme, func(row []string) bool { return len(row) != 3 }) {
		t.Errorf("rows of another width: %q", readme)
	}
}
