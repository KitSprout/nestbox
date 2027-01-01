package docgen

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nestbox/internal/decl"
)

type key struct {
	name, def, doc, reserved string
	scope                    decl.Scope
	confirm                  decl.Confirm
	effect                   decl.Effect
	off                      bool
}

func (k key) Name() string          { return k.name }
func (k key) Scope() decl.Scope     { return k.scope }
func (k key) Confirm() decl.Confirm { return k.confirm }
func (k key) Effect() decl.Effect   { return k.effect }
func (k key) Default() string       { return k.def }
func (k key) Doc() string           { return k.doc }
func (k key) Values() string        { return "text" }
func (k key) Details() string       { return "More on " + k.name + "." }
func (k key) Examples() []decl.Example {
	return []decl.Example{{Line: "nestbox settings set " + k.name + " 1", Doc: "Set it."}}
}
func (k key) OffAllowed() bool { return k.off }
func (k key) Reserved() string { return k.reserved }

type code struct {
	name, doc string
	kind      decl.EventKind
	shared    bool
}

func (c code) Name() string         { return c.name }
func (c code) Kind() decl.EventKind { return c.kind }
func (c code) Doc() string          { return c.doc }
func (c code) Shared() bool         { return c.shared }
func (c code) Brief() string        { return "{n} down" }
func (c code) Messages() []string   { return []string{"<n> things are down: look."} }

func sample() []*decl.Decl {
	a := decl.New("alpha")
	a.Key(key{"a.interval", `"10m"`, "How often | how long.", "", decl.Host, decl.AtOnce, decl.Now, false},
		key{"a.cap", `10`, "A cap.", "", decl.Host, decl.Confirmed, decl.AtRestart, true},
		key{"folder.config_dir", ``, "Config.", "not built", decl.Folder, decl.Confirmed, decl.WhenIdle, false})
	a.Code(code{"thing_down", "A thing is down.", decl.ActionEvent, false})
	a.Op(decl.Op{Name: "thing", Kind: decl.Query, Doc: "Reads a thing."}, decl.Op{Name: "thing_set", Kind: decl.Change, Doc: "Sets a thing."})
	a.Tool(decl.Tool{Name: "show_thing", Op: "thing", Description: "Show the thing.", Schema: json.RawMessage(`{"type":"object","properties":{"at":{"type":"string"}}}`), Confirm: decl.NoConfirm,
		Group: "things"})
	a.Tool(decl.Tool{Name: "set_thing", Op: "thing_set", Description: "Set the thing.", Confirm: decl.Propose, EntryOnly: true,
		Group: "things", Proposes: true,
	})
	a.ChangeKind(decl.ChangeKind{Name: "a", Session: true, Doc: "Sets a.", Undone: "a", Content: struct {
		X string `json:"x" doc:"the x" is:"a text"`
		Y bool   `json:"y,omitempty" doc:"the y"`
	}{}}, decl.ChangeKind{Name: "b", Also: "nobody", Doc: "Sets b.", Instead: "c", Content: struct {
		Z string `json:"z" doc:"the z"`
	}{}}, decl.ChangeKind{Name: "c", Reserved: "it is not there", Doc: "Sets c."})
	a.VersionKind(decl.VersionKind{Name: "tool", Program: "Tool", Doc: "From its site.", Trial: "canary", Scheduled: true, Back: "the one before"},
		decl.VersionKind{Name: "part", Program: "Part", Doc: "From a file.", Back: "nothing"})
	a.Command(decl.Command{Name: "thing", Synopsis: "nestbox thing [--json]", Kind: decl.CommandQuery, Op: "thing", Group: "things",
		Help: "Show the thing.", Flags: []decl.Flag{{Name: "json", Doc: "As JSON."}}})
	a.Command(decl.Command{Name: "things", Synopsis: "nestbox things", Kind: decl.CommandQuery, Op: "thing", Group: "things",
		Help: "List the things.", List: &decl.List{Rows: "things", Limit: 30, Key: "id",
			Columns: []decl.Column{{Head: "NAME", Field: "name"}, {Head: "ID", Field: "id"}}}})
	a.Limit(decl.Limit{Name: "no_boot", Text: "Starts only at login.", Environments: []string{"macos", "linux"}},
		decl.Limit{Name: "root_only", Text: "Holds as root.", AsRoot: true},
		decl.Limit{Name: "now_and_then", Text: "Holds at times.", AtTimes: true})
	b := decl.New("beta")
	b.Code(code{"shared_code", "Shared.", decl.RecordEvent, true})
	b.Noun("beta", "Beta things.")
	b.Command(decl.Command{Name: "beta show", Synopsis: "nestbox beta show [-v] [--at <time>]", Kind: decl.CommandRead, Group: "beta",
		Brief: "show beta", Help: "Show beta.", Details: "Set by `a.cap`.\n\nKept <b> & safe.",
		Flags: []decl.Flag{{Name: "v", Short: true, Doc: "more of it"}, {Name: "at", Value: "time", Doc: "as of then"}},
		Examples: []decl.Example{{Line: "nestbox beta show", Doc: "Show it.", Output: "beta-show"},
			{Line: "nestbox beta show -v", Doc: "Show more."}}},
		decl.Command{Name: "hook", Kind: decl.CommandInternal, Group: "hidden"})
	return []*decl.Decl{a, b}
}

