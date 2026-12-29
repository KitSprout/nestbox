package programs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// install is the extension in dir, installed as the user's answers leave it.
func install(t *testing.T, name, dir string, settings map[string]string) *extform.Installed {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return disk.Look(lay, manifest.ThisHost("0.5.0"), name, extform.Row{Record: extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: abs}, Settings: settings}})
}

// script writes an extension whose one command "go" runs body with the shell, as
// a program of its own folder: macOS takes a moment to check a new one, so
// go.sh is the shell itself, and "first" what it reads.
func script(t *testing.T, body, extra string) *extform.Installed {
	t.Helper()
	dir := t.TempDir()
	m := extdir.Head("demo", "1.0.0", "b") + `, "commands": [
		{"name": "go", "kind": "query", "brief": "b", "run": ["./go.sh", "first"]` + extra + `}]}`
	for name, text := range map[string]string{manifest.File: m, "first": body} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/bin/sh", filepath.Join(dir, "go.sh")); err != nil {
		t.Fatal(err)
	}
	x := install(t, "demo", dir, nil)
	if x.Problem != "" {
		t.Fatal(x.Problem)
	}
	return x
}

func run(x *extform.Installed, name string, v manifest.Values) Run {
	c, _ := x.Manifest.Command(name)
	return Run{Layout: layout.Layout{Home: x.Home(), Data: filepath.Join(x.Home(), "data")}, Ext: x, Command: c, Values: v, Caller: ByUser, Environ: os.Environ(), Apart: true, Clock: clock.Real()}
}

// The example works on every platform nestbox runs on, with names and texts
// a shell would trip over.
func TestTheExampleKeepsNotes(t *testing.T) {
	t.Parallel()
	notes := filepath.Join(t.TempDir(), "my 'own' notes")
	x := install(t, "notes", example, map[string]string{"dir": notes})
	do := func(name string, flags map[string]string, args ...string) extrun.Result {
		t.Helper()
		c, _ := x.Manifest.Command(name)
		v, err := c.Bind(flags, args, manifest.Places{Dir: "/", Home: "/"})
		if err != nil {
			t.Fatal(err)
		}
		res, err := run(x, name, v).Do(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := do("list", nil); res.Code != 0 || len(res.Stdout) > 0 {
		t.Errorf("an empty list: %+v", res)
	}
	texts := map[string]string{`it's "quoted"`: `--title $HOME; rm "x" '`, "\u5834\u5730 \u78ba\u8a8d": "\u4e0b\u9031\nline two", "-dash": "--"}
	for title, text := range texts {
		if res := do("add", map[string]string{"title": title}, text); res.Code != 0 || string(res.Stdout) != "Added "+title+".\n" {
			t.Errorf("add %s: %+v", title, res)
		}
		if res := do("show", nil, title); string(res.Stdout) != text+"\n" {
			t.Errorf("show %s: %+v", title, res)
		}
	}
	if res := do("add", nil, "without a name"); res.Code != 0 {
		t.Errorf("add without a name: %+v", res)
	}
	c, _ := x.Manifest.Command("list")
	rows, err := c.Output.Read(do("list", nil).Stdout)
	if err != nil || len(rows) != 4 {
		t.Fatalf("list: %v %v", rows, err)
	}
	for _, r := range rows {
		var name string
		_ = json.Unmarshal(r["name"], &name)
		if text, ok := texts[name]; ok {
			if want, _ := json.Marshal(len(text) + 1); string(r["size"]) != string(want) {
				t.Errorf("the size of %s is %s, want %s", name, r["size"], want)
			}
		}
	}
	for _, bad := range []string{"../x", "", ".x", "a\tb"} {
		if res := do("add", map[string]string{"title": bad}, "x"); res.Code != 2 || res.Reason() == "" {
			t.Errorf("the name %q: %+v", bad, res)
		}
	}
	if res := do("add", map[string]string{"title": "-dash"}, "again"); res.Code != 1 || !strings.Contains(res.Reason(), "already") {
		t.Errorf("a name twice: %+v", res)
	}
	if res := do("show", nil, "nope"); res.Code != 1 || !strings.HasPrefix(res.Reason(), `no note named "nope"`) {
		t.Errorf("a note that is not there: %+v", res)
	}
}

func TestTheProgramGetsItsArgumentsInOneOrder(t *testing.T) {
	t.Parallel()
	x := script(t, `printf '%s|' "$0" "$@"; printf '\n%s|%s|%s|%s|%s|%s' "$NESTBOX_EXT_ARG_TO" "$NESTBOX_EXT_ARG_ALL" "${NESTBOX_EXT_ARG_WORDS-unset}" "$NESTBOX_EXT_CALLER" "$NESTBOX_EXT_NAME" "${NESTBOX_EXT_FOLDER-none}"; pwd -P >&2`,
		`, "args": [{"name": "n", "brief": "b", "type": "number"}, {"name": "words", "brief": "b", "optional": true, "many": true}],
		"flags": [{"name": "to", "brief": "b", "type": "path"}, {"name": "all", "brief": "b", "type": "switch"}, {"name": "since", "brief": "b"}]`)
	c := x.Manifest.Commands[0]
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	v, err := c.Bind(map[string]string{"to": "~/a b", "all": manifest.On, "since": "2d"}, []string{"5", "--x", "~/y"},
		manifest.Places{Dir: "/w", Home: "/h", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	r := run(x, "go", v)
	r.Dir = x.Dir
	r.Environ = append(r.Environ, "NESTBOX_EXT_FOLDER=forged")
	res, err := r.Do(context.Background())
	want := "first|--to|/h/a b|--all|--since|2026-12-18T12:00:00Z|--|5|--x|~/y|\n/h/a b|1|unset|user|demo|none"
	dir, _ := filepath.EvalSymlinks(x.Dir) // the folder it runs in, as pwd -P prints it
	if err != nil || string(res.Stdout) != want || res.Code != 0 || res.Stderr != dir+"\n" {
		t.Errorf("%v code %d\n%s\nwant\n%s\nstderr %q, want %q", err, res.Code, res.Stdout, want, res.Stderr, dir+"\n")
	}
}

// example is the extension in the repository that authors start from.
const example = "../../../../examples/extensions/notes"
