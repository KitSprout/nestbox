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
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// shaped writes an id made by the command as <id>.
func shaped(p claudePlan, made bool) string {
	s := strings.Join(p.args, " ")
	if made {
		s = strings.ReplaceAll(s, p.session, "<id>")
	}
	return s
}

func TestWhatNestboxClaudeAddsToTheArguments(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in, want string
		listed   bool
		session  string // "<id>" for one the command made
	}{
		{"", "--remote-control --session-id <id>", true, "<id>"},
		{"fix it", "--remote-control --session-id <id> fix it", true, "<id>"},
		{"--model opus", "--remote-control --session-id <id> --model opus", true, "<id>"},
		{"-- mcp", "--remote-control --session-id <id> -- mcp", true, "<id>"},
		{"--continue", "--continue --remote-control", true, ""},
		{"-c hello", "-c hello --remote-control", true, ""},
		{"--resume 1234", "--resume 1234 --remote-control", true, ""},
		{"-r 1234 -- go on", "-r 1234 --remote-control -- go on", true, ""},
		{"--resume=1234 --fork-session", "--resume=1234 --fork-session --remote-control", true, ""},
		{"--from-pr 12", "--from-pr 12 --remote-control", true, ""},
		{"--session-id abc hi", "--session-id abc hi --remote-control", true, "abc"},
		{"--session-id=abc", "--session-id=abc --remote-control", true, "abc"},
		{"--remote-control desk", "--session-id <id> --remote-control desk", true, "<id>"},
		{"--remote-control=desk -c", "--remote-control=desk -c", true, ""},
		{"-p hi", "-p hi", false, ""},
		{"hi --print", "hi --print", false, ""},
		{"-cp hi", "-cp hi", false, ""},
		{"--version", "--version", false, ""},
		{"--help", "--help", false, ""},
		{"--bg do it", "--bg do it", false, ""},
		{"mcp list", "mcp list", false, ""},
		{"doctor", "doctor", false, ""},
		{"daemon status", "daemon status", false, ""},
		{"--rc desk", "--session-id <id> --rc desk", true, "<id>"},
		{"--remote fix", "--remote fix", false, ""},
		{"-r1234 hi", "-r1234 hi --remote-control", true, ""},
	} {
		p := planClaude(strings.Fields(c.in), true, true)
		made := c.session == "<id>"
		if made && len(p.session) != 36 || !made && p.session != c.session {
			t.Errorf("%q: session %q, want %q", c.in, p.session, c.session)
		}
		if got := shaped(p, made); got != c.want || p.listed != c.listed {
			t.Errorf("%q: %q listed %v; want %q %v", c.in, got, p.listed, c.want, c.listed)
		}
	}
	if p := planClaude([]string{"-c"}, false, true); !slices.Equal(p.args, []string{"-c"}) || !p.listed {
		t.Errorf("remote control off: %+v", p)
	}
	if p := planClaude([]string{"hi"}, true, false); !slices.Equal(p.args, []string{"hi"}) || p.listed {
		t.Errorf("no terminal: %+v", p)
	}
}

// opening is a run of nestbox claude: what the warden answers and what the
// command did.
type opening struct {
	here   string // the answer about the place; "" when no warden runs
	refuse bool   // the warden refuses to list the session
	fails  error  // the warden answers every request with it
	hangs  string // the operation the warden never answers
	hung   chan struct{}
	off    Offline
	offErr error
	clk    clock.Clock

	ops  []string
	exe  string
	argv []string
	env  []string
}

func (o *opening) Call(req api.Request) (api.Response, error) {
	if o.here == "" {
		return api.Response{}, &api.Error{Code: CodeWardenDown, Exit: api.ExitWardenDown, Message: "The nestbox warden is not running."}
	}
	o.ops = append(o.ops, req.Op)
	if req.Op == o.hangs {
		close(o.hung)
		select {}
	}
	if o.fails != nil {
		return api.Response{}, o.fails
	}
	if req.Op == opOpened && o.refuse {
		return api.Fail(&api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed}), nil
	}
	return api.Response{V: api.Version, OK: true, Data: json.RawMessage(o.here)}, nil
}

