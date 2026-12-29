package extapi

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/settings"
)

// Over every combination of the lists of the host and of two folders: a row left alone
// writes nothing; what is picked holds in each list afterwards, what is not picked is as it
// was there, the items of others are as they were, and a second Save has nothing to do.
func TestWhatIsPickedHoldsInEveryList(t *testing.T) {
	t.Parallel()
	const none = "-" // no list of its own
	reg, err := settings.NewRegistry(append(lists.Keys(), settings.String("folder.short", "", decl.Folder, settings.Doc("short")))...)
	if err != nil {
		t.Fatal(err)
	}
	read := func(of map[string]string) carried {
		text := "schema = 2\n"
		for _, f := range []string{"notes", "web"} {
			text += "[[folder]]\nshort = \"" + f + "\"\n"
			if of[f] != none {
				text += "deliver = " + of[f] + "\n"
			}
		}
		s, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte("schema = 2\ndefaults.deliver = " + of[""] + "\n"), settings.FoldersFile: []byte(text)})
		if s == nil {
			t.Fatal(rep.Problems)
		}
		return carried{name: "ci", set: s}
	}
	some := []string{
		`[]`,
		`[{from = "extension:ci", way = "automatic"}]`,
		`[{from = "extension:ci", way = "manual"}, {way = "next_turn"}]`,
		`[{way = "ask_first"}]`,
		`[{from = "extension:ci", way = "next_turn", session = "notes/1"}, {from = "extension:other", way = "automatic"}]`,
		`[{from = "extension:ci", way = "automatic", session = "notes/2"}, {from = "extension:ci", way = "scheduled", timing = {at = "09:00"}}]`,
		`[{from = ["extension:other", "extension:ci"], way = "next_turn", content = "one_line"}, {kind = "message", way = "manual"}]`,
		`[{from = "extension:ci", way = "automatic", session = "notes/new"}, {from = "extension:ci", way = "next_turn"}]`,
		`[{from = "extension:ci", kind = "reply", way = "next_turn"}, {from = "extension:ci", label = "x", way = "ask_first"}]`,
	}
	known := items.Known{Folders: []string{"notes", "web"}, Sessions: []string{"notes/1", "notes/2", "web/1"}, New: true}
	folders := []string{"notes", "web"}
	others := func(raw []any) string {
		var out []any
		for _, it := range raw {
			if _, rest := namesOnly(it, "extension:ci"); rest != nil {
				out = append(out, rest)
			}
		}
		return lists.KeyDefaults.Text(out)
	}
	picks := [][]decl.ListDo{nil, {{Field: "session", Values: []string{"notes/1"}}}, {{Field: "session", Values: []string{"any"}}}}
	for _, w := range items.Ways {
		way := decl.ListDo{Field: "way", Values: []string{w.Name}}
		picks = append(picks, []decl.ListDo{way})
		if w.New != "" {
			picks = append(picks, []decl.ListDo{way, {Field: "session", Values: []string{"notes/new"}}}, []decl.ListDo{way, {Field: "session", Values: []string{"new"}}})
		}
		if w.Name != items.Manual {
			picks = append(picks, []decl.ListDo{way, {Field: "session", Values: []string{"notes/1"}}})
		}
	}
	for i, host := range some {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			for _, notes := range append([]string{none}, some...) {
				for _, web := range append([]string{none}, some[1:6]...) {
					was := map[string]string{"": host, "notes": notes, "web": web}
					d := read(was)
					for _, p := range picks {
						s, err := d.present(folders, true), error(nil)
						for _, do := range p {
							if s, err = d.pick(s, do, folders, known); err != nil {
								t.Fatal(err)
							}
						}
						edits, own := d.edits(s, folders, folders)
						if p == nil && len(edits) > 0 {
							t.Fatalf("%v: left alone it writes %v", was, edits)
						}
						next := map[string]string{"": host, "notes": notes, "web": web}
						for _, e := range edits {
							if next[e.Folder] == none != slices.Contains(own, e.Folder) {
								t.Fatalf("%v, %v: lists of their own: %v", was, p, own)
							}
							next[e.Folder] = e.Value
						}
						for _, f := range own {
							if next[f] == next[""] {
								t.Fatalf("%v, %v: %s leaves the host's list for one that is the same", was, p, f)
							}
						}
						after := read(next)
						for _, l := range []string{"", "notes", "web"} {
							before, raw := lists.Effective(d.set, l), lists.Effective(after.set, l)
							if others(before) != others(raw) {
								t.Fatalf("%v, %v: the others' items in %q\n%s\n%s", was, p, l, others(before), others(raw))
							}
							had, has := d.wayIn(l, before), after.wayIn(l, raw)
							want := had.Way
							if slices.Contains(s.Picked, "way") {
								want = s.Way
							}
							if has.Way != want {
								t.Fatalf("%v, %v: in %q they come in as %q, not %q: %v", was, p, l, has.Way, want, next)
							}
							session := s.Session
							if l == "web" && session != "new" || has.Way == items.Manual || strings.HasSuffix(session, "new") && has.Way != items.Automatic && has.Way != items.Scheduled {
								session = ""
							}
							if slices.Contains(s.Picked, "session") && has.Session != session {
								t.Fatalf("%v, %v: in %q they come into %q, not %q: %v", was, p, l, has.Session, session, next)
							}
						}
						if again, _ := after.edits(s, folders, folders); len(again) > 0 {
							t.Fatalf("%v, %v: a second Save writes %v", was, p, again)
						}
					}
				}
			}
		})
	}
}
