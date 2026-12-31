package manifest

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
)

// sample reads a manifest of testdata/manifests/<number>.
func sample(t *testing.T, number int, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "manifests", strconv.Itoa(number), name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// samples are the names of the samples of a number.
func samples(t *testing.T, number int) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("testdata", "manifests", strconv.Itoa(number), "*.json"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	return out
}

// built has the parser run what it does not run yet, for tests that look at what
// it read.
func built(t *testing.T) {
	was := slices.Clone(capabilities)
	for i := range capabilities {
		capabilities[i].waits = nil
	}
	t.Cleanup(func() { copy(capabilities, was) })
}

func TestTheSamplesOfEveryServedNumberAreRead(t *testing.T) {
	built(t)
	for n := lowestInterface; n <= Interface+1; n++ {
		names := samples(t, n)
		if served(n) != (len(names) > 0) {
			t.Errorf("interface %d: served %v, with %d samples", n, served(n), len(names))
		}
		for _, name := range names {
			if m, err := Parse(sample(t, n, name), "0.5.0"); err != nil {
				t.Errorf("%d/%s: %v", n, name, err)
			} else if m.Interface != n || len(m.Notes) > 0 {
				t.Errorf("%d/%s: read as interface %d, with the notes %q", n, name, m.Interface, m.Notes)
			}
		}
	}
}

// Each capability has a sample of its name, and the samples together have every
// field of every part.
func TestEveryCapabilityAndEveryFieldHasASample(t *testing.T) {
	built(t)
	if len(capabilities) != len(Capabilities) {
		t.Fatalf("%d capabilities are declared and %d are read", len(Capabilities), len(capabilities))
	}
	for i, c := range Capabilities {
		if capabilities[i].of.Name != c.Name {
			t.Errorf("%s is read in the place of %s", capabilities[i].of.Name, c.Name)
		}
		m, err := Parse(sample(t, Interface, c.Name), "0.5.0")
		if err != nil || !capabilities[i].has(m) {
			t.Errorf("the sample %s.json has no %s: %v", c.Name, c.Name, err)
		}
		if part(c.Name).Doc == "" || !slices.Contains(part("").Names(), c.Name) {
			t.Errorf("%s is no part of the manifest", c.Name)
		}
	}
	used := map[string]bool{}
	for _, name := range samples(t, Interface) {
		var top any
		if err := json.Unmarshal(sample(t, Interface, name), &top); err != nil {
			t.Fatal(err)
		}
		eachObject(top, "", func(at string, o map[string]any) {
			for k := range o {
				used[at+"/"+k] = true
			}
		})
	}
	for _, p := range Parts {
		for _, f := range p.Fields {
			if !used[p.Name+"/"+f.Name] {
				t.Errorf("no sample has the field %q of %q", f.Name, p.Name)
			}
		}
	}
}

// eachObject calls do for every object of a manifest that is one of its parts,
// with the part's name.
func eachObject(v any, at string, do func(at string, o map[string]any)) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			eachObject(one, at, do)
		}
	case map[string]any:
		if part(at).Doc == "" {
			return
		}
		do(at, v)
		for _, k := range slices.Sorted(maps.Keys(v)) {
			eachObject(v[k], strings.TrimPrefix(at+"."+k, "."), do)
		}
	}
}

