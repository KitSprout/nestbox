package manifest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
)

func TestAManifestMayHaveOnlyMessagesAndWhatIsNotBuiltYetRefusesIt(t *testing.T) {
	var head = extdir.Head("nightly", "1.0.0", "b")
	m, err := manifest.Parse([]byte(head+`, "messages": {"send": "the result of each backup"}}`), "0.4.0")
	if err != nil || m.Messages == nil || m.Messages.Send != "the result of each backup" || len(m.Commands) != 0 {
		t.Fatalf("only messages: %+v %v", m, err)
	}
	for name, c := range map[string][2]string{
		"no send":            {`, "messages": {}}`, "messages has neither send"},
		"not an object":      {`, "messages": "all"}`, "messages must be an object"},
		"a later capability": {`, "messages": {"send": "x", "stream": true}}`, `the field "stream" of messages is not known`},
		"events":             {`, "messages": {"subscribe": [{"kind": "event", "code": "folder_down", "run": ["./x.sh"]}]}}`, "nestbox's events, which is reserved"},
		"copies":             {`, "messages": {"subscribe": [{"kind": "message", "folders": true, "run": ["./x.sh"]}]}}`, "copies of the folders' messages, which is reserved"},
		"another kind":       {`, "messages": {"subscribe": [{"kind": "result", "run": ["./x.sh"]}]}}`, `is message, reply, status or state, not "result"`},
		"nothing run":        {`, "messages": {"subscribe": [{"kind": "reply"}]}}`, "has no run"},
		"a sender of status": {`, "messages": {"subscribe": [{"kind": "status", "from": "web", "run": ["./x.sh"]}]}}`, "from and label do not go with the kind status"},
		"a bad timeout":      {`, "messages": {"subscribe": [{"kind": "reply", "run": ["./x.sh"], "timeout": "soon"}]}}`, "must be a duration"},
		"nothing at all":     {`}`, "there is no command, no messages, no report and no service"},
	} {
		if _, err := manifest.Parse([]byte(head+c[0]), "0.4.0"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWhatAnExtensionTakesIsReadWithItsEntriesInOrderAndAProgramThatIsMissingIsFound(t *testing.T) {
	dir := t.TempDir()
	var manifestText = extdir.Head("ci", "1.0.0", "b") + `, "messages": {"subscribe": [
		{"kind": "message", "label": "deploy", "run": ["./deploy.sh", "now"], "timeout": "30s"},
		{"kind": "message", "from": ["web", "box/docs/1"], "run": ["./take.sh"]},
		{"kind": "status", "run": ["./take.sh"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "take.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := manifest.Check(dir, manifest.ThisHost("0.4.0"))
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "deploy.sh is missing") {
		t.Fatalf("problems: %q", r.Problems)
	}
	takes := r.Manifest.Messages.Subscribe
	for _, c := range []struct {
		kind    string
		senders []string
		labels  []string
		run     string
	}{
		{manifest.TakesMessage, []string{"web", "box/web/2"}, []string{"deploy"}, "./deploy.sh"},
		{manifest.TakesMessage, []string{"web", "box/web/2"}, nil, "./take.sh"},
		{manifest.TakesMessage, []string{"docs", "box/docs/1"}, nil, "./take.sh"},
		{manifest.TakesMessage, []string{"docs", "box/docs/2"}, nil, ""},
		{manifest.TakesReply, []string{"web"}, nil, ""},
		{manifest.TakesStatus, nil, nil, "./take.sh"},
	} {
		got, ok := manifest.TakeFor(takes, manifest.Thing{Kind: c.kind, Senders: c.senders, Labels: c.labels})
		if ok != (c.run != "") || ok && got.Run[0] != c.run {
			t.Errorf("%+v: %+v %v", c, got, ok)
		}
	}
	if takes[0].Limit() != 30*time.Second || takes[1].Limit() != manifest.ItemTimeout {
		t.Errorf("limits: %s %s", takes[0].Limit(), takes[1].Limit())
	}
	if s := manifest.What(takes); s != "messages labelled deploy, and messages from web or box/docs/1" {
		t.Errorf("what it takes: %q", s)
	}
	if p := strings.Join(r.Manifest.Programs(), " "); p != "deploy.sh take.sh" {
		t.Errorf("programs: %q", p)
	}
}

func TestASecretIsATextWithoutDefaultOrChoices(t *testing.T) {
	for more, ok := range map[string]bool{
		``:                        true,
		`, "optional": true`:      true,
		`, "default": "x"`:        false,
		`, "choices": ["a", "b"]`: false,
		`, "type": "number"`:      false,
		`, "type": "path"`:        false,
	} {
		_, err := manifest.Parse([]byte(extdir.Head("cc", "1.0.0", "b")+`,
			"settings": [{"key": "k", "ask": "k", "secret": true`+more+`}],
			"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`), "0.3.0")
		if (err == nil) != ok {
			t.Errorf("%s: %v", more, err)
		}
	}
}

func TestBindNamesWhatIsWrong(t *testing.T) {
	c := manifest.Command{Args: []manifest.Arg{{Name: "n", Type: manifest.TypeNumber}, {Name: "how", Type: manifest.TypeText, Choices: []string{"a", "b"}, Optional: true}},
		Flags: []manifest.Flag{{Name: "folder", Type: manifest.TypeText}, {Name: "until", Type: manifest.TypeText}}}
	for _, b := range []struct {
		flags map[string]string
		args  []string
		want  string
	}{
		{nil, nil, "missing <n>"},
		{nil, []string{"x"}, `<n>: "x" is not a number`},
		{nil, []string{"1", "c"}, `<how>: "c" is none of a, b`},
		{nil, []string{"1", "a", "b"}, `unexpected argument "b"`},
		{map[string]string{"folder": "shop"}, []string{"1"}, `option --folder: no folder named "shop"`},
		{map[string]string{"until": "soon"}, []string{"1"}, `option --until: "soon" is not a time`},
		{map[string]string{"x": ""}, []string{"1"}, "unknown option --x"},
		{map[string]string{"y": "", "x": ""}, []string{"1"}, "unknown option --x"}, // the first by name, each time
	} {
		if _, err := c.Bind(b.flags, b.args, manifest.Places{Folders: []string{"web"}}); err == nil || !strings.HasPrefix(err.Error(), b.want) {
			t.Errorf("%v %v: %v, want %s", b.flags, b.args, err, b.want)
		}
	}
	for text, want := range map[string]string{"3h": "2026-12-20T09:00:00Z", "2w": "2026-12-06T12:00:00Z", "2026-12-01": "2026-11-30T16:00:00Z",
		"2026-12-01 18:00": "2026-12-01T10:00:00Z", "2026-12-01 18:00:30": "2026-12-01T10:00:30Z",
		"2026-12-01T18:00:30": "2026-12-01T10:00:30Z", "2026-12-01T18:00:00+01:00": "2026-12-01T17:00:00Z"} {
		v, err := c.Bind(map[string]string{"until": text}, []string{"1"}, manifest.Places{Now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), Zone: time.FixedZone("", 8*3600)})
		if err != nil || v.Flags["until"] != want {
			t.Errorf("%s is %s (%v), want %s", text, v.Flags["until"], err, want)
		}
	}
}

func TestRowsOfBothFormats(t *testing.T) {
	cols := []manifest.Column{{Field: "name", As: manifest.AsText}, {Field: "size", As: manifest.AsBytes}, {Field: "at", As: manifest.AsTime}}
	want := `[{"at":"2026-12-20T01:00:00Z","name":"a b","size":12},{"at":null,"name":"","size":null}]`
	for _, c := range []struct {
		o  manifest.Output
		in string
	}{
		{manifest.Output{Format: manifest.FormatTab, Columns: cols}, "a b\t12\t2026-12-20T09:00:00+08:00\n\t\t\n"},
		{manifest.Output{Format: manifest.FormatTab, Columns: cols}, "a b\t12\t2026-12-20T09:00:00+08:00\n\t \t  \n"}, // only spaces: empty too
		{manifest.Output{Format: manifest.FormatJSON, Columns: cols}, `[{"name":"a b","size":12,"at":"2026-12-20T09:00:00+08:00","more":1},{"name":"","size":null}]`},
		{manifest.Output{Format: manifest.FormatJSON, Rows: "items", Columns: cols}, `{"items":[{"name":"a b","size":12,"at":"2026-12-20T01:00:00Z"},{"name":""}]}`},
	} {
		rows, err := c.o.Read([]byte(c.in))
		if b, _ := json.Marshal(rows); err != nil || string(b) != want {
			t.Errorf("%s: %s %v", c.in, b, err)
		}
	}
	for in, want := range map[string]string{"a\t1\n": "line 1 has 2 values, not 3", "a\t1\t\nb\tx\t\n": `line 2, size: "x" is not a number`,
		"a\t1.5\t": `line 1, size: "1.5" is not a whole number`, "a\t1\tnow": `line 1, at: "now" is not a time`} {
		if _, err := (&manifest.Output{Format: manifest.FormatTab, Columns: cols}).Read([]byte(in)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %s", in, err, want)
		}
	}
	if _, err := (&manifest.Output{Format: manifest.FormatTab, Columns: []manifest.Column{{Field: "n", As: manifest.AsNumber}}}).Read([]byte("null\n")); err == nil ||
		err.Error() != `line 1, n: "null" is not a number` {
		t.Errorf("null in a number column: %v", err)
	}
	for in, want := range map[string]string{"{}": "it is not a JSON array", "null": "it is not a JSON array", "no": "it is not a JSON array",
		`[{"size":"12"}]`: "row 1, size", `[null]`: "row 1 is null", `[{"name":{}}]`: "row 1, name"} {
		if _, err := (&manifest.Output{Format: manifest.FormatJSON, Columns: cols}).Read([]byte(in)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %s", in, err, want)
		}
	}
	if rows, err := (&manifest.Output{Format: manifest.FormatJSON, Columns: cols}).Read(nil); err != nil || len(rows) != 0 {
		t.Errorf("no output: %v %v", rows, err)
	}
}

func TestABriefIsCapitalisedWhateverItsFirstLetter(t *testing.T) {
	for in, want := range map[string]string{"list notes": "List notes", "\u8a18\u9304": "\u8a18\u9304",
		"\u00e9t\u00e9": "\u00c9t\u00e9", "": ""} {
		if got := manifest.Capital(in); got != want {
			t.Errorf("Capital(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNullIsNoValueOfAList(t *testing.T) {
	c := manifest.Command{Name: "add", Args: []manifest.Arg{{Name: "words", Brief: "text", Many: true}}}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", null]}`)); err == nil {
		t.Errorf("taken as %q", args)
	}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", 2]}`)); err != nil || len(args) != 2 || args[1] != "2" {
		t.Errorf("%q %v", args, err)
	}
}