// documents are the sample's documents, with one expected output.
func documents(t *testing.T) map[string]string {
	t.Helper()
	files, err := Files(sample(), expect("$ nestbox beta show\nbeta is here\n"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestFilesAreNamedAndCarryTheGeneratedNotice(t *testing.T) {
	files := documents(t)
	for _, name := range []string{"settings.md", "events.md", "mcp.md", "commands.md", "operations.md", "limits.md"} {
		text, ok := files[name]
		if !ok {
			t.Fatalf("no %s among %d files", name, len(files))
		}
		if !strings.Contains(text, "generated from the program's declarations") {
			t.Errorf("%s has no notice:\n%s", name, text)
		}
	}
}

func TestSettingsListEachKeyInItsGroupWithItsConfirmationAndEffect(t *testing.T) {
	text := documents(t)["settings.md"]
	for _, want := range []string{
		"## general",
		"## a\n",
		"| `a.interval` | `\"10m\"` | text | host | A | How often \\| how long. |",
		"| `a.cap` | `10` | text | host | Cr | A cap. |",
		"| `folder.config_dir` |  | text | folder | Ci | Config. Reserved: not built. |",
		"### `a.cap`\n\nMore on a.cap.\n\n```console\n# Set it.\n$ nestbox settings set a.cap 1\n```\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("settings.md lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "## beta") {
		t.Error("a module with no keys has no section")
	}
}

func TestEventsToolsCommandsOperationsAndLimits(t *testing.T) {
	files := documents(t)
	for file, wants := range map[string][]string{
		"events.md": {"## action\n", "### `thing_down`\n\nA thing is down.\n\n- Message: `<n> things are down: look.`\n- In status: `<n> down`\n- Module: alpha\n",
			"## record\n", "### `shared_code`\n\nShared.\n\n- Message: `<n> things are down: look.`\n- Module: shared (beta)\n"},
		"mcp.md": {"# MCP tools\n", "## things\n\n### `show_thing`\n\nShow the thing.\n\n- Confirmation: none\n- Operation: `thing`\n- Parameters: `at`\n\n",
			"### `set_thing`\n\nSet the thing.\n\n- Confirmation: propose\n- Where: entry only\n- Operation: `thing_set`\n" +
				"- Parameters: `kind` (required), `content` (required)\n\n" +
				"Each kind takes these fields in `content`; another field is refused.\n\n| Kind | Fields |\n| --- | --- |\n| `a` | `x`: the x (a text). `y` (optional): the y. |\n"},
		"commands.md": {"## things", "A list with the columns NAME, ID; `-q` prints only the ids, one per line. It keeps growing, so it shows 30 rows unless `--limit <n>` or `--limit 0` says otherwise", "`nestbox thing [--json]`", "query", "Show the thing.", "`--json`"},
		"operations.md": {"| `thing` | query | alpha | Reads a thing. |", "| `thing_set` | change | alpha | Sets a thing. |", "| `a` | change | alpha | Sets a. |",
			"| `a` | Sets a. | a session of the entry | always | a |\n| `b` | Sets b. | nobody | always | no; c |\n",
			"| `tool` | From its site. | yes | yes, the canary | the one before |\n| `part` | From a file. | no | no | nothing |\n"},
		"limits.md": {"| `no_boot` | macos, linux | Starts only at login. |", "| `root_only` | only while running as root | Holds as root. |",
			"| `now_and_then` | everywhere, while the status lists it | Holds at times. |"},
	} {
		for _, w := range wants {
			if !strings.Contains(files[file], w) {
				t.Errorf("%s lacks %q:\n%s", file, w, files[file])
			}
		}
	}
}

func TestACommandsDetailsOptionsAndExamplesAreWritten(t *testing.T) {
	want := "### `nestbox beta show [-v] [--at <time>]`\n\nShow beta.\n\nSet by `a.cap`.\n\nKept \\<b> & safe.\n\nKind: read.\n\n" +
		"| Option | Does |\n| --- | --- |\n| `-v` | more of it |\n| `--at <time>` | as of then |\n\n" +
		"```console\n# Show it.\n$ nestbox beta show\nbeta is here\n\n# Show more.\n$ nestbox beta show -v\n```\n"
	if got := documents(t)["commands.md"]; !strings.Contains(got, want) {
		t.Errorf("commands.md lacks\n%s\nin\n%s", want, got)
	}
}

// expect answers every name with one text.
func expect(text string) func(string) (string, error) {
	return func(string) (string, error) { return text, nil }
}

func TestAGroupOfCommandsIsIntroducedByItsNoun(t *testing.T) {
	if got := documents(t)["commands.md"]; !strings.Contains(got, "## beta\n\nBeta things.\n\n### ") {
		t.Errorf("beta has no introduction:\n%s", got)
	}
}

func TestAnOutputOfAnotherCommandLineIsRefused(t *testing.T) {
	for name, expected := range map[string]func(string) (string, error){
		"no file":         func(string) (string, error) { return "", errors.New("no such file") },
		"another command": expect("$ nestbox beta\nbeta\n"),
		"other options":   expect("$ nestbox beta show -v\nbeta\n"),
		"no output":       expect("$ nestbox beta show\n"),
		"no command line": expect("beta is here\n"),
	} {
		if _, err := Files(sample(), expected); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOutputIsTheSameEveryTime(t *testing.T) {
	a, b := documents(t), documents(t)
	for name := range a {
		if a[name] != b[name] {
			t.Errorf("%s differs between two runs", name)
		}
	}
}

func TestAToolWhoseGroupNoCommandHasIsAnError(t *testing.T) {
	decls := sample()
	decls[0].Tool(decl.Tool{Name: "lost_thing", Op: "thing", Description: "Lose the thing.", Group: "nowhere"})
	if _, err := Files(decls, expect("$ nestbox beta show\nbeta is here\n")); err == nil || !strings.Contains(err.Error(), `"nowhere"`) {
		t.Errorf("a tool in a group of no command was accepted: %v", err)
	}
}