// Every field of every part is held against the declaration: one that is
// required and missing, one of a wrong form and one that is not known are each
// told with the field's name, and none passes.
func TestEveryFieldMissingWrongOrUnknownIsTold(t *testing.T) {
	built(t)
	tried := 0
	for _, name := range samples(t, Interface) {
		text := sample(t, Interface, name)
		var top any
		_ = json.Unmarshal(text, &top)
		// places are the objects by their order in eachObject.
		var places []string
		eachObject(top, "", func(at string, _ map[string]any) { places = append(places, at) })
		// try changes the object numbered i of a fresh copy and gives what is told.
		try := func(i int, change func(o map[string]any)) string {
			tried++
			var v any
			_ = json.Unmarshal(text, &v)
			n := 0
			eachObject(v, "", func(_ string, o map[string]any) {
				if n == i {
					change(o)
				}
				n++
			})
			if n == 0 {
				t.Fatal("nothing was changed")
			}
			b, _ := json.Marshal(v)
			m, err := Parse(b, "0.5.0")
			if err != nil {
				return err.Error()
			}
			for _, c := range m.Commands {
				if c.Disabled != "" {
					return c.Disabled
				}
			}
			return ""
		}
		for i, at := range places {
			p := part(at)
			optional := func(string) bool { return false }
			if name == "optional" { // what is wrong inside a capability it can do without is told all the same
				optional = func(string) bool { return at != "" && at != "commands" }
			}
			for _, f := range p.Fields {
				if told := try(i, func(o map[string]any) { delete(o, f.Name) }); f.Required && !strings.Contains(told, f.Name) && !strings.Contains(told, singular(f.Name)) &&
					!(f.Name == "name" && at == "commands" && strings.Contains(told, "a command without a name")) {
					t.Errorf("%s: %q without %s: %q", name, at, f.Name, told)
				}
				for _, wrong := range []any{nil, map[string]any{"a": 1}, []any{map[string]any{}}, -1.5} {
					if f.Name == "default" && wrong == -1.5 {
						continue // a number is a default of a text too
					}
					told := try(i, func(o map[string]any) { o[f.Name] = wrong })
					if _, ok := wrong.(map[string]any); told == "" && ok && name == "optional" && (at == "" || optional(at)) {
						continue // an object with an unknown field, in a capability it can do without
					}
					if told == "" || !strings.Contains(told, f.Name) && !strings.Contains(told, singular(f.Name)) {
						t.Errorf("%s: %s of %q as %v: %q", name, f.Name, at, wrong, told)
					}
				}
			}
			if told := try(i, func(o map[string]any) { o["zebra"] = 1 }); !optional(at) && !strings.Contains(told, `"zebra"`) && !strings.Contains(told, "needs.zebra") {
				t.Errorf("%s: an unknown field of %q: %q", name, at, told)
			}
			if told := try(i, func(o map[string]any) { o["x-zebra"] = 1 }); told != "" {
				t.Errorf("%s: a note of the author's in %q: %q", name, at, told)
			}
		}
	}
	if tried < 1000 {
		t.Errorf("only %d manifests were tried", tried)
	}
}

// singular is what a problem calls one member of a list.
func singular(field string) string {
	switch field {
	case "commands", "settings", "args", "flags", "columns":
		return map[string]string{"commands": "command", "settings": "setting", "args": "argument", "flags": "option", "columns": "column"}[field]
	case "choices":
		return "choice"
	case "key":
		return "name of at most"
	case "schemes", "subscribe":
		return "entry 1"
	}
	return field
}

func two(rest string) string {
	return `{"interface": 2, "name": "notes", "version": "1.0.0", "brief": "b"` + rest + `}`
}

