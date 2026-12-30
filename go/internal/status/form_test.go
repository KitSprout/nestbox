package status_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/status"
	"nestbox/internal/textfmt"
)

func statusForm(t *testing.T) (decl.Command, *decl.Form) {
	t.Helper()
	for _, d := range core.Decls(status.New()) {
		for _, c := range d.Commands() {
			if c.Name == "status" {
				f, err := c.Form()
				if err != nil {
					t.Fatal(err)
				}
				return c, f
			}
		}
	}
	t.Fatal("no command status")
	return decl.Command{}, nil
}

// Every field of the answer has one place in the default text, and no place is of a field
// that the answer does not have.
func TestEachFieldOfTheAnswerHasOnePlaceAndEachPlaceAField(t *testing.T) {
	_, form := statusForm(t)
	answer := map[string]any{}
	for _, x := range form.Fields {
		v := any("x")
		if x.List && x.Name == "folders" {
			row := map[string]any{}
			for _, y := range x.Fields {
				row[y.Name] = "x"
			}
			v = []any{row}
		} else if len(x.Fields) > 0 && !x.List {
			m := map[string]any{}
			for _, y := range x.Fields {
				m[y.Name] = "x"
			}
			v = m
		}
		answer[x.Name] = v
	}
	if out := status.Unplaced(answer); len(out) > 0 {
		t.Errorf("no place for %q", out)
	}
	places := 0
	for name, v := range answer {
		if m, ok := v.(map[string]any); ok {
			places += len(m) - 1 // not_read says of the others
			continue
		}
		if _, ok := status.PlacementOf("host", name); ok {
			places++
		}
	}
	if n := status.PlacesOf("host"); n != places {
		t.Errorf("%d places of the host, %d fields", n, places)
	}
	if n, fields := status.PlacesOf("folder"), len(answer["folders"].([]any)[0].(map[string]any)); n != fields {
		t.Errorf("%d places of a folder, %d fields", n, fields)
	}
	answer["later"], answer["inbox"].(map[string]any)["later"] = 1, 1
	answer["folders"].([]any)[0].(map[string]any)["later"] = 1
	if out := status.Unplaced(answer); !slices.Equal(out, []string{"inbox.later", "later", "folders.later"}) {
		t.Errorf("fields without a place are %q", out)
	}
}

// What the default text shows of a value stands in the answer without --verbose, so that
// a program learns at least what a person sees.
func TestWhatTheDefaultTextShowsIsInTheAnswerByDefault(t *testing.T) {
	_, form := statusForm(t)
	look := func(section, before string, fields []decl.FormField) {
		for _, x := range fields {
			p, ok := status.PlacementOf(section, before+x.Name)
			// An event of the folder says what these say.
			if ok && x.Verbose && p != status.PlaceFullOnly && p != status.PlaceJSONOnly && p != status.PlaceEventLine {
				t.Errorf("%s%s shows on the %s and needs --verbose", before, x.Name, p)
			}
		}
	}
	look("host", "", form.Fields)
	for _, x := range form.Fields {
		switch {
		case x.Name == "folders":
			look("folder", "", x.Fields)
		case !x.List:
			look("host", x.Name+".", x.Fields)
		}
	}
}

// A value, none and not read are three things in the answer, for a field of the host, one
// of an object, one of a folder and one of a service's row.
func TestAValueNoneAndNotReadAreToldApart(t *testing.T) {
	give := map[string]func(b *statusdoc.Builder){
		"value": func(b *statusdoc.Builder) {
			b.Host("resources.claude_logs_outside", map[string]any{"bytes": 5, "path": "/x"}, "a")
			b.Host("inbox.unclaimed", 0, "a")
			b.Folder("web", "memory_mb", 0, "a")
			b.Host("changes.pending", 0, "a")
		},
		"none": func(b *statusdoc.Builder) {
			b.Host("resources.claude_logs_outside", nil, "a")
			b.Host("inbox.unclaimed", nil, "a")
			b.Folder("web", "memory_mb", nil, "a")
			b.Host("changes.pending", nil, "a")
		},
		"not read": func(b *statusdoc.Builder) {
			b.UnreadHost("resources.claude_logs_outside", "a", b.Now())
			b.UnreadHost("inbox.unclaimed", "a", b.Now())
			b.UnreadFolder("web", "memory_mb", "a", b.Now())
			b.UnreadHost("changes.pending", "a", b.Now())
		},
	}
	none, named := []any{}, func(s string) []any { return []any{s} }
	for name, want := range map[string]struct {
		outside, count any
		unread         bool
	}{"value": {map[string]any{"bytes": 5.0, "path": "/x"}, 0.0, false}, "none": {nil, nil, false}, "not read": {nil, nil, true}} {
		h, _ := start(t, coretest.Options{Folders: []string{"web"}}, &feature{name: "gives", parts: []statusdoc.Contributor{give[name]}})
		var a map[string]any
		if err := json.Unmarshal(h.Public(status.OpStatus, status.StatusArgs{Verbose: true}, true), &a); err != nil {
			t.Fatal(err)
		}
		web := a["folders"].([]any)[1].(map[string]any)
		for _, x := range []struct {
			in    map[string]any
			field string
			want  any
		}{{a["resources"].(map[string]any), "claude_logs_outside", want.outside}, {a["inbox"].(map[string]any), "unclaimed", want.count},
			{web, "memory_mb", want.count}, {a["changes"].(map[string]any), "pending", want.count}} {
			unread := none
			if want.unread {
				unread = named(x.field)
			}
			got := slices.DeleteFunc(slices.Clone(x.in["not_read"].([]any)), func(n any) bool { return n == "claude_version" || n == "state" })
			if v, there := x.in[x.field]; !there || !reflect.DeepEqual(v, x.want) || !slices.Equal(got, unread) {
				t.Errorf("%s: %s is %v, not_read %v", name, x.field, v, got)
			}
		}
	}
}

