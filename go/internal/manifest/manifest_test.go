package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
)

// full is a manifest that uses every field.
var full = extdir.Head("notes", "1.0.0", "keep short notes") + `, "x-home": {"any": 1},
  "docs": "./docs/commands.md",
  "needs": {"nestbox": "0.3.0", "programs": ["sh"], "platforms": ["macos", "linux"]},
  "settings": [
    {"key": "dir", "ask": "Where?", "type": "path", "default": "~/notes"},
    {"key": "port", "ask": "Port", "type": "number", "default": 8420},
    {"key": "lan", "ask": "Open it?", "type": "switch", "default": true},
    {"key": "mode", "ask": "Mode", "choices": ["a", "b"], "optional": true}],
  "commands": [
    {"name": "list", "kind": "query", "brief": "list notes", "run": ["./notes.sh", "list"], "timeout": "30s",
     "flags": [{"name": "since", "brief": "from"}, {"name": "all", "type": "switch", "brief": "all"}],
     "output": {"format": "tab", "columns": ["name", {"field": "size", "as": "bytes", "head": "BYTES"}]}},
    {"name": "issue reply", "kind": "action", "brief": "reply", "help": "Two\nlines.", "run": ["sh", "-c", "awk '{print $1}'"],
     "args": [{"name": "id", "type": "number", "brief": "the id"}, {"name": "text", "brief": "the text", "optional": true, "many": true}],
     "examples": ["issue reply 1 hello"]}]
}`