func TestWhatInterface2Refuses(t *testing.T) {
	const command = `, "commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}]`
	take := func(entry string) string { return `, "messages": {"send": "news", "subscribe": [` + entry + `]}` }
	inbox := func(rest string) string {
		return take(`{"kind": "message"}, {"kind": "reply"}`) + `, "inbox": {` + rest + `}`
	}
	scheme := func(s string) string { return inbox(`"schemes": [` + s + `]`) }
	for _, c := range []struct{ name, rest, want string }{
		{"nothing", ``, "there is no command, no service, no messages, no report and no fetch"},
		{"only health", `, "health": {"run": ["sh"]}`, "there is no command, no service"},
		{"open beside page", `, "commands": [{"name": "open", "kind": "change", "brief": "b", "run": ["sh"]}], "page": {"url": "http://localhost/"}`, `command "open": open is nestbox's own word`},
		{"an unknown capability", command + `, "calendar": {}`, `the field "calendar" is not known`},
		{"compiled programs", command + `, "bin": []`, `the field "bin" is not known`},
		{"fetch without send", `, "messages": {"subscribe": [{"kind": "message"}]}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, "fetch needs messages.send"},
		{"fetch alone", `, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, "fetch needs messages.send"},
		{"a short interval", `, "messages": {"send": "s"}, "fetch": {"timing": {"every": "4m59s"}, "run": ["sh"]}`, "timing of fetch: the shortest interval is 5m"},
		{"a time of day", `, "messages": {"send": "s"}, "fetch": {"timing": {"at": "09:00"}, "run": ["sh"]}`, `timing of fetch: the field "at" is not taken here (the fields are every, catch_up)`},
		{"report without run", `, "report": {"every": "1h"}, "service": {"run": ["sh"]}`, "report has no run"},
		{"a report too often", `, "report": {"every": "1m", "run": ["sh"]}`, "every of report: the shortest interval is 5m"},
		{"page without url", `, "page": {}, "service": {"run": ["sh"]}`, "page has no url"},
		{"page alone", command + `, "page": {}`, "page has no url"},
		{"health beside a channel", `, "health": {"run": ["sh"]}, "service": {"run": ["sh"], "channel": "stdio"}`, "health does not go with a service that has a channel"},
		{"a channel of another kind", `, "service": {"run": ["sh"], "channel": "socket"}`, `the channel "socket" of service is not known`},
		{"no window", `, "service": {"run": ["sh"], "channel": "stdio", "window": 0}`, "window of service must be a whole number from 1 to 32"},
		{"a wide window", `, "service": {"run": ["sh"], "channel": "stdio", "window": 33}`, "from 1 to 32"},
		{"half a window", `, "service": {"run": ["sh"], "channel": "stdio", "window": 1.5}`, "from 1 to 32"},
		{"without in two lines", `, "service": {"run": ["sh"], "without": "a\nb"}`, "without of service must be one line"},
		{"without empty", `, "service": {"run": ["sh"], "without": " "}`, "without of service must not be empty"},
		{"a placeholder in run", `, "service": {"run": ["sh", "{settings.port}"]}`, "{settings.port} in run of service is not known"},
		{"another address", command + `, "page": {"url": "file:///etc/x"}`, "is not an address"},
		{"an address of no host", command + `, "page": {"url": "http://:{settings.port}/"}, "settings": [{"key": "port", "ask": "P"}]`, "is not an address"},
		{"a password in it", command + `, "page": {"url": "http://dana:x@localhost/"}`, "without a name or a password in it"},
		{"a space after a setting", command + `, "page": {"url": "{settings.a} b"}, "settings": [{"key": "a", "ask": "A"}]`, "is not an address"},
		{"a brace that does not end", command + `, "page": {"url": "http://localhost/{settings.a"}, "settings": [{"key": "a", "ask": "A"}]`, "is not an address"},
		{"an unknown setting in it", command + `, "page": {"url": "http://localhost:{settings.port}/"}`, `names the setting "port", which the manifest does not have`},
		{"a secret in it", command + `, "page": {"url": "http://localhost/{settings.key}"}, "settings": [{"key": "key", "ask": "K", "secret": true}]`, `names the setting "key", which is a secret`},

		{"messages with neither", `, "messages": {}`, "messages has neither send"},
		{"messages of two lines", `, "messages": {"send": "a\nb"}`, "send of messages must be one line"},
		{"no kind", take(`{"run": ["sh"]}`), "entry 1 of messages.subscribe has no kind"},
		{"another kind", take(`{"kind": "result"}`), `the kind "result" of entry 1 of messages.subscribe is not known`},
		{"the kind of before", take(`{"kind": "status", "run": ["sh"]}`), `the kind "status" of entry 1 of messages.subscribe is one of interface 1`},
		{"an event without code", take(`{"kind": "event", "run": ["sh"]}`), "entry 1 of messages.subscribe has no code"},
		{"an empty list of codes", take(`{"kind": "event", "code": []}`), "code of entry 1 of messages.subscribe must not be empty"},
		{"an unknown code", take(`{"kind": "message"}, {"kind": "event", "code": ["folder_down", "coffee_empty"]}`), `the event code "coffee_empty" of entry 2 of messages.subscribe is not known`},
		{"a code that records", take(`{"kind": "event", "code": "folder_recovered"}`), "folder_recovered only records what happened and is not taken; the end of folder_down says the same: code folder_down with state closed"},
		{"another that records", take(`{"kind": "event", "code": "change_refused"}`), "change_refused only records what happened and is not taken; the codes that are: account_changed, "},
		{"an event's state", take(`{"kind": "event", "code": "folder_down", "state": "read"}`), `the state "read" of entry 1 of messages.subscribe is not known`},
		{"a message's state", take(`{"kind": "state", "state": ["read", "open"]}`), `the state "open" of entry 1 of messages.subscribe is not known`},
		{"no state", take(`{"kind": "state", "state": []}`), "state of entry 1 of messages.subscribe must not be empty"},
		{"a state of a message's entry", take(`{"kind": "message", "state": "read"}`), "state goes with the kind state or event, not with message"},
		{"a code of a state", take(`{"kind": "state", "code": "folder_down"}`), "code goes with the kind event, not with state"},
		{"a sender of an event", take(`{"kind": "event", "code": "folder_down", "from": "docs"}`), "from goes with the kind message or reply, not with event"},
		{"a label of a state", take(`{"kind": "state", "label": "a"}`), "label goes with the kind message or reply, not with state"},
		{"folders", take(`{"kind": "message", "folders": ["docs"]}`), `the field "folders" of entry 1 of messages.subscribe is not known`},
		{"no time", take(`{"kind": "message", "run": ["sh"], "timeout": "0s"}`), "the timeout of entry 1 of messages.subscribe must be a duration"},

		{"inbox alone", command + `, "inbox": {"schemes": [{"scheme": "person", "names": ["person", "people"]}]}`, "inbox needs an entry of the kind message"},
		{"inbox without replies", take(`{"kind": "message"}`) + `, "inbox": {"schemes": [{"scheme": "person", "names": ["person", "people"]}]}`, "inbox needs an entry of the kind reply"},
		{"the inbox of before", inbox(`"kinds": ["person"]`), `the field "kinds" of inbox is not known`},
		{"no schemes", inbox(`"max_text_kb": 3`), "inbox.schemes is missing"},
		{"an empty list of schemes", scheme(``), "inbox.schemes is missing"},
		{"nestbox's own scheme", scheme(`{"scheme": "folder", "names": ["place", "places"]}`), "the scheme folder is nestbox's own"},
		{"a scheme's form", scheme(`{"scheme": "Person", "names": ["person", "people"]}`), `"Person" is not a scheme`},
		{"a scheme twice", scheme(`{"scheme": "team", "names": ["team", "teams"]}, {"scheme": "team", "names": ["team", "teams"]}`), `the scheme "team" twice`},
		{"folders of people", scheme(`{"scheme": "person", "names": ["person", "people"], "folders": true}`), "folders is for the scheme host alone"},
		{"one name", scheme(`{"scheme": "person", "names": ["person"]}`), "names of entry 1 of inbox.schemes must be"},
		{"a long name", scheme(`{"scheme": "person", "names": ["a person far away", "people"]}`), "names of entry 1 of inbox.schemes must be"},
		{"no text", inbox(`"max_text_kb": 0, "schemes": [{"scheme": "person", "names": ["person", "people"]}]`), "inbox.max_text_kb must be a whole number"},
		{"another field of a sender", inbox(`"sender": ["title", "age"], "schemes": [{"scheme": "person", "names": ["person", "people"]}]`), `the field "age" in inbox.sender is not known`},

		{"optional as a text", command + `, "optional": "fetch"`, "optional must be a list"},
		{"a wrong capability it can do without", command + `, "optional": ["health"], "health": {}`, "health has no run"},
		{"nothing left", `, "optional": ["report"], "report": {"every": "1h", "run": ["sh"], "as": "table"}`, "nothing is left of it"},
	} {
		_, err := Parse([]byte(two(c.rest)), "0.5.0")
		var me *ManifestError
		if !errors.As(err, &me) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		} else if len(me.Problems) > 1 && c.name != "the inbox of before" {
			t.Errorf("%s: more than one problem: %q", c.name, me.Problems)
		}
	}
}

