package subscribe

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/lists"
)

var host = Host{Names: []string{"box"}, Carriers: func(target string) []string {
	if target == "person:kim" {
		return []string{"pigeon"}
	}
	return nil
}}

// item reads one written as "from=docs way=automatic session=git/2".
func item(text string) any {
	t := map[string]any{}
	for f := range strings.FieldsSeq(text) {
		k, v, _ := strings.Cut(f, "=")
		t[k] = v
	}
	return t
}

func listOf(texts ...string) []any {
	out := []any{}
	for _, t := range texts {
		out = append(out, item(t))
	}
	return out
}

func show(list []any) string {
	var out []string
	for _, it := range list {
		out = append(out, lists.Text(it))
	}
	return strings.Join(out, " ")
}

const (
	kim2  = "from=person:kim way=automatic session=git/2"
	kim3  = "from=person:kim way=next_turn session=git/3"
	bird  = "from=extension:pigeon way=manual"
	other = "from=extension:mail way=manual"
	docs  = "from=docs way=next_turn"
	docs1 = "from=docs/1 way=next_turn session=git/3"
	wide  = "way=next_turn"
	web   = "from=docs way=next_turn session=web/1"
)

func TestAnItemStandsBeforeTheFirstThatWouldTakeItsMessages(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ list, in, want []string }{
		{nil, []string{kim2}, []string{kim2}},
		{[]string{docs, wide}, []string{kim2}, []string{docs, kim2, wide}},
		{[]string{docs, bird}, []string{kim2}, []string{docs, kim2, bird}},
		{[]string{other, docs}, []string{kim2}, []string{other, docs, kim2}}, // the mail brings in nothing of kim's
		{[]string{docs, other}, []string{"from=person:zoe way=automatic session=git/2"}, []string{docs, "from=person:zoe way=automatic session=git/2", other}}, // nobody knows who brings zoe's
		{[]string{docs1, kim3}, []string{kim2}, []string{docs1, kim2}},                                                                                         // in the place of its twin
		{[]string{wide, kim3}, []string{kim2}, []string{kim2, wide}},                                                                                           // the twin never decided
		{[]string{docs1, wide}, []string{"from=docs way=manual"}, []string{"from=docs way=manual", docs1, wide}},                                               // a folder's sessions among it
		{[]string{docs}, []string{docs1}, []string{docs1, docs}},
		{[]string{web, wide}, []string{"from=docs/2 way=manual session=git/2"}, []string{web, "from=docs/2 way=manual session=git/2", wide}}, // web's own are none of git's
		{[]string{wide}, []string{kim2, bird}, []string{kim2, bird, wide}},                                                                   // several as they are given
		{[]string{docs, kim2, wide}, []string{kim2}, []string{docs, kim2, wide}},                                                             // it is so already
	} {
		got, err := host.Place(listOf(c.list...), change.Placing{In: asGiven(listOf(c.in...))})
		if want := listOf(c.want...); err != nil || !equal(got, want) {
			t.Errorf("%v into %v:\n%s\nwant\n%s %v", c.in, c.list, show(got), show(want), err)
		}
	}
}

func TestAnItemThatGoesHasToBeThereAndAnUndoingPassesOverIt(t *testing.T) {
	t.Parallel()
	p := change.Placing{In: asGiven(listOf(kim2)), Out: asGiven(listOf(kim3))}
	var changed *ErrChanged
	if _, err := host.Place(listOf(docs, "from=person:kim way=manual session=git/3"), p); !errors.As(err, &changed) || changed.Item != "from person:kim, next turn, session git/3" {
		t.Errorf("%v", err)
	}
	if _, err := host.Place(listOf(docs), change.Placing{Out: asGiven(listOf(kim3))}); !errors.As(err, &changed) {
		t.Errorf("%v", err)
	}
	if got, err := host.Place(listOf(docs, kim2), p); err != nil || !equal(got, listOf(docs, kim2)) { // an earlier try wrote it
		t.Errorf("%s %v", show(got), err)
	}
	was, now := listOf(docs, wide, kim3, bird), listOf(docs, kim2, wide, bird)
	c := change.ListChange{Was: lists.KeyDefaults.Text(was), Now: lists.KeyDefaults.Text(now)}
	for _, l := range []struct{ list, want []string }{
		{[]string{docs, kim2, wide, bird}, []string{docs, wide, kim3, bird}}, // where it stood, though it never decided there
		{[]string{docs, docs1, kim2, wide, bird}, []string{docs, docs1, wide, kim3, bird}},
		{[]string{docs, docs1}, []string{docs, kim3, docs1}}, // both that it stood between are gone but one
		{[]string{docs, kim3, wide}, []string{docs, kim3, wide}},
		{nil, []string{kim3}},
	} {
		got, err := host.Place(listOf(l.list...), Undo(c))
		if want := listOf(l.want...); err != nil || !equal(got, want) {
			t.Errorf("undone in %v:\n%s\nwant\n%s %v", l.list, show(got), show(want), err)
		}
	}
}

