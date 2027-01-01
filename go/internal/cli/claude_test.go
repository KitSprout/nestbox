package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// opening is a run of nestbox claude: what the warden answers and what the
// command did.
type opening struct {
	here   string // the answer about the place; "" when no warden runs
	refuse bool   // the warden refuses to list the session
	fails  error  // the warden answers every request with it
	hangs  string // the operation the warden never answers
	hung   chan struct{}
	off    console.Offline
	offErr error
	clk    clock.Clock

	ops  []string
	exe  string
	argv []string
	env  []string
}

func (o *opening) Call(req api.Request) (api.Response, error) {
	if o.here == "" {
		return api.Response{}, &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: "nestbox's background process is not running."}
	}
	o.ops = append(o.ops, req.Op)
	if req.Op == o.hangs {
		close(o.hung)
		select {}
	}
	if o.fails != nil {
		return api.Response{}, o.fails
	}
	if req.Op == "sessions_open" && o.refuse {
		return api.Fail(&api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed}), nil
	}
	return api.Response{V: api.Version, OK: true, Data: json.RawMessage(o.here)}, nil
}

func (o *opening) run(dir string, args ...string) (int, string, string) {
	d := decl.New("app")
	d.Command(decl.Command{Name: "claude", Brief: "open Claude Code here", Synopsis: "nestbox claude [<argument>...]",
		Kind: decl.CommandAction, PassArgs: true})
	d.ServiceKind(decl.ServiceKind{Name: ipc.KindEntry, Doc: "The entry's.", Online: true}, decl.ServiceKind{Name: ipc.KindFolder, Doc: "A folder's.", Online: true},
		decl.ServiceKind{Name: ipc.KindExtension, Doc: "An extension's."})
	var out, errb bytes.Buffer
	code := Run(console.Env{Decls: []*decl.Decl{d}, Client: o, Clock: o.clk, Stdout: &out, Stderr: &errb, Terminal: true,
		Getwd: func() (string, error) { return dir, nil },
		Environ: func() []string {
			return []string{"HOME=/h", "NESTBOX_ROLE=folder", "CLAUDE_CODE_PLUGIN_DIRS=/p", "DISABLE_UPDATES=0"}
		},
		Exec: func(exe string, argv, env []string) error {
			o.exe, o.argv, o.env = exe, argv, env
			return errors.New("not in a test")
		},
		Offline: func() (console.Offline, error) { return o.off, o.offErr }}, args)
	return code, out.String(), errb.String()
}