// What is wrong between two capabilities is told beside what is wrong elsewhere;
// one that is wrong by itself is not judged twice.
func TestEveryProblemIsToldAtOnce(t *testing.T) {
	_, err := Parse([]byte(two(`, "zebra": 1, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}, "report": {"every": "1h", "run": 3}`)), "0.5.0")
	var me *ManifestError
	if !errors.As(err, &me) || !me.Rests || len(me.Problems) != 3 || !strings.Contains(me.Problems[0], "zebra") ||
		!strings.Contains(me.Problems[1], "report has no run") || !strings.Contains(me.Problems[2], "fetch needs messages.send") {
		t.Errorf("%v", err)
	}
	if _, err = Parse([]byte(extdir.Head("notes", "1.0.0", "b")+`, "docs": 1}`), "0.5.0"); !errors.As(err, &me) || me.Rests {
		t.Errorf("interface 1: %+v", me)
	}
	for _, more := range []string{`, "zebra": 1`, `, "needs": {"nestbox": "0.6.0"}`} {
		if _, err = Parse([]byte(extdir.Head("notes", "1.0.0", "b")+more+`}`), "0.5.0"); !errors.As(err, &me) || !me.Rests {
			t.Errorf("interface 1 for a newer nestbox%s: %+v", more, me)
		}
	}
	if _, err = Parse([]byte(`{"interface": 7}`), "0.5.0"); !errors.As(err, &me) || !me.Rests {
		t.Errorf("one that is not served: %+v", me)
	}
}