func TestAFullManifestIsRead(t *testing.T) {
	m, err := Parse([]byte(full), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "notes" || m.Docs != "./docs/commands.md" || len(m.Settings) != 4 || *m.Settings[1].Default != "8420" || *m.Settings[2].Default != On {
		t.Errorf("read %+v", m)
	}
	list, _ := m.Command("list")
	if list.Timeout != 30*time.Second || list.Output.Columns[0].Head != "NAME" || list.Output.Columns[1].Head != "BYTES" || list.Disabled != "" {
		t.Errorf("list is %+v", list)
	}
	reply, ok := m.Command("issue reply")
	if !ok || !reply.Args[1].Many || reply.Args[0].Type != TypeNumber || reply.Help != "Two\nlines." {
		t.Errorf("issue reply is %+v", reply)
	}
}

func TestAServiceAloneIsAnExtension(t *testing.T) {
	m, err := Parse([]byte(extdir.Head("pinger", "1.0.0", "b")+`,
		"service": {"run": ["./run.sh", "--quiet"], "x-note": "ignored"}}`), "0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	if m.Service == nil || !slices.Equal(m.Service.Run, []string{"./run.sh", "--quiet"}) {
		t.Errorf("its service is %+v", m.Service)
	}
	if !slices.ContainsFunc(m.runs(), func(c Command) bool { return slices.Equal(c.Run, m.Service.Run) }) {
		t.Error("the check does not look for the file the service runs")
	}
}

// with is a manifest whose one command has the members in extra beside the
// usual ones.
func with(extra string) string {
	return extdir.Head("notes", "1.0.0", "b") + `, "commands": [
		{"name": "list", "kind": "query", "brief": "list notes", "run": ["sh"]` + extra + `}]}`
}

func TestWhatCannotBeUsedIsRefused(t *testing.T) {
	top := func(s string) string { return strings.Replace(with(""), `"brief": "b"`, s, 1) }
	for _, c := range []struct{ name, manifest, want string }{
		{"not JSON", "{\n\"interface\": 2,\n}", "line 3"},
		{"not an object", "[]", "must be an object"},
		{"interface", `{"interface": 3}`, "interface 3 is not served by this version"},
		{"the interface before", `{"interface": 1}`, "interface 1 is not served by this version"},
		{"no interface", `{}`, "interface must be the number of the contract the manifest is written for: 2"},
		{"name", strings.Replace(with(""), `"notes"`, `"N"`, 1), "not a name for an extension"},
		{"long name", strings.Replace(with(""), `"notes"`, `"a-very-long-name"`, 1), "not a name for an extension"},
		{"version", strings.Replace(with(""), "1.0.0", "1.0", 1), "three numbers"},
		{"no brief", top(`"brief": ""`), "brief is missing"},
		{"brief of two lines", top(`"brief": "a\nb"`), "one line"},
		{"docs outside", top(`"brief": "b", "docs": "./../x.md"`), "docs: \"./../x.md\" is neither an address"},
		{"docs without ./", top(`"brief": "b", "docs": "docs/x.md"`), "is neither an address"},
		{"docs of no host", top(`"brief": "b", "docs": "https://"`), "is neither an address"},
		{"docs of a port alone", top(`"brief": "b", "docs": "http://:80"`), "is neither an address"},
		{"docs that is the folder", top(`"brief": "b", "docs": "./."`), "is neither an address"},
		{"docs of another scheme", top(`"brief": "b", "docs": "file:///etc/x"`), "is neither an address"},
		{"docs with a space", top(`"brief": "b", "docs": "https://example.com/a b"`), "is neither an address"},
		{"empty docs", top(`"brief": "b", "docs": ""`), "is neither an address"},
		{"docs with a password", top(`"brief": "b", "docs": "https://dana:secret@example.com/x"`), "docs: an address with a name or a password in it is not taken"},
		{"unknown capability", top(`"brief": "b", "status": {}`), `"status" is not known to this version of nestbox`},
		{"newer nestbox first", top(`"brief": "b", "status": {}, "needs": {"nestbox": "0.4.0"}`), "needs nestbox 0.4.0 or newer; this is 0.3.0"},
		{"service without run", top(`"brief": "b", "service": {}`), "service has no run"},
		{"unknown field of service", top(`"brief": "b", "service": {"run": ["sh"], "every": "1h"}`), `the field "every" of service is not known`},
		{"setting field", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "vault": true}]`), `"vault" is not known`},
		{"setting type", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "type": "colour"}]`), `"colour" is not known`},
		{"setting twice", top(`"brief": "b", "settings": [{"key": "a", "ask": "A"}, {"key": "a", "ask": "A"}]`), "there twice"},
		{"default", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "type": "number", "default": "x"}]`), "not a number"},
		{"null switch", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "secret": null}]`), `secret of setting "a" must be true or false`},
		{"null default", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "type": "switch", "default": null}]`), "must be true or false"},
		{"leading zero", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "type": "number", "choices": ["01", 2]}]`), "is no number"},
		{"empty sender", top(`"brief": "b", "messages": {"subscribe": [{"kind": "message", "run": ["./x"], "from": ""}]}`), "must not be empty"},
		{"empty program", top(`"brief": "b", "needs": {"programs": ["sh", ""]}`), "each of needs.programs must not be empty"},
		{"program not text", top(`"brief": "b", "needs": {"programs": [1]}`), "each of needs.programs must be text"},
		{"null type", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "type": null}]`), `type of setting "a" must be text`},
		{"null list", top(`"brief": "b", "settings": null`), "settings must be a list"},
		{"platform", top(`"brief": "b", "needs": {"platforms": ["darwin"]}`), `"darwin" is not linux or macos`},
		{"default of the choices", top(`"brief": "b", "settings": [{"key": "a", "ask": "A", "choices": ["x"], "default": "y"}]`), "none of x"},
		{"no commands", extdir.Head("notes", "1.0.0", "b") + `}`, "no command"},
		{"command name", strings.Replace(with(""), `"list"`, `"a b c"`, 1), "one or two words"},
		{"help", strings.Replace(with(""), `"list"`, `"help"`, 1), "nestbox's own word"},
		{"own option", with(`, "flags": [{"name": "json", "brief": "b"}]`), "nestbox's own option"},
		{"shared option", with(`, "flags": [{"name": "all", "brief": "b"}]`), "has the type switch"},
		{"a name twice", with(`, "args": [{"name": "a", "brief": "b"}], "flags": [{"name": "a", "brief": "b"}]`), "twice"},
		{"optional first", with(`, "args": [{"name": "a", "brief": "b", "optional": true}, {"name": "c", "brief": "b"}]`), "comes after"},
		{"many first", with(`, "args": [{"name": "a", "brief": "b", "many": true}, {"name": "c", "brief": "b"}]`), "only the last"},
		{"run", strings.Replace(with(""), `["sh"]`, `["bin/x"]`, 1), "written ./bin/x"},
		{"no run", strings.Replace(with(""), `["sh"]`, `[]`, 1), "has no run"},
		{"null in run", strings.Replace(with(""), `["sh"]`, `["sh", null]`, 1), "each of run of command \"list\" must be text"},
		{"columns", with(`, "output": {}`), "without columns"},
		{"rows of tab", with(`, "output": {"format": "tab", "rows": "a", "columns": ["a"]}`), "does not go with the format tab"},
		{"timeout", with(`, "timeout": "soon"`), "such as 30s"},
		{"example", with(`, "examples": ["nestbox notes list"]`), "does not start with the command's name"},
	} {
		_, err := Parse([]byte(c.manifest), "0.3.0")
		var me *ManifestError
		if !errors.As(err, &me) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// What a newer nestbox may know turns off the one command that uses it.
func TestSomethingNewTurnsOffOnlyItsCommand(t *testing.T) {
	for _, extra := range []string{
		`, "stream": true`,
		`, "args": [{"name": "a", "brief": "b", "type": "date"}]`,
		`, "args": [{"name": "a", "brief": "b", "secret": true}]`,
		`, "flags": [{"name": "a", "brief": "b", "required": true}]`,
		`, "output": {"format": "xml", "columns": ["a"]}`,
		`, "output": {"columns": [{"field": "a", "as": "money"}]}`,
		`, "http": {"url": "x"}, "run": null`,
	} {
		m, err := Parse([]byte(with(extra)), "0.3.0")
		if err != nil {
			t.Errorf("%s: %v", extra, err)
			continue
		}
		if c := m.Commands[0]; !strings.Contains(c.Disabled, "is not known to this version of nestbox") || c.Brief != "list notes" {
			t.Errorf("%s: %+v", extra, c)
		}
	}
	for _, run := range []string{`["{bin}/x"]`, `["sh", "{settings.port}"]`} {
		m, err := Parse([]byte(strings.Replace(with(""), `["sh"]`, run, 1)), "0.3.0")
		if err != nil || m.Commands[0].Disabled == "" {
			t.Errorf("%s: %v", run, err)
		}
	}
	m, err := Parse([]byte(strings.Replace(with(""), `"kind": "query"`, `"kind": "watch"`, 1)), "0.3.0")
	if err != nil || m.Commands[0].Disabled == "" {
		t.Errorf("kind: %v", err)
	}
	m, err = Parse([]byte(strings.Replace(with(""), `"name": "list", `, ``, 1)), "0.3.0")
	if err != nil || m.Commands[0].Disabled == "" {
		t.Errorf("no name: %v", err)
	}
}

func TestCheckLooksAtTheFilesAndTheHost(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	host := Host{Version: "0.3.0", Platform: "linux", LookPath: func(n string) (string, error) {
		if n == "sh" {
			return "/bin/sh", nil
		}
		return "", errors.New("not found")
	}}
	if r := Check(dir, host); r.OK() || !strings.Contains(r.Problems[0], "there is no nestbox-extension.json") {
		t.Errorf("an empty folder: %+v", r)
	}
	write(File, full, 0o600)
	if r := Check(dir, host); !slices.Equal(r.Problems, []string{"notes.sh is missing"}) {
		t.Errorf("a missing file: %+v", r)
	}
	write("notes.sh", "#!/bin/sh\n", 0o600)
	if r := Check(dir, host); len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "cannot be run") {
		t.Errorf("a file that is not executable: %+v", r)
	}
	if err := os.Chmod(filepath.Join(dir, "notes.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := Check(dir, host); !r.OK() || !slices.Equal(r.Warnings, []string{"docs names docs/commands.md, and there is no such file"}) {
		t.Errorf("without its document: %+v", r)
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs", "commands.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := Check(dir, host); !r.OK() || len(r.Warnings) != 1 {
		t.Errorf("with a folder in its place: %+v", r)
	}
	if err := os.Remove(filepath.Join(dir, "docs", "commands.md")); err != nil {
		t.Fatal(err)
	}
	write("docs/commands.md", "# notes\n", 0o600)
	if r := Check(dir, host); !r.OK() || len(r.Warnings) > 0 {
		t.Errorf("a good one: %+v", r)
	}
	host.Platform = "windows"
	host.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	if r := Check(dir, host); len(r.Problems) != 2+1 {
		t.Errorf("another platform without sh: %q", r.Problems)
	}
}

// example is the extension in the repository that authors start from.
const example = "../../../examples/extensions/notes"

func TestTheExampleCanBeInstalled(t *testing.T) {
	r := Check(example, Host{Version: "0.5.0", Platform: "macos", LookPath: func(string) (string, error) { return "", errors.New("none") }})
	if !r.OK() || len(r.Warnings) > 0 {
		t.Errorf("%+v", r)
	}
}

func TestTheExampleOfTheReportCanBeInstalled(t *testing.T) {
	r := Check("../../../examples/extensions/post-report", Host{Version: "0.5.0", Platform: "linux", LookPath: func(string) (string, error) { return "/bin/x", nil }})
	if !r.OK() || len(r.Warnings) > 0 || r.Manifest.Report == nil {
		t.Errorf("%+v", r)
	}
}

func TestTheExampleOfTheMessagesCanBeInstalled(t *testing.T) {
	r := Check("../../../examples/extensions/jobs", Host{Version: "0.5.0", Platform: "linux", LookPath: func(string) (string, error) { return "/bin/x", nil }})
	if !r.OK() || len(r.Warnings) > 0 || r.Manifest.Messages == nil || r.Manifest.Messages.Send == "" || !Takes(r.Manifest.Messages.Subscribe, TakesMessage) {
		t.Errorf("%+v", r)
	}
}

func TestTheExampleInboxExtensionCanBeInstalled(t *testing.T) {
	r := Check("../../../examples/extensions/relay", Host{Version: "0.5.0", Platform: "linux", MaxBodyKB: 64, LookPath: func(string) (string, error) { return "/bin/x", nil }})
	if !r.OK() || len(r.Warnings) > 0 || len(r.Manifest.Inbox.Schemes) != 1 || r.Manifest.Inbox.Schemes[0].Scheme != SchemePerson || !Takes(r.Manifest.Messages.Subscribe, TakesState) || r.Manifest.Service == nil {
		t.Errorf("%+v", r)
	}
	if r := Check("../../../examples/extensions/relay", Host{Version: "0.5.0", Platform: "linux", MaxBodyKB: 16, LookPath: func(string) (string, error) { return "/bin/x", nil }}); r.OK() {
		t.Error("its own limit above the host's passed")
	}
}

// pythonExample is the example of an extension that needs packages.
const pythonExample = "../../../examples/extensions/sample"

func TestThePythonExampleCanBeInstalledWithUvOrPip(t *testing.T) {
	for _, c := range []struct{ programs, want string }{{"uv python3", "uv"}, {"python3", "pip"}, {"", ""}} {
		r := Check(pythonExample, host(strings.Fields(c.programs)...))
		got := ""
		if r.Environment != nil {
			got = r.Environment.Name
		}
		if got != c.want || r.OK() != (c.want != "") || len(r.Warnings) > 0 {
			t.Errorf("with %q: %q %+v", c.programs, got, r)
		}
	}
}