func executable(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func answer(folder, exe string) string {
	b, _ := json.Marshal(map[string]any{"folder": folder, "exe": exe, "version": "2.1.350", "config_dir": "/cfg", "remote_control": true})
	return string(b)
}

func TestNestboxClaudeOpensTheVerifiedVersionInAListedFolder(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	for _, refuse := range []bool{false, true} {
		o := &opening{here: answer("web", exe), refuse: refuse}
		_, out, _ := o.run("/srv/web", "claude", "--json", "hi")
		if o.exe != exe || o.argv[0] != exe || !slices.Equal(o.argv[len(o.argv)-2:], []string{"--json", "hi"}) ||
			!slices.Contains(o.argv, "--remote-control") || out != "" {
			t.Fatalf("opened %s %q, printed %q", o.exe, o.argv, out)
		}
		if !slices.Equal(o.ops, []string{"claude_here", "sessions_open"}) {
			t.Fatalf("asked the warden %q", o.ops)
		}
		if want := []string{"CLAUDE_CONFIG_DIR=/cfg", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1", "HOME=/h"}; !slices.Equal(o.env, want) {
			t.Fatalf("environment %q, want %q", o.env, want)
		}
	}
	o := &opening{here: answer("web", exe)}
	if o.run("/srv/web", "claude", "mcp", "list"); !slices.Equal(o.argv, []string{exe, "mcp", "list"}) ||
		!slices.Equal(o.ops, []string{"claude_here"}) {
		t.Fatalf("a command of Claude Code's own: %q, asked %q", o.argv, o.ops)
	}
	o = &opening{here: answer("web", exe)}
	if o.run("/srv/web", "claude", "--", "--help"); !slices.Equal(o.argv, []string{exe, "--help"}) {
		t.Fatalf("Claude Code's help: %q", o.argv)
	}
}

func TestNestboxClaudeDoesNotStartWhereNoFolderIsListed(t *testing.T) {
	t.Parallel()
	specs := []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/entry", Exe: executable(t)}}
	for _, o := range []*opening{{here: answer("", executable(t))}, {off: console.Offline{Specs: specs}}} {
		for _, args := range [][]string{{"claude"}, {"claude", "-p", "hi"}, {"claude", "doctor"}} {
			code, out, errb := o.run("/srv/my notes", args...)
			if code != api.ExitError || o.exe != "" || out != "" {
				t.Fatalf("%q: exit %d, opened %q, printed %q", args, code, o.exe, out)
			}
			if !strings.Contains(errb, "/srv/my notes is not in a folder nestbox lists") ||
				!strings.Contains(errb, `nestbox add /srv/my\ notes'`) {
				t.Fatalf("%q says %q", args, errb)
			}
		}
	}
	o := &opening{here: answer("", "")}
	if _, _, errb := o.run("/srv/wow!", "claude"); !strings.Contains(errb, `'nestbox add /srv/wow\!'`) {
		t.Fatalf("a path with a sign of the shell: %q", errb)
	}
	if _, out, _ := o.run("/x", "--json", "claude"); !strings.Contains(out, `"not_found"`) {
		t.Fatalf("--json before the command: %q", out)
	}
}

func TestNestboxClaudeOpensWithoutTheWardenFromTheKeepersState(t *testing.T) {
	t.Parallel()
	exe, trial := executable(t), executable(t)
	specs := []ipc.LaunchSpec{
		{Service: ipc.Folder("entry"), Cwd: "/srv/entry", Exe: exe, Env: []string{"CLAUDE_CONFIG_DIR=/cfg"}},
		{Service: ipc.Folder("web"), Cwd: "/srv/web", Exe: trial},
		{Service: ipc.Extension("web"), Cwd: "/srv/web/src", Exe: "/no/claude"}, // is no place to open a session in
		{Service: ipc.Extension("entry"), Cwd: "/srv/data", Exe: "/no/claude"},
	}
	slices.Reverse(specs)
	o := &opening{off: console.Offline{Specs: specs, RemoteControl: false}}
	_, _, errb := o.run("/srv/web/src", "claude", "-c")
	if !slices.Equal(o.argv, []string{exe, "-c"}) || !slices.Contains(o.env, "CLAUDE_CONFIG_DIR=/cfg") {
		t.Fatalf("opened %q with %q", o.argv, o.env)
	}
	if !strings.Contains(errb, "nestbox is not running or does not answer") {
		t.Fatalf("said %q", errb)
	}
	o = &opening{offErr: errors.New("no state file")}
	if code, _, errb := o.run("/srv/web", "claude"); code != api.ExitWardenDown || o.exe != "" || !strings.Contains(errb, "not running") {
		t.Fatalf("nothing to go by: exit %d, %q", code, errb)
	}
}

// The names of the commands come with the answer; an older warden gives none,
// and without a warden the built-in list holds.
func TestNestboxClaudeTakesTheNamesOfTheCommandsFromTheAnswer(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	named, _ := json.Marshal(map[string]any{"folder": "web", "exe": exe, "version": "2.1.350", "remote_control": true,
		"commands": []string{"frob"}})
	specs := []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/web", Exe: exe}}
	for _, c := range []struct {
		what  string
		o     *opening
		word  string
		asked []string
	}{
		{"named", &opening{here: string(named)}, "frob", []string{"claude_here"}},
		{"named, a built-in one", &opening{here: string(named)}, "mcp", []string{"claude_here"}},
		{"an older warden", &opening{here: answer("web", exe)}, "frob", []string{"claude_here", "sessions_open"}},
		{"an older warden, a built-in one", &opening{here: answer("web", exe)}, "mcp", []string{"claude_here"}},
		{"no warden", &opening{off: console.Offline{Specs: specs}}, "mcp", nil},
	} {
		c.o.run("/srv/web", "claude", c.word)
		command := !slices.Contains(c.asked, "sessions_open")
		if slices.Equal(c.o.argv, []string{exe, c.word}) != command || !slices.Equal(c.o.ops, c.asked) {
			t.Errorf("%s: %q, asked %q", c.what, c.o.argv, c.o.ops)
		}
	}
}

// The list can name a folder in other letters than the disk does.
func TestNestboxClaudeOpensInAFolderListedInOtherLetters(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "Web")
	listed := filepath.Join(filepath.Dir(dir), "WEB")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(listed); err != nil {
		t.Skip("the file system tells letter cases apart")
	}
	exe := executable(t)
	o := &opening{off: console.Offline{Specs: []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/entry", Exe: exe}, {Service: ipc.Folder("web"), Cwd: listed}}}}
	if _, _, errb := o.run(dir, "claude"); o.exe != exe {
		t.Errorf("opened %q: %s", o.exe, errb)
	}
}

func TestNestboxClaudeSaysWhyThereIsNoClaudeCode(t *testing.T) {
	t.Parallel()
	for _, exe := range []string{"", filepath.Join(t.TempDir(), "gone")} {
		o := &opening{here: answer("web", exe)}
		if code, _, errb := o.run("/srv/web", "claude"); code != api.ExitNoClaude || !strings.Contains(errb, "'nestbox update'") {
			t.Fatalf("%q: exit %d, %q", exe, code, errb)
		}
		o = &opening{off: console.Offline{Specs: []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/web", Exe: exe}}}}
		if code, _, errb := o.run("/srv/web", "claude"); code != api.ExitNoClaude || !strings.Contains(errb, "nestbox install") {
			t.Fatalf("%q without a warden: exit %d, %q", exe, code, errb)
		}
	}
}

func TestNestboxClaudesOwnHelpComesOnlyAsTheFirstArgument(t *testing.T) {
	t.Parallel()
	o := &opening{here: answer("web", executable(t))}
	code, out, _ := o.run("/srv/web", "claude", "--help")
	if code != 0 || o.exe != "" || !strings.Contains(out, "Usage: nestbox claude") || strings.Contains(out, "--json") {
		t.Fatalf("exit %d, opened %q, %q", code, o.exe, out)
	}
}

func TestNestboxClaudeGoesRoundAWardenThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	specs := []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/web", Exe: exe}}
	for _, op := range []string{"claude_here", "sessions_open"} {
		clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
		o := &opening{here: answer("web", exe), off: console.Offline{Specs: specs}, hangs: op, hung: make(chan struct{}), clk: clk}
		done := make(chan string, 1)
		go func() { _, _, errb := o.run("/srv/web", "claude"); done <- errb }()
		select {
		case <-o.hung:
		case errb := <-done:
			t.Fatalf("%s was never asked: %s", op, errb)
		}
		clk.BlockUntil(1)
		clk.Advance(5 * time.Second) // how long nestbox claude waits for an answer
		errb := <-done
		if o.exe != exe || strings.Contains(errb, "does not answer") != (op == "claude_here") {
			t.Errorf("%s: opened %q, said %q", op, o.exe, errb)
		}
	}
}

func TestNestboxClaudeOpensWithoutAWardenThatRefusesButNotForAnotherUsersHost(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	specs := []ipc.LaunchSpec{{Service: ipc.Folder("entry"), Cwd: "/srv/web", Exe: exe}}
	for code, opens := range map[string]bool{api.CodeUnknownOp: true, api.CodeStarting: true, console.CodeOtherUser: false, console.CodeNotInstalled: false} {
		o := &opening{here: "{}", off: console.Offline{Specs: specs}, fails: &api.Error{Code: code, Exit: api.ExitNotAllowed, Message: "No."}}
		if o.run("/srv/web", "claude"); (o.exe != "") != opens {
			t.Errorf("%s: opened %q", code, o.exe)
		}
	}
}