func TestWhatInterface2Takes(t *testing.T) {
	built(t)
	for _, c := range []struct {
		name, rest string
		right      func(m *Manifest) bool
	}{
		{"an event opens unless it says otherwise", `, "messages": {"subscribe": [{"kind": "event", "code": "folder_down"}]}`,
			func(m *Manifest) bool { return slices.Equal(m.Messages.Subscribe[0].State, []string{"open"}) }},
		{"a state without a choice is every state", `, "messages": {"subscribe": [{"kind": "state"}]}`,
			func(m *Manifest) bool { return m.Messages.Subscribe[0].State == nil }},
		{"a channel has a window of 1", `, "service": {"run": ["sh"], "channel": "stdio"}`, func(m *Manifest) bool { return m.Service.Window == 1 }},
		{"the widest window", `, "service": {"run": ["sh"], "channel": "stdio", "window": 32}`, func(m *Manifest) bool { return m.Service.Window == 32 }},
		{"a window alone is only a remark", `, "service": {"run": ["sh"], "window": 3}`,
			func(m *Manifest) bool { return m.Service.Window == 0 && len(m.Notes) == 1 }},
		{"a run missed is made up for", `, "messages": {"send": "s"}, "fetch": {"timing": {"every": "5m", "x-why": "often"}, "run": ["sh"]}`,
			func(m *Manifest) bool { return m.Fetch.Timing.CatchUp && m.Fetch.Timing.Every == ReportFloor }},
		{"a command open without a page", `, "commands": [{"name": "open", "kind": "change", "brief": "b", "run": ["sh"]}]`,
			func(m *Manifest) bool { _, ok := m.Command("open"); return ok }},
		{"a whole address from a setting", `, "settings": [{"key": "url", "ask": "U"}], "page": {"url": "{settings.url}"}, "service": {"run": ["sh"]}`,
			func(m *Manifest) bool { return m.Page.URL == "{settings.url}" }},
		{"an inbox that only takes", `, "messages": {"subscribe": [{"kind": "message"}]}, "inbox": {"schemes": [{"scheme": "notes", "names": ["place for notes", "places"]}]}`, nil},
		{"an inbox of two words", `, "messages": {"subscribe": [{"kind": "message"}]}, "inbox": {"schemes": [{"scheme": "notes", "names": ["note place", "note places"]}]}`,
			func(m *Manifest) bool { return m.Inbox.Schemes[0].Names[1] == "note places" }},
	} {
		m, err := Parse([]byte(two(c.rest)), "0.5.0")
		switch {
		case c.right == nil:
			if err == nil {
				t.Errorf("%s: it was taken", c.name)
			}
		case err != nil || !c.right(m):
			t.Errorf("%s: %+v, %v", c.name, m, err)
		}
	}
}

func TestACapabilityItCanDoWithoutIsPassedOver(t *testing.T) {
	const command = `, "commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}]`
	for _, c := range []struct {
		name, rest string
		skipped    []string
		note       string
	}{
		{"one nobody knows", command + `, "optional": ["calendar"]`, []string{"calendar"}, ""},
		{"one that is there and not known", command + `, "optional": ["calendar"], "calendar": {"a": 1}`, []string{"calendar"}, ""},
		{"named twice", command + `, "optional": ["calendar", "calendar"]`, []string{"calendar"}, ""},
		{"one with a field that is not known", command + `, "optional": ["report"], "report": {"every": "1h", "run": ["sh"], "as": "table"}`, []string{"report"}, ""},
		{"one with an unknown code", command + `, "optional": ["messages"], "messages": {"subscribe": [{"kind": "event", "code": "coffee_empty"}]}`, []string{"messages"}, ""},
		{"with what cannot be without it", command + `, "optional": ["messages", "fetch"], "messages": {"send": "s", "as": 1}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`, []string{"messages", "fetch"}, ""},
		{"one it does not use", command + `, "optional": ["fetch"]`, nil, "optional names fetch, which the manifest does not have"},
		{"what is no capability", command + `, "optional": ["commands"]`, nil, "optional names commands, which is no capability"},
	} {
		t.Run(c.name, func(t *testing.T) {
			built(t)
			m, err := Parse([]byte(two(c.rest)), "0.5.0")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(m.Skipped, c.skipped) || strings.Join(m.Notes, "") != c.note && !strings.Contains(strings.Join(m.Notes, ""), c.note) {
				t.Errorf("passed over %q with the notes %q", m.Skipped, m.Notes)
			}
			for _, x := range capabilities {
				if slices.Contains(m.Skipped, x.of.Name) && x.has(m) {
					t.Errorf("%s was passed over and is there", x.of.Name)
				}
			}
		})
	}
	_, err := Parse([]byte(two(command+`, "optional": ["messages"], "messages": {"send": "s", "as": 1}, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`)), "0.5.0")
	if err == nil || !strings.Contains(err.Error(), "fetch needs messages.send") || !strings.Contains(err.Error(), "passes over messages") {
		t.Errorf("one that it cannot do without beside: %v", err)
	}
}

