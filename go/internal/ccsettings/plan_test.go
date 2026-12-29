package ccsettings

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/fsx"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func content(t *testing.T, scope Scope, data string) Content {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".claude", "settings.local.json")
	if data != "\x00missing" {
		writeFile(t, path, data)
	}
	c, err := Read(File{Scope: scope, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func path(t *testing.T, s string) Path {
	t.Helper()
	p, err := ParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func plan(t *testing.T, c Content, ch Change) Write {
	t.Helper()
	w, err := Plan(c, ch)
	if err != nil {
		t.Fatalf("plan %+v: %v", ch, err)
	}
	return w
}

func apply(t *testing.T, w Write) string {
	t.Helper()
	if err := Apply(context.Background(), clocktest.New(t0), nil, w); err != nil {
		t.Fatalf("apply: %v", err)
	}
	b, err := os.ReadFile(w.File.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const userFile = `{
  "model": "opus",
  "permissions": {
    "allow": [
      "Bash(ls:*)"
    ],
    "deny": []
  },
  "env": {
    "A": "1"
  }
}
`

func TestParsePathSplitsOnDotsAndRefusesEmptySegments(t *testing.T) {
	p := path(t, "permissions.defaultMode")
	if len(p) != 2 || p[0] != "permissions" || p[1] != "defaultMode" || p.String() != "permissions.defaultMode" {
		t.Fatalf("path %v", p)
	}
	for _, bad := range []string{"", ".", "a..b", "a.", `a."b`, `a."b"c`, `a.""`} {
		if _, err := ParsePath(bad); !errors.Is(err, ErrBadPath) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestAKeyWithADotInItsNameIsWrittenInQuotes(t *testing.T) {
	for text, want := range map[string]Path{
		`enabledPlugins."x@my.market"`: {"enabledPlugins", "x@my.market"},
		`"a.b".c."d.e"`:                {"a.b", "c", "d.e"},
	} {
		p := path(t, text)
		if !slices.Equal(p, want) || p.String() != text {
			t.Errorf("%s is %q, written %s", text, []string(p), p)
		}
	}
	if p := path(t, `env.A"B`); !slices.Equal(p, Path{"env", `A"B`}) || p.String() != `env.A"B` {
		t.Errorf("a quote inside a name: %q", []string(p))
	}
	if p := path(t, `"a".b`); p.String() != "a.b" {
		t.Errorf("quotes that are not needed are written: %s", p)
	}
}

func TestAKeyThatIsThereIsFoundWithoutTheQuotes(t *testing.T) {
	c := content(t, User, `{"enabledPlugins":{"x@my.market":true},"a.b":{"c.d":1,"c":{"e":2}},"m":{"n":1},"m.n":2}`)
	for text, want := range map[string]Path{
		"enabledPlugins.x@my.market": {"enabledPlugins", "x@my.market"},
		"a.b.c.d":                    {"a.b", "c.d"},
		"a.b.c.e":                    {"a.b", "c", "e"},
		"m.n":                        {"m", "n"}, // as written comes first
		"enabledPlugins.y@my.market": {"enabledPlugins", "y@my", "market"},
		"new.key":                    {"new", "key"},
		"a.b.new.key":                {"a.b", "new", "key"}, // below a key that is there
	} {
		if got := c.Find(path(t, text)); !slices.Equal(got, want) {
			t.Errorf("%s is %q, want %q", text, []string(got), []string(want))
		}
	}
	if got := content(t, User, "\x00missing").Find(path(t, "a.b")); !slices.Equal(got, Path{"a", "b"}) {
		t.Errorf("in a missing file: %q", []string(got))
	}
}

func TestReadGivesAKeysValueWithItsFile(t *testing.T) {
	c := content(t, User, userFile)
	if !c.Exists || c.ParseErr != nil {
		t.Fatalf("content %+v", c)
	}
	v, err := c.Get(path(t, "permissions.allow"))
	if err != nil || !v.Present || string(v.Raw) != "[\n      \"Bash(ls:*)\"\n    ]" {
		t.Fatalf("value %q %v %v", v.Raw, v.Present, err)
	}
	if v, _ := c.Get(path(t, "model.name")); v.Present {
		t.Fatal("a path through a string found")
	}
	if v, _ := c.Get(path(t, "nothing")); v.Present {
		t.Fatal("a missing key found")
	}
}

func TestReadOfAMissingOrUnparsableFile(t *testing.T) {
	missing := content(t, Local, "\x00missing")
	if missing.Exists || missing.ParseErr != nil {
		t.Fatalf("missing %+v", missing)
	}
	if v, err := missing.Get(path(t, "model")); err != nil || v.Present {
		t.Fatalf("missing file read %v %v", v, err)
	}
	broken := content(t, Local, `{"model": `)
	if !broken.Exists || broken.ParseErr == nil {
		t.Fatalf("broken %+v", broken)
	}
	if _, err := broken.Get(path(t, "model")); !errors.Is(err, ErrNotJSON) {
		t.Fatalf("broken file read: %v", err)
	}
}

func TestSettingAnExistingKeyChangesOnlyThatValue(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	if string(w.Before.Raw) != `"opus"` || string(w.After.Raw) != `"sonnet"` || w.Creates {
		t.Fatalf("plan %+v", w)
	}
	got := apply(t, w)
	if want := strings.Replace(userFile, `"opus"`, `"sonnet"`, 1); got != want {
		t.Fatalf("file\n%s\nwant\n%s", got, want)
	}
}

func TestSettingANewNestedKeyInsertsItInTheFilesStyle(t *testing.T) {
	c := content(t, User, userFile)
	got := apply(t, plan(t, c, Change{Path: path(t, "permissions.defaultMode"), Op: OpSet, Value: json.RawMessage(`"acceptEdits"`)}))
	want := strings.Replace(userFile, "    \"deny\": []\n", "    \"deny\": [],\n    \"defaultMode\": \"acceptEdits\"\n", 1)
	if got != want {
		t.Fatalf("file\n%s\nwant\n%s", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "sandbox.network.allowLocal"), Op: OpSet, Value: json.RawMessage(`true`)}))
	want = strings.Replace(want, "    \"A\": \"1\"\n  }\n}", "    \"A\": \"1\"\n  },\n  \"sandbox\": {\n    \"network\": {\n      \"allowLocal\": true\n    }\n  }\n}", 1)
	if got != want {
		t.Fatalf("file\n%s\nwant\n%s", got, want)
	}
}

func TestACompactFileStaysCompact(t *testing.T) {
	c := content(t, Local, `{"a":1,"b":{"c":2}}`)
	got := apply(t, plan(t, c, Change{Path: path(t, "b.d"), Op: OpSet, Value: json.RawMessage(`[1, 2]`)}))
	if got != `{"a":1,"b":{"c":2,"d":[1,2]}}` {
		t.Fatalf("file %s", got)
	}
}

func TestAMissingFileIsCreatedHoldingOnlyThatKey(t *testing.T) {
	c := content(t, Local, "\x00missing")
	w := plan(t, c, Change{Path: path(t, "permissions.allow"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Read"`)}})
	if !w.Creates || w.Before.Present {
		t.Fatalf("plan %+v", w)
	}
	got := apply(t, w)
	want := "{\n  \"permissions\": {\n    \"allow\": [\n      \"Read\"\n    ]\n  }\n}\n"
	if got != want {
		t.Fatalf("file\n%s\nwant\n%s", got, want)
	}
	fi, _ := os.Stat(c.File.Path)
	if fi.Mode().Perm() != newFileMode {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
}

func TestAddingAndRemovingAListItem(t *testing.T) {
	c := content(t, User, userFile)
	got := apply(t, plan(t, c, Change{Path: path(t, "permissions.allow"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Read"`)}}))
	want := strings.Replace(userFile, "      \"Bash(ls:*)\"\n", "      \"Bash(ls:*)\",\n      \"Read\"\n", 1)
	if got != want {
		t.Fatalf("after add\n%s\nwant\n%s", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "permissions.deny"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"WebFetch"`)}}))
	want = strings.Replace(want, "\"deny\": []", "\"deny\": [\n      \"WebFetch\"\n    ]", 1)
	if got != want {
		t.Fatalf("after add to an empty list\n%s\nwant\n%s", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "permissions.allow"), Op: OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"Bash(ls:*)"`)}}))
	want = strings.Replace(want, "      \"Bash(ls:*)\",\n", "", 1)
	if got != want {
		t.Fatalf("after remove of the first item\n%s\nwant\n%s", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "permissions.allow"), Op: OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"Read"`)}}))
	want = strings.Replace(want, "\"allow\": [\n      \"Read\"\n    ]", "\"allow\": []", 1)
	if got != want {
		t.Fatalf("after remove of the only item\n%s\nwant\n%s", got, want)
	}
}

func TestRemovingAKeyKeepsTheRest(t *testing.T) {
	c := content(t, User, userFile)
	got := apply(t, plan(t, c, Change{Path: path(t, "env"), Op: OpRemove}))
	want := strings.Replace(userFile, "  },\n  \"env\": {\n    \"A\": \"1\"\n  }\n", "  }\n", 1)
	if got != want {
		t.Fatalf("after removing the last key\n%s\nwant\n%s", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "model"), Op: OpRemove}))
	want = strings.Replace(want, "  \"model\": \"opus\",\n", "", 1)
	if got != want {
		t.Fatalf("after removing the first key\n%s\nwant\n%s", got, want)
	}
	c2 := content(t, Local, `{"only": 1}`)
	if got := apply(t, plan(t, c2, Change{Path: path(t, "only"), Op: OpRemove})); got != `{}` {
		t.Fatalf("after removing the only key %s", got)
	}
}

func TestADuplicatedKeyIsReadAndWrittenAtItsLastOccurrence(t *testing.T) {
	c := content(t, Local, `{"a": 1, "a": 2}`)
	if v, _ := c.Get(path(t, "a")); string(v.Raw) != "2" {
		t.Fatalf("value %s", v.Raw)
	}
	if got := apply(t, plan(t, c, Change{Path: path(t, "a"), Op: OpSet, Value: json.RawMessage(`3`)})); got != `{"a": 1, "a": 3}` {
		t.Fatalf("after set %s", got)
	}
	if got := apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "a"), Op: OpRemove})); got != `{}` {
		t.Fatalf("after remove %s", got)
	}
}

// Several items are one write. One that is there already, or is not there, or is
// given twice, does nothing and is named.
func TestSeveralItemsAreOneWriteAndLeaveOutWhatDoesNothing(t *testing.T) {
	raw := func(items ...string) (out []json.RawMessage) {
		for _, it := range items {
			out = append(out, json.RawMessage(it))
		}
		return out
	}
	texts := func(items []json.RawMessage) string { b, _ := json.Marshal(items); return string(b) }
	c := content(t, User, `{"permissions": {"allow": ["a", "b"]}}`)
	w := plan(t, c, Change{Path: path(t, "permissions.allow"), Op: OpAddItem, Items: raw(`"c"`, `"a"`, `"d"`, `"c"`)})
	if got := apply(t, w); got != `{"permissions": {"allow": ["a", "b", "c", "d"]}}` || texts(w.Items) != `["c","d"]` || texts(w.Left) != `["a"]` {
		t.Fatalf("%s; %s; %s", got, texts(w.Items), texts(w.Left))
	}
	w = plan(t, mustRead(t, c.File), Change{Path: path(t, "permissions.allow"), Op: OpRemoveItem, Items: raw(`"a"`, `"x"`, `"d"`)})
	if got := apply(t, w); got != `{"permissions": {"allow": ["b", "c"]}}` || texts(w.Items) != `["a","d"]` || texts(w.Left) != `["x"]` {
		t.Fatalf("%s; %s; %s", got, texts(w.Items), texts(w.Left))
	}
	w = plan(t, mustRead(t, c.File), Change{Path: path(t, "permissions.deny"), Op: OpAddItem, Items: raw(`"x"`, `{"b":1,"a":2}`)})
	if got := apply(t, w); got != `{"permissions": {"allow": ["b", "c"], "deny": ["x", {"b":1,"a":2}]}}` {
		t.Fatalf("%s", got)
	}
}

func TestPlansThatChangeNothingOrCannotApplyAreRefused(t *testing.T) {
	c := content(t, User, userFile)
	cases := []struct {
		ch   Change
		want error
	}{
		{Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"opus"`)}, ErrNoChange},
		{Change{Path: path(t, "absent"), Op: OpRemove}, ErrNoChange},
		{Change{Path: path(t, "permissions.allow"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"Bash(ls:*)"`)}}, ErrNoChange},
		{Change{Path: path(t, "permissions.allow"), Op: OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"Read"`)}}, ErrNoChange},
		{Change{Path: path(t, "model"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"x"`)}}, ErrNotList},
		{Change{Path: path(t, "model"), Op: OpRemoveItem, Items: []json.RawMessage{json.RawMessage(`"x"`)}}, ErrNotList},
		{Change{Path: path(t, "permissions.allow"), Op: OpAddItem}, ErrBadValue},
		{Change{Path: path(t, "model.name"), Op: OpSet, Value: json.RawMessage(`"x"`)}, ErrNotObject},
		{Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`{bad`)}, ErrBadValue},
		{Change{Path: nil, Op: OpSet, Value: json.RawMessage(`1`)}, ErrBadPath},
		{Change{Path: path(t, "model"), Op: Op(99)}, ErrBadOp},
	}
	for _, tc := range cases {
		if _, err := Plan(c, tc.ch); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.ch, err, tc.want)
		}
	}
}

func TestAFileThatIsNotValidJSONOrNotAnObjectIsRefusedAndLeftAsItIs(t *testing.T) {
	for _, data := range []string{`{"a": `, ``, `[1, 2]`} {
		c := content(t, Local, data)
		_, err := Plan(c, Change{Path: path(t, "a"), Op: OpSet, Value: json.RawMessage(`1`)})
		if !errors.Is(err, ErrNotJSON) && !errors.Is(err, ErrNotObject) {
			t.Fatalf("%q: %v", data, err)
		}
		if logx.CodeOf(err) == "" {
			t.Fatalf("%q: no reason code on %v", data, err)
		}
		b, _ := os.ReadFile(c.File.Path)
		if string(b) != data {
			t.Fatalf("file changed to %q", b)
		}
	}
}

func TestManagedSettingsAreNeverWritten(t *testing.T) {
	c := content(t, Managed, `{}`)
	_, err := Plan(c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"x"`)})
	if !errors.Is(err, ErrManaged) || logx.CodeOf(err) != "settings_managed" {
		t.Fatalf("managed plan: %v (%s)", err, logx.CodeOf(err))
	}
	if _, err := Plan(content(t, Service, `{}`), Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"x"`)}); !errors.Is(err, ErrNotTarget) {
		t.Fatalf("service settings file plan: %v", err)
	}
}

func TestAnAutoOrBypassDefaultModeOutsideTheUserSettingsIsMarkedWithoutEffect(t *testing.T) {
	for _, mode := range []string{"auto", "bypassPermissions"} {
		raw := json.RawMessage(`"` + mode + `"`)
		w := plan(t, content(t, Shared, `{}`), Change{Path: path(t, "permissions.defaultMode"), Op: OpSet, Value: raw})
		if w.NoEffect == "" {
			t.Fatalf("%s in a shared file: no mark", mode)
		}
		w = plan(t, content(t, User, `{}`), Change{Path: path(t, "permissions.defaultMode"), Op: OpSet, Value: raw})
		if w.NoEffect != "" {
			t.Fatalf("%s in the user settings marked: %s", mode, w.NoEffect)
		}
	}
	w := plan(t, content(t, Local, `{}`), Change{Path: path(t, "permissions.defaultMode"), Op: OpSet, Value: json.RawMessage(`"acceptEdits"`)})
	if w.NoEffect != "" {
		t.Fatalf("acceptEdits marked: %s", w.NoEffect)
	}
}

func TestThePlanShowsTheExactDifference(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	// The changed lines with their context, without the headers of a
	// unified difference: the file is named once beside them.
	want := " {\n-  \"model\": \"opus\",\n+  \"model\": \"sonnet\",\n   \"permissions\": {\n     \"allow\": [\n"
	if w.Diff != want {
		t.Fatalf("diff\n%s\nwant\n%s", w.Diff, want)
	}
	created := plan(t, content(t, Local, "\x00missing"), Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"x"`)})
	if created.Diff != "+{\n+  \"model\": \"x\"\n+}\n" {
		t.Fatalf("diff of a new file\n%s", created.Diff)
	}
}

func TestApplyKeepsOtherKeysChangedSinceThePlan(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	edited := strings.Replace(userFile, `"A": "1"`, `"A": "2"`, 1)
	writeFile(t, c.File.Path, edited)
	if got := apply(t, w); got != strings.Replace(edited, `"opus"`, `"sonnet"`, 1) {
		t.Fatalf("file\n%s", got)
	}
}

func TestApplyRefusesWhenTheValueChangedSinceThePlan(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	edited := strings.Replace(userFile, `"opus"`, `"haiku"`, 1)
	writeFile(t, c.File.Path, edited)
	err := Apply(context.Background(), clocktest.New(t0), nil, w)
	if !errors.Is(err, ErrStale) || logx.CodeOf(err) != "settings_value_changed" {
		t.Fatalf("apply: %v", err)
	}
	if b, _ := os.ReadFile(c.File.Path); string(b) != edited {
		t.Fatalf("file changed: %s", b)
	}
}

// Another writer can replace the file right after nestbox's write and keep
// nestbox's value (a hand edit of another key, Claude Code saving its own
// state); the write is tried again on that file and finds the key already
// holding the value written: the write is done, not stale.
func TestApplyIsDoneWhenTheKeyAlreadyHoldsTheValueWritten(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	edited := strings.Replace(strings.Replace(userFile, `"opus"`, `"sonnet"`, 1), `"A": "1"`, `"A": "2"`, 1)
	writeFile(t, c.File.Path, edited)
	if got := apply(t, w); got != edited {
		t.Fatalf("file\n%s", got)
	}
	r := plan(t, content(t, User, `{"model": "opus"}`), Change{Path: path(t, "model"), Op: OpRemove})
	writeFile(t, r.File.Path, `{"theme": "dark"}`)
	if got := apply(t, r); got != `{"theme": "dark"}` {
		t.Fatalf("file after a removal %s", got)
	}
}

func TestApplyThatFindsTheValueAlreadyThereDoesNotLogAWrite(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	writeFile(t, c.File.Path, strings.Replace(userFile, `"opus"`, `"sonnet"`, 1))
	sink := &logtest.Sink{}
	clk := clocktest.New(t0)
	if err := Apply(context.Background(), clk, logx.New(sink, clk, nil, "changes"), w); err != nil {
		t.Fatal(err)
	}
	recs := sink.Find("changes", "settings_write", "", "")
	if len(recs) != 1 || recs[0].Msg == "Claude Code setting written" || recs[0].Attr("key") != "model" {
		t.Fatalf("records %+v", sink.Records())
	}
}

func TestApplyRefusesAFileThatStoppedParsing(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	writeFile(t, c.File.Path, `{"model": `)
	err := Apply(context.Background(), clocktest.New(t0), nil, w)
	if !errors.Is(err, fsx.ErrNotJSON) || !errors.Is(err, ErrNotJSON) {
		t.Fatalf("apply: %v", err)
	}
	if b, _ := os.ReadFile(c.File.Path); string(b) != `{"model": ` {
		t.Fatalf("file changed: %s", b)
	}
}

func TestApplyKeepsTheFilesPermissionsAndLogsTheWrite(t *testing.T) {
	c := content(t, User, userFile)
	if err := os.Chmod(c.File.Path, 0o600); err != nil {
		t.Fatal(err)
	}
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	sink := &logtest.Sink{}
	clk := clocktest.New(t0)
	if err := Apply(context.Background(), clk, logx.New(sink, clk, nil, "changes"), w); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(c.File.Path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	recs := sink.Find("changes", "settings_write", "", "")
	if len(recs) != 1 || recs[0].Attr("file") != c.File.Path || recs[0].Attr("key") != "model" {
		t.Fatalf("records %+v", sink.Records())
	}
}

func TestTheRecordKeepsFileKeyPathValueBeforeAndValueWritten(t *testing.T) {
	c := content(t, User, userFile)
	r := plan(t, c, Change{Path: path(t, "env.B"), Op: OpSet, Value: json.RawMessage(`"2"`)}).Record()
	if r.File != c.File.Path || r.Path.String() != "env.B" || r.Before.Present || string(r.Written.Raw) != `"2"` {
		t.Fatalf("record %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Record
	if err := json.Unmarshal(data, &back); err != nil || !back.Written.Equal(r.Written) || back.Before.Present || back.Path.String() != "env.B" {
		t.Fatalf("record round trip %s: %+v %v", data, back, err)
	}
}

func TestRevertWritesTheValueBeforeBackWhenTheWrittenValueIsStillThere(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	apply(t, w)
	rv, err := Revert(mustRead(t, c.File), w.Record())
	if err != nil || rv.Changed {
		t.Fatalf("revert %+v %v", rv, err)
	}
	if got := apply(t, rv.Write); got != userFile {
		t.Fatalf("after revert\n%s", got)
	}
	w = plan(t, mustRead(t, c.File), Change{Path: path(t, "env.B"), Op: OpSet, Value: json.RawMessage(`"2"`)})
	apply(t, w)
	rv, err = Revert(mustRead(t, c.File), w.Record())
	if err != nil || rv.Write.Op != OpRemove {
		t.Fatalf("revert of an added key %+v %v", rv, err)
	}
	if got := apply(t, rv.Write); got != userFile {
		t.Fatalf("after revert of an added key\n%s", got)
	}
}

func TestRevertShowsBothValuesWhenTheValueChangedSince(t *testing.T) {
	c := content(t, User, userFile)
	w := plan(t, c, Change{Path: path(t, "model"), Op: OpSet, Value: json.RawMessage(`"sonnet"`)})
	apply(t, w)
	writeFile(t, c.File.Path, strings.Replace(userFile, `"opus"`, `"haiku"`, 1))
	rv, err := Revert(mustRead(t, c.File), w.Record())
	if err != nil || !rv.Changed || string(rv.Present.Raw) != `"haiku"` || string(rv.Write.After.Raw) != `"opus"` {
		t.Fatalf("revert %+v %v", rv, err)
	}
	if got := apply(t, rv.Write); got != userFile {
		t.Fatalf("after choosing the recorded value\n%s", got)
	}
	if _, err := Revert(mustRead(t, c.File), w.Record()); !errors.Is(err, ErrNoChange) {
		t.Fatalf("revert when the value before is already there: %v", err)
	}
	other := content(t, User, userFile)
	if _, err := Revert(other, w.Record()); !errors.Is(err, ErrWrongFile) {
		t.Fatalf("revert against another file: %v", err)
	}
}

func TestBlockedFindsTheBlacklistEntryCoveringAKeyPath(t *testing.T) {
	list := []string{"permissions.defaultMode", "env", "enabledPlugins.x@my.market"}
	cases := []struct {
		key  string
		want string
	}{
		{"permissions.defaultMode", "permissions.defaultMode"},
		{"permissions", "permissions.defaultMode"},
		{"env.PATH", "env"},
		{"permissions.allow", ""},
		{"environment", ""},
		{`enabledPlugins."x@my.market"`, "enabledPlugins.x@my.market"},
		{"enabledPlugins", "enabledPlugins.x@my.market"},
		{`enabledPlugins."y@my.market"`, ""},
	}
	for _, tc := range cases {
		got, ok := Blocked(path(t, tc.key), list)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q %v, want %q", tc.key, got, ok, tc.want)
		}
	}
}

func mustRead(t *testing.T, f File) Content {
	t.Helper()
	c, err := Read(f)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStringsWithEscapesAndBracesAndTabIndentationAreHandled(t *testing.T) {
	data := "{\n\t\"we\\\"ird}\": \"a ] } , \\\\\",\n\t\"hooks\": {\n\t\t\"x\": [1, {\"y\": \"}\"}]\n\t}\n}\n"
	c := content(t, Local, data)
	if v, err := c.Get(Path{"we\"ird}"}); err != nil || string(v.Raw) != `"a ] } , \\"` {
		t.Fatalf("value %s %v", v.Raw, err)
	}
	got := apply(t, plan(t, c, Change{Path: path(t, "env.K"), Op: OpSet, Value: json.RawMessage(`"<v>"`)}))
	want := strings.Replace(data, "\t}\n}\n", "\t},\n\t\"env\": {\n\t\t\"K\": \"<v>\"\n\t}\n}\n", 1)
	if got != want {
		t.Fatalf("file\n%q\nwant\n%q", got, want)
	}
	got = apply(t, plan(t, mustRead(t, c.File), Change{Path: path(t, "hooks.x"), Op: OpAddItem, Items: []json.RawMessage{json.RawMessage(`"z"`)}}))
	want = strings.Replace(want, `[1, {"y": "}"}]`, `[1, {"y": "}"}, "z"]`, 1)
	if got != want {
		t.Fatalf("file\n%q\nwant\n%q", got, want)
	}
}
