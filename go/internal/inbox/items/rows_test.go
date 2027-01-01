package items_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	. "nestbox/internal/inbox/items"
)

func written(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func rowsOf(t *testing.T, text string, o Offer) []decl.ListRow {
	t.Helper()
	return Read("", []any{written(t, text)}, hosts).Items[0].Rows(o)
}

// Each row stands only with the ways that take its field, and shows what the item has.
func TestAnItemsRowsAreThoseThatItsWayTakes(t *testing.T) {
	o := Offer{Senders: []decl.ListChoice{{Value: "docs", Label: "docs"}}, Sessions: []decl.ListChoice{{Value: "git/3", Label: "git/3  The release"}}, New: NewSessions([]string{"git", "docs"}, "")}
	const first = "From=Anyone|Sent to=Me or a group|Kind=Messages and replies|Label=Any|"
	for item, want := range map[string]string{
		`{}`:                  first + "Message delivery=Manual",
		`{"way":"manual"}`:    first + "Message delivery=Manual",
		`{"way":"next_turn"}`: first + "Message delivery=Next turn|Session=The one it is for|Content=The message",
		`{"way":"automatic"}`: first + "Message delivery=Automatic|Session=The one it is for|Content=The message",
		`{"way":"ask_first"}`: first + "Message delivery=Ask first|Session=The one it is for",
		`{"way":"scheduled","timing":{"every":"30m"},"session":"git/3","content":"one_line"}`: first + "Message delivery=Scheduled|Delivery timing=Every 30 minutes|Session=git/3  The release|Content=One line",
		`{"way":"automatic","session":"studio/git/new"}`:                                      first + "Message delivery=Automatic|Session=A new session in git|Content=The message",
		`{"way":"automatic","session":"new"}`:                                                 first + "Message delivery=Automatic|Session=A new session in the message's folder|Content=The message",
		`{"way":"scheduled","timing":{"every":"60m"}}`:                                        first + "Message delivery=Scheduled|Delivery timing=Every hour|Session=The one it is for|Content=The message",
		`{"way":"scheduled","timing":{"at":["18:00","09:00"]}}`:                               first + "Message delivery=Scheduled|Delivery timing=Every day at 09:00 and 18:00|Session=The one it is for|Content=The message",
		`{"way":"scheduled","timing":{"at":"09:00","days":["mon"]}}`:                          first + "Message delivery=Scheduled|Delivery timing=Every Monday at 09:00|Session=The one it is for|Content=The message",
		`{"way":"scheduled","timing":{"every":"6h"}}`:                                         first + "Message delivery=Scheduled|Delivery timing=Every 6 hours|Session=The one it is for|Content=The message",
		`{"from":["docs","person:kim"],"to":"me","kind":"reply","label":["a","b"]}`:           "From=docs, person:kim|Sent to=Only me|Kind=Replies|Label=a, b|Message delivery=Manual",
		`{"to":["me","group:front end"],"kind":["message"]}`:                                  "From=Anyone|Sent to=Me and the group \"front end\"|Kind=Messages|Label=Any|Message delivery=Manual",
		`{"to":"group:front end"}`:                                                            "From=Anyone|Sent to=The group front end|Kind=Messages and replies|Label=Any|Message delivery=Manual",
		// Of what this version does not know the session alone can be changed.
		`{"way":"run","session":"git/3"}`:         "Session=git/3  The release",
		`{"way":"automatic","later":1}`:           "Session=The one it is for",
		`{"kind":"webhook","way":"next_turn"}`:    "Session=The one it is for",
		`{"way":"next_turn","session":"git/new"}`: "Session=git/new",
	} {
		var got []string
		for _, r := range rowsOf(t, item, o) {
			got = append(got, r.Label+"="+r.Value)
			for _, c := range r.Chosen { // what counts is among the choices, so that it can be kept
				if !slices.ContainsFunc(r.Choices, func(x decl.ListChoice) bool { return x.Value == c }) {
					t.Errorf("%s: %s has no choice %q", item, r.Label, c)
				}
			}
		}
		if s := strings.Join(got, "|"); s != want {
			t.Errorf("%s:\n%s\nwant\n%s", item, s, want)
		}
	}
}

// A way that acts without the user says what it spends where it is chosen.
func TestAWayThatActsAloneSaysWhatItSpends(t *testing.T) {
	r := Read("", []any{map[string]any{}}, nil).Items[0].WayRow()
	for i, c := range r.Choices {
		if spends := strings.Contains(c.About, "usage"); spends != Ways[i].Alone || c.Label != Ways[i].Label {
			t.Errorf("%s: %q", c.Label, c.About)
		}
	}
}

func TestAFieldIsSetAndTheOthersStay(t *testing.T) {
	const all = `{"from":["docs","studio/git/3"],"to":"me","kind":"reply","label":"x","way":"scheduled","timing":{"at":"18:00","days":["mon"]},"content":"one_line","session":"git/3"}`
	for name, c := range map[string]struct {
		item, field string
		values      []string
		want        string // what differs, by field; "-" is gone
	}{
		"anyone":                {all, "from", nil, `{"from":"-"}`},
		"one of two":            {all, "from", []string{"docs"}, `{"from":"docs"}`},
		"as it is written":      {all, "from", []string{"person:kim", "git/3"}, `{"from":["studio/git/3","person:kim"]}`},
		"both kinds":            {all, "kind", []string{"message", "reply"}, `{"kind":"-"}`},
		"no kind":               {all, "kind", nil, `{"kind":"-"}`},
		"a kind":                {all, "kind", []string{"message"}, `{"kind":"message"}`},
		"labels":                {all, "label", []string{" y , x,,y"}, `{"label":["x","y"]}`},
		"any label":             {all, "label", []string{""}, `{"label":"-"}`},
		"me or a group":         {all, "to", []string{"any"}, `{"to":"-"}`},
		"a group":               {all, "to", []string{"group", " front end "}, `{"to":"group:front end"}`},
		"manual":                {all, "way", []string{"manual"}, `{"way":"manual","timing":"-","content":"-"}`},
		"automatic":             {all, "way", []string{"automatic"}, `{"way":"automatic","timing":"-"}`},
		"ask first":             {all, "way", []string{"ask_first"}, `{"way":"ask_first","timing":"-","content":"-"}`},
		"scheduled again":       {all, "way", []string{"scheduled"}, `{}`},
		"scheduled":             {`{"way":"automatic"}`, "way", []string{"scheduled"}, `{"way":"scheduled","timing":{"every":"30m"}}`},
		"every hour":            {all, "timing", []string{"1h0m0s"}, `{"timing":{"every":"1h"}}`},
		"every 15 minutes":      {all, "timing", []string{"15m0s"}, `{"timing":{"every":"15m"}}`},
		"a time":                {all, "timing", []string{"at", "9:00"}, `{"timing":{"at":"09:00"}}`},
		"times":                 {all, "timing", []string{"at", "18:00, 09:00,18:00"}, `{"timing":{"at":["18:00","09:00"]}}`},
		"the timing it has":     {all, "timing", []string{"as it is"}, `{}`},
		"whichever session":     {all, "session", []string{"any"}, `{"session":"-"}`},
		"a session":             {all, "session", []string{"git/1"}, `{"session":"git/1"}`},
		"a session, typed":      {all, "session", []string{"other", " git/1"}, `{"session":"git/1"}`},
		"a new session":         {all, "session", []string{"git/new"}, `{"session":"git/new"}`},
		"a way that opens none": {`{"way":"automatic","session":"git/new"}`, "way", []string{"next_turn"}, `{"way":"next_turn","session":"-"}`},
		"a way that opens one":  {`{"way":"automatic","session":"new"}`, "way", []string{"scheduled"}, `{"way":"scheduled","timing":{"every":"30m"}}`},
		"the message":           {all, "content", []string{"full"}, `{"content":"-"}`},
		"what a later one is":   {`{"way":"run","task":{"n":1}}`, "session", []string{"git/1"}, `{"session":"git/1"}`},
	} {
		was, want := written(t, c.item), written(t, c.item)
		for f, v := range written(t, c.want) {
			if want[f] = v; v == "-" {
				delete(want, f)
			}
		}
		got, err := With(was, c.field, c.values, hosts)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v, want %v", name, got, err, want)
		}
		if !reflect.DeepEqual(was, written(t, c.item)) {
			t.Errorf("%s: the item itself was changed: %v", name, was)
		}
	}
	for _, c := range [][]string{{"timing", "at", "25:00"}, {"timing", "at", ""}, {"timing", "at", "noon"}, {"timing", "soon"}, {"task", "x"}} {
		if got, err := With(written(t, all), c[0], c[1:], hosts); err == nil {
			t.Errorf("%v was taken: %v", c, got)
		}
	}
}

func TestOnlyTheSessionOfAnItemOfAnotherVersionCanBeSet(t *testing.T) {
	for item, ok := range map[string]bool{`{"way":"next_turn"}`: true, `{"way":"run"}`: false, `{"way":"next_turn","later":1}`: false, `{"kind":"webhook"}`: false} {
		if err := Settable(written(t, item), "from", hosts); (err == nil) != ok {
			t.Errorf("%s: %v", item, err)
		}
		if err := Settable(written(t, item), "session", hosts); err != nil {
			t.Errorf("the session of %s: %v", item, err)
		}
	}
	if Settable("direct", "session", nil) == nil {
		t.Error("a text has no session to set")
	}
}