// What this nestbox reads and does not run yet refuses the extension, or is passed
// over where the extension can do without it. Commands, settings and an
// environment run.
func TestWhatIsNotRunYetRefusesTheExtensionWhole(t *testing.T) {
	dir := t.TempDir()
	load := func(text string) (*Manifest, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(dir, ThisHost("0.5.0"))
	}
	if m, err := load(string(sample(t, Interface, "report"))); err != nil || m.Report == nil || len(m.NotRun) > 0 {
		t.Errorf("a report that a program takes: %v", err)
	}
	const channelled = `{"interface": 2, "name": "n1", "version": "1.0.0", "brief": "b", "report": {"every": "1h"}, "service": {"run": ["sh"], "channel": "stdio"}}`
	if m, err := load(channelled); err != nil || m.Service.Channel != ChannelStdio || m.Service.Window != 1 || len(m.Report.Run) > 0 || len(m.NotRun) > 0 {
		t.Errorf("a report that a channel takes: %v", err)
	}
	for _, c := range Capabilities {
		text := string(sample(t, Interface, c.Name))
		m, err := load(text)
		if runs := []string{MessagesCapability.Name, ReportCapability.Name, ServiceCapability.Name, HealthCapability.Name, PageCapability.Name, FetchCapability.Name}; slices.Contains(runs, c.Name) {
			if err != nil || len(m.NotRun)+len(m.Skipped) > 0 {
				t.Errorf("%s: %v, %+v", c.Name, err, m)
			}
			continue
		}
		var me *ManifestError
		part := map[string]string{"inbox": "messages.subscribe without run"}[c.Name]
		if !errors.As(err, &me) || !me.Rests || m != nil || part == "" || !strings.Contains(err.Error(), part) ||
			!strings.HasPrefix(err.Error(), "it asks for ") || !strings.HasSuffix(err.Error(), ", which this version of nestbox does not run yet") {
			t.Errorf("%s: %v, %+v", c.Name, err, m)
		}
		r := Check(dir, ThisHost("0.5.0"))
		if r.OK() || r.Manifest == nil || r.Manifest.Version == "" || !slices.Contains(r.Problems, err.Error()) {
			t.Errorf("%s: the check says %+v", c.Name, r)
		}
	}
	if m, err := load(string(sample(t, Interface, "commands"))); err != nil || len(m.Commands) != 2 || m.Commands[0].Disabled != "" {
		t.Errorf("commands alone: %+v, %v", m, err)
	}
	m, err := load(string(sample(t, Interface, "optional")))
	if err != nil || !slices.Equal(m.Skipped, []string{"calendar"}) || m.Messages == nil || m.Fetch == nil {
		t.Errorf("with what it can do without: %+v, %v", m, err)
	}
	// The same extension on interface 1 is read and run as before.
	m, err = load(extdir.Head("notes", "1.0.0", "b") + `, "service": {"run": ["sh"]}, "messages": {"send": "s"}, "report": {"every": "1h", "run": ["sh"]}}`)
	if err != nil || m.Service == nil || m.Messages == nil || m.Report == nil || len(m.NotRun)+len(m.Skipped) > 0 {
		t.Errorf("interface 1: %+v, %v", m, err)
	}
}

