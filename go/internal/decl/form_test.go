package decl

import (
	"slices"
	"strings"
	"testing"
	"time"
)

type shelf struct {
	Shelves []plank `json:"shelves" as:"rows" doc:"the shelves"`
	Text    string  `json:"text" doc:"-"`
}

type plank struct {
	Name   string     `json:"name" doc:"its name"`
	Until  string     `json:"until" doc:"the end" is:"time or empty"`
	Seen   time.Time  `json:"seen,omitzero" doc:"when"`
	Note   string     `json:"note,omitempty" doc:"a note"`
	Bad    bool       `json:"bad,omitempty" doc:"whether"`
	Books  []string   `json:"books,omitempty" doc:"books"`
	Loans  *[]loan    `json:"loans" doc:"loans"`
	Expiry *time.Time `json:"expiry" doc:"when" unread:"unknown"`
}

type loan struct {
	By string `json:"by" doc:"who"`
}

func kinds(t *testing.T, c Command) map[string]string {
	t.Helper()
	f, err := c.Form()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	var walk func(string, []FormField)
	walk = func(before string, fields []FormField) {
		for _, x := range fields {
			out[before+x.Name] = x.Kind
			if x.Verbose {
				out[before+x.Name] += "; verbose"
			}
			walk(before+x.Name+".", x.Fields)
		}
	}
	walk("", f.Fields)
	return out
}

func TestAFormSaysWhatEachFieldIsAndWhenItComes(t *testing.T) {
	c := Command{Name: "shelves", JSON: shelf{}, Schema: 2, Verbose: []string{"rows.loans"}}
	want := map[string]string{"schema": "number", "host": "text", "rows": "list", "rows.name": "text", "rows.until": "time or null",
		"rows.seen": "time or null", "rows.note": "text or null", "rows.bad": "true or false", "rows.books": "list of text",
		"rows.loans": "list or null; verbose", "rows.loans.by": "text; verbose", "rows.expiry": "time or null", "rows.not_read": "list of text", "not_read": "list of text"}
	if got := kinds(t, c); len(got) != len(want) {
		t.Errorf("%v\nwant\n%v", got, want)
	} else {
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s is %q, want %q", k, got[k], v)
			}
		}
	}
	// The first form is the reply as it is, a member left out included.
	c.Schema, c.Verbose = 0, nil
	if got := kinds(t, c); got["shelves.note"] != "text, may be absent" || got["shelves.until"] != "time or empty" || got["host"] != "" {
		t.Errorf("%v", got)
	}
}

func TestAFieldGivenWithVerboseThatIsNotInTheFormIsAnError(t *testing.T) {
	c := Command{Name: "shelves", JSON: shelf{}, Schema: 2, Verbose: []string{"rows.lamps"}}
	if _, err := c.Form(); err == nil || !strings.Contains(err.Error(), `"rows.lamps"`) {
		t.Errorf("%v", err)
	}
	d := New("m")
	c.Examples = []Example{{Line: "nestbox shelves", Doc: "List them."}}
	d.Command(c)
	if errs := Check(d); len(errs) != 1 {
		t.Errorf("%v", errs)
	}
}

func TestTheNamesOfFieldsAreThoseOfARowThenTheAnswers(t *testing.T) {
	f, err := Command{Name: "shelves", JSON: shelf{}, Schema: 2}.Form()
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Names(); !slices.Equal(got, []string{"name", "until", "seen", "note", "bad", "books", "loans", "loans.by", "expiry", "not_read", "schema", "host", "not_read"}) {
		t.Errorf("%v", got)
	}
}