// Whatever the lists are, what is put in decides for its messages before any other that
// could, all others keep their order, and the way back gives the list.
func TestPlacingAndItsUndoingOverManyLists(t *testing.T) {
	t.Parallel()
	all := []string{kim2, kim3, bird, other, docs, docs1, wide, web, "kind=reply way=automatic session=git/2", "from=extension:pigeon way=automatic session=git/2"}
	var n atomic.Int64
	var each func(t *testing.T, list []string, left int)
	each = func(t *testing.T, list []string, left int) {
		for _, in := range all {
			if slices.Contains(list, in) {
				continue
			}
			n.Add(1)
			was := listOf(list...)
			now, err := host.Place(was, change.Placing{In: asGiven(listOf(in))})
			if err != nil {
				t.Fatal(err)
			}
			at := indexOf(now, item(in))
			mine := host.one(item(in))
			for _, before := range now[:at] {
				if (host.read("", nil)).Meet(host.one(before), mine, host.Carriers) {
					t.Fatalf("%s into %v stands behind %s", in, list, lists.Text(before))
				}
			}
			rest := slices.Delete(slices.Clone(now), at, at+1)
			var kept []any
			for _, x := range was {
				if indexOf(rest, x) >= 0 {
					kept = append(kept, x)
				}
			}
			if !equal(rest, kept) || len(was)-len(kept) > 1 {
				t.Fatalf("%s into %v: %s", in, list, show(now))
			}
			back, err := host.Place(now, Undo(change.ListChange{Was: lists.KeyDefaults.Text(was), Now: lists.KeyDefaults.Text(now)}))
			if err != nil || !equal(back, was) {
				t.Fatalf("%s into %v and back: %s %v", in, list, show(back), err)
			}
		}
		if left > 0 {
			for _, x := range all {
				if !slices.Contains(list, x) {
					each(t, append(slices.Clone(list), x), left-1)
				}
			}
		}
	}
	each(t, nil, 0)
	t.Run("beginning with", func(t *testing.T) {
		for _, x := range all {
			t.Run(x, func(t *testing.T) { t.Parallel(); each(t, []string{x}, 2) })
		}
	})
	if n := n.Load(); n < 1000 {
		t.Errorf("only %d lists", n)
	}
}

// Taking out an item is refused where another one still brings the messages in by itself,
// and not where it keeps them.
func TestWhatIsTakenOutMayBeKeptByAnotherItem(t *testing.T) {
	t.Parallel()
	for way, refused := range map[string]bool{"manual": false, "automatic": true} {
		s := Stand{Session: "git/2", Folder: "git", Host: listOf(kim2, "way="+way+" session=git/2")}
		edits, err := s.Unsubscribe(listOf("from=person:kim"), host)
		if (err != nil) != refused || !refused && (len(edits) != 1 || len(edits[0].Place.Out) != 1) {
			t.Errorf("%s: %v %v", way, edits, err)
		}
	}
}

// An item of a later version stays as it is written while others are put in beside it.
func TestAnItemThatIsNotKnownStaysAsItIsWritten(t *testing.T) {
	const later = `{ since = 2026-12-01, tries = 3, way = "run" }`
	next, err := Host{}.PlaceText("["+later+"]", change.Placing{In: decl.Items{json.RawMessage(`{"from": "docs", "way": "next_turn"}`)}})
	if want := `[{ from = "docs", way = "next_turn" }, ` + later + `]`; err != nil || next != want {
		t.Errorf("%v\n%s\nwant\n%s", err, next, want)
	}
}
