package extension

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// install writes the record of the extension in dir, as the user's answers
// leave it, and opens it.
func install(t *testing.T, name, dir string, settings map[string]string) *Installed {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(lay, name, Record{Source: Source{Kind: FromFolder, Address: abs}, Settings: settings}); err != nil {
		t.Fatal(err)
	}
	x, err := Open(lay, manifest.ThisHost("0.3.0"), name)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// script writes an extension whose one command "go" runs a shell script. A
// parallel test calls t.Parallel after it: on Linux a program just written
// cannot be started while another test's new process still holds it open.
func script(t *testing.T, body, extra string) *Installed {
	t.Helper()
	dir := t.TempDir()
	m := `{"interface": 1, "name": "demo", "version": "1.0.0", "brief": "b", "commands": [
		{"name": "go", "kind": "query", "brief": "b", "run": ["./go.sh", "first"]` + extra + `}]}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sh"), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	x := install(t, "demo", dir, nil)
	if x.Problem != "" {
		t.Fatal(x.Problem)
	}
	return x
}

func run(x *Installed, name string, v manifest.Values) Run {
	c, _ := x.Manifest.Command(name)
	return Run{Ext: x, Command: c, Values: v, Caller: ByUser, Environ: os.Environ(), Apart: true, Clock: clock.Real()}
}

// The example works on every platform nestbox runs on, with names and texts
// a shell would trip over.
func TestTheExampleKeepsNotes(t *testing.T) {
	t.Parallel()
	notes := filepath.Join(t.TempDir(), "my 'own' notes")
	x := install(t, "notes", example, map[string]string{"dir": notes})
	do := func(name string, flags map[string]string, args ...string) Result {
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
	x := script(t, `printf '%s|' "$@"; printf '\n%s|%s|%s|%s|%s|%s' "$NESTBOX_EXT_ARG_TO" "$NESTBOX_EXT_ARG_ALL" "${NESTBOX_EXT_ARG_WORDS-unset}" "$NESTBOX_EXT_CALLER" "$NESTBOX_EXT_NAME" "${NESTBOX_EXT_FOLDER-none}"; pwd -P >&2`,
		`, "args": [{"name": "n", "brief": "b", "type": "number"}, {"name": "words", "brief": "b", "optional": true, "many": true}],
		"flags": [{"name": "to", "brief": "b", "type": "path"}, {"name": "all", "brief": "b", "type": "switch"}, {"name": "since", "brief": "b"}]`)
	t.Parallel() // once the script is written, see script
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

func TestTheExitCodesOfAProgram(t *testing.T) {
	// One script for all: macOS takes a moment to check each new one.
	x := script(t, `eval "$(cat "$NESTBOX_EXT_DATA/how")"`+"\n", "")
	t.Parallel() // once the script is written, see script
	how := filepath.Join(x.lay.ExtensionData("demo"), "how")
	if err := os.MkdirAll(filepath.Dir(how), 0o700); err != nil {
		t.Fatal(err)
	}
	for code, want := range map[string]int{"exit 0": 0, "exit 2": 2, "exit 3": 3, "exit 4": 1, "exit 5": 1, "exit 6": 6, "exit 7": 7, "exit 42": 1, "kill -9 $$": 1} {
		if err := os.WriteFile(how, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		if res, err := run(x, "go", manifest.Values{}).Do(context.Background()); err != nil || res.Code != want {
			t.Errorf("%s: %+v %v, want %d", code, res, err, want)
		}
	}
}

// A query past its time, and a run whose caller is gone, end with what they
// started.
func TestAProgramIsEndedWithWhatItStarted(t *testing.T) {
	// The program it starts leaves the run's output alone, so that only its
	// end, not the output kept open, ends the run.
	x := script(t, "sleep 60 >/dev/null 2>&1 &\necho $! > \"$NESTBOX_EXT_DATA/child\"\ntouch \"$NESTBOX_EXT_DATA/up\"\nwait\n", "")
	up := x.lay.ExtensionData("demo") + "/up"
	childEnded := func(t *testing.T) {
		b, err := os.ReadFile(x.lay.ExtensionData("demo") + "/child")
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 0 {
			t.Fatalf("the child: %q %v", b, err)
		}
		for range 400 { // until it has ended: reaped, or a zombie no one reaps
			if syscall.Kill(pid, 0) != nil || zombie(pid) {
				return
			}
			_ = clock.Sleep(context.Background(), clock.Real(), 5*time.Millisecond)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("the program the script started still runs")
	}
	started := func() {
		for range 3000 { // a host may hold a new file's first start for seconds
			if _, err := os.Stat(up); err == nil {
				return
			}
			_ = clock.Sleep(context.Background(), clock.Real(), 5*time.Millisecond)
		}
		t.Fatal("the script did not start")
	}
	t.Run("time over", func(t *testing.T) {
		clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
		r := run(x, "go", manifest.Values{})
		r.Clock, r.Timeout = clk, r.Command.Limit()
		got := make(chan Result, 1)
		go func() { res, _ := r.Do(context.Background()); got <- res }()
		started()
		clk.BlockUntil(1) // the limit, begun after the start
		clk.Advance(manifest.QueryTimeout)
		if res := <-got; !res.TimedOut || res.Code != 1 {
			t.Errorf("%+v", res)
		}
		childEnded(t)
	})
	_ = os.Remove(up)
	t.Run("stopped", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan Result, 1)
		go func() { res, _ := run(x, "go", manifest.Values{}).Do(ctx); got <- res }()
		started()
		cancel()
		if res := <-got; !res.Stopped || res.Code != 1 {
			t.Errorf("%+v", res)
		}
		childEnded(t)
	})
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

func TestWhatKeepsAnInstalledExtensionFromRunning(t *testing.T) {
	if x := install(t, "notes", example, nil); x.Problem != "" {
		t.Errorf("a setting with a default: %s", x.Problem)
	} else if v, _ := x.Value(x.Manifest.Settings[0]); v != filepath.Join(x.lay.Home, "notes") {
		t.Errorf("the default is %s", v)
	}
	dir := t.TempDir()
	if x := install(t, "gone", filepath.Join(dir, "x"), nil); !strings.Contains(x.Problem, "is missing") || x.Manifest != nil {
		t.Errorf("a folder that is gone: %+v", x)
	}
	m := `{"interface": 1, "name": "a1", "version": "1.0.0", "brief": "b", "settings": [{"key": "host", "ask": "Host"}],
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	x := install(t, "a1", dir, nil)
	if state, reason := x.State(manifest.ThisHost("0.3.0")); state != "problem" || reason != `the setting "host" has no value; run 'nestbox extensions set a1'` {
		t.Errorf("a setting without a value: %s", reason)
	}
	list := List(x.lay, manifest.ThisHost("0.3.0"))
	if len(list) != 1 || !slices.Contains([]string{"a1"}, list[0].Name) {
		t.Errorf("the list is %v", list)
	}
}

// zombie says whether pid has exited and waits to be reaped, as a process
// orphaned in a container whose first process reaps nothing does forever.
// Only Linux shows it here (in /proc); on macOS launchd reaps orphans.
func zombie(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')') // the command name may hold spaces and parentheses
	return i >= 0 && i+2 < len(b) && b[i+2] == 'Z'
}

// example is the extension in the repository that authors start from.
const example = "../../../examples/extensions/notes"
