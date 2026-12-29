package main

import (
	"os"
	"slices"
	"testing"
)

// extensionTree is a small program: the extensions' files with their owners, and one
// package that goes to them in each way.
func extensionTree(reader, body string) map[string]string {
	return map[string]string{
		"go/go.mod": fixtureGoMod,
		"go/internal/layout/layout.go": `package layout

type Layout struct{ Home string }

func (l Layout) Extensions() string { return l.Home + "/extensions" }
func (l Layout) Logs() string       { return l.Home + "/logs" }
`,
		"go/internal/manifest/manifest.go": `package manifest

const File = "nestbox-extension.json"

type Manifest struct{ Load string }

func Load(dir string) *Manifest       { return nil }
func Parse(text []byte) *Manifest     { return nil }
`,
		"go/internal/extension/extension.go": `package extension

import "nestbox/internal/layout"

type Installed struct {
	Name string
	lay  layout.Layout
}

func (x *Installed) State() string { return x.lay.Extensions() }

type Steps struct{ Lay layout.Layout }

type Handing struct{}

func (Handing) Do(lay layout.Layout) {}

func Open(lay layout.Layout, name string) *Installed { return nil }
func Address(name string) string                     { return name }
`,
		"go/internal/" + reader + "/reader.go": "package " + reader + `

import (
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

var (
	_ extension.Installed
	_ layout.Layout
	_ manifest.Manifest
)

func read() {
	` + body + `
}
`,
	}
}

func TestAPackageThatGoesToTheExtensionsFilesItselfIsSeenByWhatItUses(t *testing.T) {
	for name, c := range map[string]struct {
		reader, body string
		want         []string // of the one failure; none: none
	}{
		"an extension opened":        {"online", `extension.Open(layout.Layout{}, "x")`, []string{"internal/online goes to the extensions' files itself (extension.Open)", "reader.go:16:"}},
		"a function taken as value":  {"online", `open := extension.Open; _ = open`, []string{"(extension.Open)"}},
		"a method with the layout":   {"online", `extension.Handing{}.Do(layout.Layout{})`, []string{"(extension.Do)"}},
		"a struct with the layout":   {"online", `_ = extension.Steps{}`, []string{"(extension.Steps)"}},
		"their folder":               {"online", `_ = layout.Layout{}.Extensions()`, []string{"(Layout.Extensions)"}},
		"a manifest loaded":          {"online", `manifest.Load("x")`, []string{"(manifest.Load)"}},
		"the manifest's file":        {"online", `_ = manifest.File`, []string{"(manifest.File)"}},
		"the record's file":          {"online", `_ = "extensions/x/record.json"`, []string{"(record.json)"}},
		"the manifest's file, named": {"online", `_ = "x/nestbox-extension.json"`, []string{"(nestbox-extension.json)"}},
		"more than its row":          {"cli", `extension.Open(layout.Layout{}, "x")`, []string{"internal/cli goes to the extensions' files itself (extension.Open)"}},
		"what is known of one":       {"online", `var x *extension.Installed; _ = x.State(); _ = extension.Address("x")`, nil},
		"another place, a text read": {"online", `_ = layout.Layout{}.Logs(); _ = manifest.Parse(nil).Load`, nil},
		"their module":               {"extensions", `extension.Open(layout.Layout{}, "x")`, nil},
		"the test support":           {"coretest", `extension.Open(layout.Layout{}, "x")`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := fixture(t, extensionTree(c.reader, c.body))
			e.partial = true
			tm, err := loadTyped(e)
			if err != nil {
				t.Fatal(err)
			}
			problems, _ := checkExtReaders(e, tm)
			if len(c.want) == 0 && len(problems) == 0 {
				return
			}
			if len(problems) != 1 || !hasProblem(problems, c.want...) {
				t.Fatalf("%q, want one with %q", problems, c.want)
			}
		})
	}
}

func TestTheTableOfWhoReadsTheExtensionsHasNothingThatIsNotUsed(t *testing.T) {
	table := []extReader{{"mcp", []string{"extension.List", "extension.Open"}, "why"}, {"gone", []string{"extension.Open"}, "why"}}
	found := map[string]map[string]string{"mcp": {"extension.Open": "a.go:1:1"}}
	p := extReaderProblems(table, found, true)
	if len(p) != 2 || !hasProblem(p, "internal/mcp uses extension.List no more") || !hasProblem(p, "internal/gone uses extension.Open no more") {
		t.Errorf("%q", p)
	}
	if p := extReaderProblems(table, found, false); len(p) != 0 {
		t.Errorf("a part of the tree: %q", p)
	}
	if p := extReaderProblems(append(table, table[0]), found, false); len(p) != 1 || !hasProblem(p, "stands twice") {
		t.Errorf("a package listed twice: %q", p)
	}
}

// The table in the code and the one in the README are the same table.
func TestReadmeHoldsWhoReadsTheExtensions(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), extReadersStart, extReadersEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("package that goes to the extensions' files", extReaderRows(defaultExtReaders), readme) {
		t.Error(p)
	}
	for _, row := range defaultExtReaders {
		if !slices.IsSorted(row.uses) {
			t.Errorf("the uses of %s are not sorted: %q", row.pkg, row.uses)
		}
	}
}