func (o *opening) run(dir string, args ...string) (int, string, string) {
	d := decl.New("app")
	d.Command(decl.Command{Name: "claude", Brief: "open Claude Code here", Synopsis: "nestbox claude [<argument>...]",
		Kind: decl.CommandAction, PassArgs: true})
	var out, errb bytes.Buffer
	code := Run(Env{Decls: []*decl.Decl{d}, Client: o, Clock: o.clk, Stdout: &out, Stderr: &errb, Terminal: true,
		Getwd: func() (string, error) { return dir, nil },
		Environ: func() []string {
			return []string{"HOME=/h", "NESTBOX_ROLE=folder", "CLAUDE_CODE_PLUGIN_DIRS=/p", "DISABLE_UPDATES=0"}
		},
		Exec: func(exe string, argv, env []string) error {
			o.exe, o.argv, o.env = exe, argv, env
			return errors.New("not in a test")
		},
		Offline: func() (Offline, error) { return o.off, o.offErr }}, args)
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
	b, _ := json.Marshal(claudeHere{Folder: folder, Exe: exe, Version: "2.1.330", ConfigDir: "/cfg", RemoteControl: true})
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
		if !slices.Equal(o.ops, []string{opClaudeHere, opOpened}) {
			t.Fatalf("asked the warden %q", o.ops)
		}
		if want := []string{"CLAUDE_CONFIG_DIR=/cfg", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1", "HOME=/h"}; !slices.Equal(o.env, want) {
			t.Fatalf("environment %q, want %q", o.env, want)
		}
	}
	o := &opening{here: answer("web", exe)}
	if o.run("/srv/web", "claude", "mcp", "list"); !slices.Equal(o.argv, []string{exe, "mcp", "list"}) ||
		!slices.Equal(o.ops, []string{opClaudeHere}) {
		t.Fatalf("a command of Claude Code's own: %q, asked %q", o.argv, o.ops)
	}
	o = &opening{here: answer("web", exe)}
	if o.run("/srv/web", "claude", "--", "--help"); !slices.Equal(o.argv, []string{exe, "--help"}) {
		t.Fatalf("Claude Code's help: %q", o.argv)
	}
}

func TestNestboxClaudeDoesNotStartWhereNoFolderIsListed(t *testing.T) {
	t.Parallel()
	specs := []ipc.LaunchSpec{{Folder: "entry", Cwd: "/srv/entry", Exe: executable(t)}}
	for _, o := range []*opening{{here: answer("", executable(t))}, {off: Offline{Specs: specs}}} {
		for _, args := range [][]string{{"claude"}, {"claude", "-p", "hi"}, {"claude", "doctor"}} {
			code, out, errb := o.run("/srv/my notes", args...)
			if code != api.ExitError || o.exe != "" || out != "" {
				t.Fatalf("%q: exit %d, opened %q, printed %q", args, code, o.exe, out)
			}
			if !strings.Contains(errb, "/srv/my notes is not in a folder nestbox lists") ||
				!strings.Contains(errb, `nestbox add "/srv/my notes"`) {
				t.Fatalf("%q says %q", args, errb)
			}
		}
	}
	o := &opening{here: answer("", "")}
	if _, out, _ := o.run("/x", "--json", "claude"); !strings.Contains(out, `"not_found"`) {
		t.Fatalf("--json before the command: %q", out)
	}
}

func TestNestboxClaudeOpensWithoutTheWardenFromTheKeepersState(t *testing.T) {
	t.Parallel()
	exe, trial := executable(t), executable(t)
	specs := []ipc.LaunchSpec{
		{Folder: "entry", Cwd: "/srv/entry", Exe: exe, Env: []string{"CLAUDE_CONFIG_DIR=/cfg"}},
		{Folder: "web", Cwd: "/srv/web", Exe: trial},
	}
	o := &opening{off: Offline{Specs: specs, RemoteControl: false}}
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

func TestNestboxClaudeSaysWhyThereIsNoClaudeCode(t *testing.T) {
	t.Parallel()
	for _, exe := range []string{"", filepath.Join(t.TempDir(), "gone")} {
		o := &opening{here: answer("web", exe)}
		if code, _, errb := o.run("/srv/web", "claude"); code != api.ExitNoClaude || !strings.Contains(errb, "nestbox update run") {
			t.Fatalf("%q: exit %d, %q", exe, code, errb)
		}
		o = &opening{off: Offline{Specs: []ipc.LaunchSpec{{Folder: "entry", Cwd: "/srv/web", Exe: exe}}}}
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
	specs := []ipc.LaunchSpec{{Folder: "entry", Cwd: "/srv/web", Exe: exe}}
	for _, op := range []string{opClaudeHere, opOpened} {
		clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
		o := &opening{here: answer("web", exe), off: Offline{Specs: specs}, hangs: op, hung: make(chan struct{}), clk: clk}
		done := make(chan string, 1)
		go func() { _, _, errb := o.run("/srv/web", "claude"); done <- errb }()
		select {
		case <-o.hung:
		case errb := <-done:
			t.Fatalf("%s was never asked: %s", op, errb)
		}
		clk.BlockUntil(1)
		clk.Advance(claudeTimeout)
		errb := <-done
		if o.exe != exe || strings.Contains(errb, "does not answer") != (op == opClaudeHere) {
			t.Errorf("%s: opened %q, said %q", op, o.exe, errb)
		}
	}
}

func TestNestboxClaudeOpensWithoutAWardenThatRefusesButNotForAnotherUsersHost(t *testing.T) {
	t.Parallel()
	exe := executable(t)
	specs := []ipc.LaunchSpec{{Folder: "entry", Cwd: "/srv/web", Exe: exe}}
	for code, opens := range map[string]bool{api.CodeUnknownOp: true, api.CodeStarting: true, CodeOtherUser: false, CodeNotInstalled: false} {
		o := &opening{here: "{}", off: Offline{Specs: specs}, fails: &api.Error{Code: code, Exit: api.ExitNotAllowed, Message: "No."}}
		if o.run("/srv/web", "claude"); (o.exe != "") != opens {
			t.Errorf("%s: opened %q", code, o.exe)
		}
	}
}
