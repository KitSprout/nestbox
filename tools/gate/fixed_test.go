package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// markedModule marks one value of each kind and uses it.
const markedModule = `package waits

import "time"

// stopGrace is how long a service has to end.
//
//nestbox:fixed stop_grace
const stopGrace = 90 * time.Second

const (
	// rows is how many rows a list has.
	//
	//nestbox:fixed list_rows
	rows = 25 << 1
	name = "x"
)

// backoff are the waits between tries.
//
//nestbox:fixed retry_backoff
var backoff = []time.Duration{0, 30 * time.Second, time.Minute}

type size struct{ Window, Compact int }

var small = size{200, 100}

// sizes are the models' windows.
//
//nestbox:fixed model_sizes
var sizes = map[string]size{"a": small, "b": {Window: rows, Compact: 1}}

// So many ends in this time count.
//
//nestbox:fixed crash_limit
const (
	crashes = 3
	window  = time.Hour
)

// nestbox: a sentence may begin with the name. The steps of a block may be left
// out.
//
//nestbox:fixed steps
const (
	first = iota
	_
	third
)

func Use() []any { return []any{stopGrace, rows, backoff, sizes, crashes, window, first, third} }
`

func TestMarkedFixedValuesPassAndAreListed(t *testing.T) {
	e := fixture(t, map[string]string{"go/go.mod": fixtureGoMod, "go/internal/waits/waits.go": markedModule})
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	problems, counts := checkDefinitions(e, tm)
	if len(problems) > 0 {
		t.Errorf("problems:\n  %s", strings.Join(problems, "\n  "))
	}
	if !strings.Contains(counts, "6 fixed values") {
		t.Errorf("counts %q", counts)
	}
	var out bytes.Buffer
	if err := printFixed(e, &out); err != nil {
		t.Fatal(err)
	}
	const at = "\tgo/internal/waits/waits.go:"
	want := "crash_limit\tcrashes 3, window 1h0m0s" + at + "36:2\n" +
		"list_rows\t50" + at + "14:2\n" +
		"model_sizes\t[\"a\": [200, 100], \"b\": [Window: 50, Compact: 1]]" + at + "30:5\n" +
		"retry_backoff\t[0s, 30s, 1m0s]" + at + "21:5\n" +
		"steps\tfirst 0, third 2" + at + "45:2\n" +
		"stop_grace\t1m30s" + at + "8:7\n"
	if out.String() != want {
		t.Errorf("listed\n%s\nwant\n%s", out.String(), want)
	}
}

func TestFixedValuesWithAFaultFail(t *testing.T) {
	e := fixture(t, map[string]string{
		"go/go.mod":                  fixtureGoMod,
		"go/internal/waits/waits.go": markedModule,
		"go/internal/other/other.go": `package other

import "time"

const StopGrace = 90 * time.Second // its first letter makes no other name

var Backoff = []time.Duration{0, 30 * time.Second, 60 * time.Second}

var sizes = map[string]int{"a": 1} // another value

// Nothing at all.
//
//nestbox:fixed nothing
const _ = 1

const (
	rows   = 51   // another value
	window = 3600 // another type
)

// The same name again.
//
//nestbox:fixed list_rows
const again = 50

//nestbox:fixed no_comment
const bare = 1

// A name that is not well formed.
//
//nestbox:fixed Bad-Name
const bad = 2

// Used by a test alone.
//
//nestbox:fixed only_tested
const tested = 3

// Two constants, one mark.
//
//nestbox:fixed two_at_once
const one, two = 4, 5

// Two marks.
//
//nestbox:fixed first_name
//nestbox:fixed second_name
const marks = 6

// A value made when the program starts.
//
//nestbox:fixed made_later
var made = time.Now()

// nestbox:fixed with_a_space
const spaced = 7

//nestbox:fixes misspelled
const typo = 8

func Use() []any {
	//nestbox:fixed inside
	const inside = 9
	return []any{StopGrace, Backoff, sizes, rows, window, again, bare, bad, one, two, marks, made, spaced, typo, inside}
}
`,
		"go/internal/other/other_test.go": "package other\n\nvar _ = tested\n",
	})
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	problems, _ := checkDefinitions(e, tm)
	for _, want := range [][]string{
		{"other.go:5:7", "StopGrace has the name and the value", `"stop_grace"`, "waits.go:8:7", "a mark of its own"},
		{"other.go:7:5", "Backoff has the name and the value", `"retry_backoff"`},
		{`"nothing" marks no value`},
		{`fixed value "list_rows" is declared again`},
		{`"no_comment" has no comment that says what it is`},
		{`"Bad-Name" is not a lowercase name`},
		{`"only_tested": tested is used nowhere outside the tests`},
		{"other.go:42:7", "stands for one name at one constant"},
		{"other.go:48:7", "stands for one name at one constant"},
		{`"made_later": the value of made is not one that can be read here`},
		{"// nestbox:fixed with_a_space", "marks nothing"},
		{"//nestbox:fixes misspelled", "marks nothing"},
		{"//nestbox:fixed inside", "marks nothing"},
	} {
		wantProblem(t, problems, want...)
	}
	if len(problems) != 13 {
		t.Errorf("%d problems, want 13:\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
}

func TestAFixedValueStandsTwiceOnlyByTheTable(t *testing.T) {
	const client = `package %

import "time"

// stall is how long nothing may arrive.
const stall = time.Minute

func Use() any { return stall }
`
	e := fixture(t, map[string]string{
		"go/go.mod": fixtureGoMod,
		"go/internal/releases/releases.go": strings.Replace(strings.Replace(client, "%", "releases", 1),
			"arrive.\n", "arrive.\n//\n//nestbox:fixed stall\n", 1),
		"go/internal/download/download.go": strings.Replace(client, "%", "download", 1),
	})
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		table []twice
		want  string
	}{
		"listed":     {[]twice{{"stall", "download", "why"}}, ""},
		"not listed": {nil, `stall has the name and the value of the fixed value "stall"`},
		"stale":      {[]twice{{"stall", "download", "why"}, {"stall", "folders", "why"}}, `"stall" stands no second time in folders`},
	} {
		s := scanDefinitions(e, tm)
		s.judgeFixed(c.table, true)
		problems := sortedKeys(s.problems)
		if c.want == "" && len(problems) > 0 || c.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], c.want)) {
			t.Errorf("%s: problems %q, want %q", name, problems, c.want)
		}
	}
}

func TestTheREADMEHoldsTheTableOfWhatStandsTwice(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := parseMarkedTable(string(b), twiceStart, twiceEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range compareRowsOf("fixed value", twiceRows(defaultTwice), readme) {
		t.Error(p)
	}
}