// Of the messages a program for each item is run, with an inbox too; each other part has the
// whole extension rest, or its messages passed over where it can do without them.
func TestTheMessagesOfInterface2AreRunWhereAProgramTakesEachItem(t *testing.T) {
	const run, inbox = `"run": ["sh"]`, `, "inbox": {"schemes": [{"scheme": "ticket", "names": ["ticket", "tickets"]}]}`
	entries := func(kinds ...string) string {
		var out []string
		for _, k := range kinds {
			out = append(out, `{"kind": "`+k+`", `+run+`}`)
		}
		return `, "messages": {"subscribe": [` + strings.Join(out, ", ") + `]}`
	}
	for name, c := range map[string]struct{ text, waits string }{
		"each kind that is run":            {entries("message", "reply", "state"), ""},
		"with an inbox":                    {entries("message") + inbox, ""},
		"beside a service without channel": {entries("message") + `, "service": {"run": ["sh"]}`, ""},
		"beside one with a channel":        {entries("message") + `, "service": {"run": ["sh"], "channel": "stdio"}`, "messages.subscribe beside a service's channel"},
		"an entry without run":             {`, "messages": {"subscribe": [{"kind": "message"}, {"kind": "reply", ` + run + `}]}`, "messages.subscribe without run"},
		"events":                           {`, "messages": {"subscribe": [{"kind": "event", "code": "folder_down", ` + run + `}]}`, ""},
		"send":                             {`, "messages": {"send": "news"}`, ""},
	} {
		m, err := Parse([]byte(two(c.text)), "0.5.0")
		if err != nil || m.Messages == nil || strings.Join(m.NotRun, "|") != c.waits {
			t.Errorf("%s: %+v, %v", name, m, err)
			continue
		}
		takes, in, number := TakenUp(two(c.text))
		if TakenUpSends(two(c.text)) != (m.Messages.Send != "") {
			t.Errorf("%s: that it sends", name)
		}
		if number != 2 || len(takes) != len(m.Messages.Subscribe) || (in == nil) != (m.Inbox == nil) {
			t.Errorf("%s, once it was taken up: %+v %+v %d", name, takes, in, number)
		}
		m, err = Parse([]byte(two(`, "optional": ["messages", "inbox"], "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]`+c.text)), "0.5.0")
		if err != nil || (m.Messages == nil) != (c.waits != "") || len(m.NotRun) > 0 {
			t.Errorf("%s, where it can do without: %+v, %v", name, m, err)
		}
		if takes, _, _ = TakenUp(two(`, "optional": ["messages", "inbox"]` + c.text)); len(takes) != strings.Count(c.text, `"kind"`) {
			t.Errorf("%s, passed over and taken up: %+v", name, takes)
		}
	}
	if takes, _, number := TakenUp(`{"interface": 9, "messages": {"subscribe": [{"kind": "message", "run": ["sh"]}]}}`); len(takes) != 1 || number != 9 {
		t.Errorf("of a number that is not served: %+v %d", takes, number)
	}
	for text, number := range map[string]int{`{`: 0, two(""): 2} {
		if takes, in, got := TakenUp(text); takes != nil || in != nil || got != number {
			t.Errorf("%s: %+v %+v %d", text, takes, in, got)
		}
	}
}

func TestAnEntryOfTheKindStateTakesTheStatesItNames(t *testing.T) {
	takes := []Take{{Kind: TakesState, State: []string{StateRead, StateExpired}, Run: []string{"a"}}, {Kind: TakesState, State: []string{StateDeleted}, Run: []string{"b"}}, {Kind: TakesReply, Run: []string{"c"}}}
	for state, want := range map[string]string{StateRead: "a", StateDeleted: "b", StateUnclaimed: ""} {
		got, ok := TakeFor(takes, Thing{Kind: TakesState, State: state})
		if ok != (want != "") || ok && got.Run[0] != want {
			t.Errorf("%s: %+v", state, got)
		}
	}
	if _, ok := TakeFor([]Take{{Kind: TakesState}}, Thing{Kind: TakesState, State: StateUnclaimed}); !ok {
		t.Error("an entry that names none does not take every state")
	}
}