// A folder without a service has no Claude Code version; of one whose service is to run it
// is not known.
func TestOnlyAFolderWithAServiceHasAVersionThatIsNotKnown(t *testing.T) {
	f := &feature{name: "folders", begin: enabledAndNot}
	h, _ := start(t, coretest.Options{}, f)
	for short, want := range map[string]int{"web": 1, "old": 0, "gone": 0} {
		row := folder(t, getStatus(t, h), short)
		if l := row["not_read"].([]any); row["claude_version"] != nil || len(l) != want {
			t.Errorf("%s: %v, not read %v", short, row["claude_version"], l)
		}
	}
}

// What the user can do something about comes before what only tells how the service runs,
// and stands beside a cause too; a disabled folder has no mark.
func TestAMarkThatNeedsTheUserIsNotHiddenOnANarrowTerminal(t *testing.T) {
	all := map[string]any{"claude_version": "2.1.300", "other_nestbox_version": "1.3.0", "limited": true, "settings_rolled_back": true,
		"served_elsewhere": map[string]any{"by": "hand"}, "other_account": true}
	with := func(short, state, reason string) map[string]any {
		f := fol(short, state, all)
		f["reason"] = reason
		return f
	}
	d := status.Doc{Host: host(map[string]any{"observed_at": at("12:58"), "inbox": map[string]any{"unclaimed": 2, "failed": 1},
		"extensions": map[string]any{"late_reports": []any{"post"}, "problem": []any{"notes", "share"}}}),
		Folders: []map[string]any{with("entry", "online", ""), with("web", "starting", "waiting_environment"), with("old", "disabled", "")}}
	got := lines(status.DefaultText(d, taipei, ""))
	for i, want := range []string{"entry  online  0  -  -  other account, settings fell back, also served by hand, Claude Code 2.1.300, nestbox 1.3.0, limited",
		"web  starting  0  -  -  other account, settings fell back, also served by hand, waiting for the login shell's environment on Claude 2.1.300",
		"old  disabled  0  -  -  disabled"} {
		if got[3+i] != want {
			t.Errorf("line %q, want %q", got[3+i], want)
		}
	}
	for _, width := range []int{80, 120, 200} {
		text := atTerminal(status.BuildDefault(d, taipei, ""), width)
		if os.Getenv("NESTBOX_SHOW_STATUS") != "" {
			t.Logf("%d columns\n%s", width, text)
		}
		head, _, _ := strings.Cut(text, "\n\n") // it wraps, and nothing of it is cut
		if words := strings.Join(strings.Fields(head), " "); !strings.Contains(words, "login valid inbox 2 unclaimed, 1 failed 1 late report extension problem: notes, share zone +08:00") {
			t.Errorf("the host line at %d columns:\n%s", width, text)
		}
		if strings.Count(text, "other account") != 2 {
			t.Errorf("at %d columns a first mark is cut:\n%s", width, text)
		}
		for l := range strings.Lines(text) {
			if len(strings.TrimRight(l, "\n")) > width {
				t.Errorf("at %d columns a line has %d: %s", width, len(l), l)
			}
		}
	}
}

// The file is put in place whole: a reader that looks at any time finds a complete answer.
func TestTheStatusFileIsNeverHalfWritten(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}})
	path := h.Layout.StatusJSON()
	first, err := os.Open(path) // as a reader has it open while the next one is written
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	h.Advance(30 * time.Second)
	var old, now map[string]any
	if err := json.NewDecoder(first).Decode(&old); err != nil {
		t.Fatalf("the file that a reader had open: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &now) != nil {
		t.Fatalf("the file: %v\n%s", err, b)
	}
	if old["observed_at"] == now["observed_at"] {
		t.Error("the file was not written anew")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*status*"))
	if len(left) != 1 {
		t.Errorf("beside the file: %q", left)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != layout.FileMode {
		t.Errorf("mode %v", st.Mode())
	}
	if now["zone"] != textfmt.Zone(coretest.Start, time.Local) {
		t.Errorf("zone %v", now["zone"])
	}
}

// One folder that was named has its own row, in the short and in the full text; the
// changes that wait and what could not be read of the host are not its.
func TestTheTextOfOneFolderLeavesOutTheChangesThatWait(t *testing.T) {
	give := &feature{name: "changes", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) { b.Host("changes.pending", 2, "a") }}}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, give)
	c, _ := statusForm(t)
	for _, one := range []bool{false, true} {
		for _, verbose := range []bool{false, true} {
			a := status.StatusArgs{Verbose: verbose}
			if one {
				a.Folder = "web"
			}
			var b strings.Builder
			if err := c.Render(h.Call(coretest.Terminal(), false, status.OpStatus, a).Data, textfmt.New(&b, textfmt.Plain, 0)); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(b.String(), "2 pending changes"); got == one {
				t.Errorf("one folder %v, verbose %v:\n%s", one, verbose, b.String())
			}
		}
	}
}

func TestTheFullTextNamesTheVersionThatWasRefusedWhereItIsTheOneInUse(t *testing.T) {
	d := fullDoc(t)
	cc := in(d, "claude_code")
	cc["mode"], cc["version"], cc["outcome"], cc["reason"] = "auto", "2.1.338", "refused", "below_minimum"
	if text := status.Text(d, time.UTC); !strings.Contains(text, "latest; 2.1.338 refused: below") {
		t.Errorf("the text:\n%s", text)
	}
}