func TestInterface1KnowsNothingOfInterface2(t *testing.T) {
	for _, field := range []string{"optional", "fetch", "health", "page"} {
		if _, err := Parse([]byte(extdir.Head("notes", "1.0.0", "b")+`, "service": {"run": ["sh"]}, "`+field+`": {}}`), "0.5.0"); err == nil ||
			err.Error() != `the field "`+field+`" is not known to this version of nestbox; a newer one may know it` {
			t.Errorf("%s: %v", field, err)
		}
	}
	for _, c := range [][2]string{
		{`"service": {"run": ["sh"], "channel": "stdio"}`, `the field "channel" of service is not known to this version of nestbox; a newer one may know it`},
		{`"messages": {"subscribe": [{"kind": "event", "code": "folder_down", "run": ["sh"]}]}`, "entry 1 of messages.subscribe takes nestbox's events, which is reserved and not supported"},
		{`"messages": {"subscribe": [{"kind": "message"}]}`, "entry 1 of messages.subscribe has no run, the list of the program and its first arguments"},
	} {
		if _, err := Parse([]byte(extdir.Head("notes", "1.0.0", "b")+`, `+c[0]+`}`), "0.5.0"); err == nil || err.Error() != c[1] {
			t.Errorf("%s: %v", c[0], err)
		}
	}
}

func TestANumberThatIsNotServedSaysSoAndWhichNestboxItNeeds(t *testing.T) {
	_, err := Parse([]byte(`{"interface": 4, "needs": {"nestbox": "0.9.0"}, "calendar": {}}`), "0.5.0")
	if err == nil || err.Error() != "interface 4 is not served by this version; needs nestbox 0.9.0 or newer; this is 0.5.0" {
		t.Errorf("%v", err)
	}
	_, err = Parse([]byte(`{"interface": 0}`), "0.5.0")
	if err == nil || err.Error() != "interface 0 is not served by this version" {
		t.Errorf("%v", err)
	}
}

// A code that nestbox stops raising is still taken, and check says so.
func TestACodeThatNoLongerComesIsTakenWithARemark(t *testing.T) {
	built(t)
	eventCodes["kettle_boils"] = eventCode{gone: true}
	t.Cleanup(func() { delete(eventCodes, "kettle_boils") })
	m, err := Parse([]byte(two(`, "messages": {"subscribe": [{"kind": "event", "code": "kettle_boils"}]}`)), "0.5.0")
	if err != nil || len(m.Notes) != 1 || !strings.Contains(m.Notes[0], "kettle_boils no longer comes") {
		t.Errorf("%+v, %v", m, err)
	}
}

// What a later version brings is read before it is run: a part of a capability has the whole
// extension rest, or the capability passed over where the extension can do without it, and
// with it what cannot be without that. No version need have such a part for the rule to hold.
func TestAPartThatIsReadAndNotRunYetHasTheExtensionRest(t *testing.T) {
	was := slices.Clone(capabilities)
	t.Cleanup(func() { copy(capabilities, was); StandIn = "" })
	for i := range capabilities {
		if name := capabilities[i].of.Name; name == "messages" {
			capabilities[i].waits = func(m *Manifest) []string { return []string{name + ".some", name + ".more"} }
		} else {
			capabilities[i].waits = nil
		}
	}
	const sends = `, "messages": {"send": "s"}`
	const looks = `, "fetch": {"timing": {"every": "1h"}, "run": ["sh"]}`
	const command = `, "commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}]`
	dir := t.TempDir()
	load := func(rest string) (*Manifest, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(two(rest)), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(dir, ThisHost("0.5.0"))
	}
	rests := func(rest, says string) {
		t.Helper()
		_, err := load(rest)
		var me *ManifestError
		if !errors.As(err, &me) || !me.Rests || me.Whole == nil || err.Error() != "it asks for "+says+", which this version of nestbox does not run yet" {
			t.Errorf("%s: %v", rest, err)
		}
		if r := Check(dir, ThisHost("0.5.0")); r.OK() || !slices.Contains(r.Problems, err.Error()) {
			t.Errorf("%s: the check says %+v", rest, r)
		}
	}
	rests(sends, "messages.some and messages.more")
	if m, err := load(command + sends + looks + `, "optional": ["messages", "fetch"]`); err != nil || !slices.Equal(m.Skipped, []string{"messages", "fetch"}) || m.Messages != nil || m.Fetch != nil {
		t.Errorf("where it can do without: %+v, %v", m, err)
	}
	capabilities[0].waits = nil
	if _, err := load(sends + `, "x-later": true`); err != nil {
		t.Errorf("a field of its author's own: %v", err)
	}
	StandIn = "x-later"
	rests(sends+`, "x-later": true`, "x-later")
	if _, err := load(sends); err != nil {
		t.Errorf("without the stand-in's field: %v", err)
	}
}
