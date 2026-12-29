package claudecheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
)

// answering is a Claude Code that prints what a good one prints, but for the
// commands in says; it counts how often each was asked.
type answering struct {
	says  map[string]claudecli.Printed
	fails map[string]error
	asked map[string]int
}

func (a *answering) Version(context.Context) (claudecli.Version, error) {
	return claudecli.ParseVersion("2.1.358")
}

func (a *answering) Short(_ context.Context, args ...string) (claudecli.Printed, error) {
	cmd := strings.Join(args, " ")
	if a.asked == nil {
		a.asked = map[string]int{}
	}
	a.asked[cmd]++
	if err := a.fails[cmd]; err != nil {
		return claudecli.Printed{}, err
	}
	if r, ok := a.says[cmd]; ok {
		return r, nil
	}
	return claudecli.Printed{Stdout: fakeclaude.CheckOutput(args...)}, nil
}

const (
	askHelp    = "remote-control --help"
	askClaude  = "--help"
	askLogin   = "auth status --json"
	askEnds    = "auth status --text"
	askDaemon  = "daemon --help"
	askPlugin  = "plugin --help"
	askTrust   = "workspace-trust --json --trust-only"
	fullLogin  = `{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-30T10:00:00Z", "email": "sam@example.com", "orgId": "org-1"}`
	windowText = "Login method: Claude Max account\nSign-in ends: between 2026-12-28 and 2026-12-30 (2026-12-30T10:00:00.000Z)\n"
)

// program is a program file that holds the texts.
func program(t *testing.T, texts ...string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(exe, []byte("x"+strings.Join(texts, "\x00")+"x"), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func find(t *testing.T, p Program, exe, version string) map[string]Finding {
	t.Helper()
	list, err := Find(context.Background(), p, exe, mustVersion(t, version), OfExecutable())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Finding{}
	for _, f := range list {
		out[f.Capability] = f
	}
	if len(list) != len(OfExecutable()) || len(out) != len(list) {
		t.Fatalf("%d findings for %d capabilities", len(list), len(OfExecutable()))
	}
	return out
}

// notYet is what no version of Claude Code has had so far.
const notYet = "own_service"

func whole() *answering {
	return &answering{says: map[string]claudecli.Printed{askLogin: {Stdout: []byte(fullLogin)}, askEnds: {Stdout: []byte(windowText)}}}
}

func TestAGoodVersionHasEveryCapability(t *testing.T) {
	p := whole()
	got := find(t, p, program(t, claudetext.KeepEnvironment, claudetext.ConsentKey, claudetext.HostPointer), "2.1.358")
	for _, c := range OfExecutable() {
		want := Yes
		if c.Name == notYet {
			want = No
		}
		if f := got[c.Name]; f.Result != want || f.By != c.Found {
			t.Errorf("%s: %+v", c.Name, f)
		}
	}
	for cmd, n := range p.asked {
		if n != 1 {
			t.Errorf("%q was run %d times", cmd, n)
		}
	}
	if d := got["start_options"].Detail; !slices.Contains(d, "--capacity") || !slices.Contains(d, "--no-create-session-in-dir") {
		t.Errorf("the options read: %q", d)
	}
	if d := got["permission_mode"].Detail; !slices.Equal(d, []string{"acceptEdits", "auto", "bypassPermissions", "default", "dontAsk", "plan"}) {
		t.Errorf("the modes read: %q", d)
	}
	if d := got["usage_options"].Detail; !slices.Contains(d, "--no-session-persistence") {
		t.Errorf("the options of claude read: %q", d)
	}
	if d := got["command_names"].Detail; !slices.Contains(d, "mcp") || !slices.Contains(d, "upgrade") || slices.Contains(d, "prompt") {
		t.Errorf("the commands read: %q", d)
	}
}

func TestWhatAVersionLacksIsFoundOutByEachWay(t *testing.T) {
	out := func(s string) claudecli.Printed { return claudecli.Printed{Stdout: []byte(s)} }
	without := func(help, option string) claudecli.Printed {
		var kept []string
		for _, l := range strings.Split(string(fakeclaude.CheckOutput(strings.Fields(help)...)), "\n") {
			if !strings.Contains(l, option) {
				kept = append(kept, l)
			}
		}
		return out(strings.Join(kept, "\n"))
	}
	both := []string{claudetext.KeepEnvironment, claudetext.ConsentKey, claudetext.HostPointer}
	refused := claudecli.Printed{Stderr: []byte("error: unknown option '--json'"), Code: 1}
	for _, c := range []struct {
		what, version string
		says          map[string]claudecli.Printed
		texts         []string
		lacks         []string
	}{
		{"an older version", "2.1.339", nil, both, []string{"account_stop", "model_window"}},
		{"between the two", "2.1.340", nil, both, []string{"model_window"}},
		{"no option of a service", "2.1.358", map[string]claudecli.Printed{askHelp: without(askHelp, "--capacity")}, both, []string{"start_options"}},
		{"no modes", "2.1.358", map[string]claudecli.Printed{askHelp: without(askHelp, "acceptEdits")}, both, []string{"permission_mode"}},
		{"no option of a usage read", "2.1.358", map[string]claudecli.Printed{askClaude: without(askClaude, "--no-session-persistence")}, both, []string{"usage_options"}},
		{"no command in the help", "2.1.358", map[string]claudecli.Printed{askClaude: without(askClaude, "Commands:")}, both, []string{"command_names", "background_session"}},
		{"no way to open one in the background", "2.1.358", map[string]claudecli.Printed{askClaude: without(askClaude, "  --bg, --background")}, both, []string{"background_session"}},
		{"no command of a plugin", "2.1.358", map[string]claudecli.Printed{askPlugin: without(askPlugin, "  uninstall|remove")}, both, []string{"plugin_by_hand"}},
		{"no text", "2.1.358", nil, both[1:], []string{"keep_environment"}},
		{"no file of a service without a session", "2.1.358", nil, both[:2], []string{"first_session"}},
		{"nor the other", "2.1.358", nil, nil, []string{"keep_environment", "consent_key", "first_session"}},
		{"no loggedIn", "2.1.358", map[string]claudecli.Printed{askLogin: out(`{"authMethod": "claude.ai"}`)}, both, []string{"login_state"}},
		{"no method", "2.1.358", map[string]claudecli.Printed{askLogin: out(`{"loggedIn": true}`)}, both, []string{"login_state"}},
		{"no end", "2.1.358", map[string]claudecli.Printed{askLogin: out(`{"loggedIn": true, "authMethod": "claude.ai", "email": "a", "orgId": "b"}`)},
			both, []string{"login_end"}},
		{"an end in another form", "2.1.358", map[string]claudecli.Printed{askLogin: out(strings.Replace(fullLogin, "2026-12-30T10:00:00Z", "in two days", 1))}, both, []string{"login_end"}},
		{"a login whose end is not known", "2.1.358", map[string]claudecli.Printed{askEnds: out("Login method: Claude Max account\n"),
			askLogin: out(strings.Replace(fullLogin, `"2026-12-30T10:00:00Z"`, "null", 1))}, both, nil},
		{"no address", "2.1.358", map[string]claudecli.Printed{askLogin: out(strings.Replace(fullLogin, "email", "mail", 1))}, both, []string{"account_identity"}},
		{"a login without an organization", "2.1.358", map[string]claudecli.Printed{askLogin: out(strings.Replace(fullLogin, "orgId", "org", 1))}, both, nil},
		{"an organization without its id", "2.1.358", map[string]claudecli.Printed{askLogin: out(strings.Replace(fullLogin, "orgId", "orgName", 1))}, both, []string{"account_identity"}},
		{"no window", "2.1.358", map[string]claudecli.Printed{askEnds: out("Login method: Claude Max account\nSign-in ends: soon\n")}, both, []string{"login_end_early"}},
		{"no question of trust", "2.1.358", map[string]claudecli.Printed{askTrust: refused}, both, []string{"trust_query"}},
		{"another answer of trust", "2.1.358", map[string]claudecli.Printed{askTrust: out(`{"trust": true}`)}, both, []string{"trust_query"}},
	} {
		p := whole()
		for cmd, r := range c.says {
			p.says[cmd] = r
		}
		var lacks []string
		got := find(t, p, program(t, c.texts...), c.version)
		for _, d := range OfExecutable() {
			f := got[d.Name]
			if f.Result == No && d.Name != notYet {
				lacks = append(lacks, d.Name)
				if f.By != d.Found {
					t.Errorf("%s: %s was found out by %q", c.what, d.Name, f.By)
				}
			}
		}
		if !slices.Equal(lacks, c.lacks) {
			t.Errorf("%s: lacks %q, want %q", c.what, lacks, c.lacks)
		}
	}
}

// A command that gave no answer, or an error in the place of one, and a file
// that cannot be read say nothing of a version: unknown, told by nothing, so
// that it is looked at again.
func TestNoAnswerIsNoVerdict(t *testing.T) {
	exe := program(t, claudetext.KeepEnvironment, claudetext.ConsentKey, claudetext.HostPointer)
	backend := claudecli.Printed{Stdout: []byte("API Error: 503")}
	account := []string{"login_state", "login_end", "login_end_early", "account_identity"}
	broken := claudecli.Printed{Stderr: []byte("cannot read its settings"), Code: 1}
	for _, c := range []struct {
		what    string
		fails   string
		says    map[string]claudecli.Printed
		exe     string
		unknown []string
	}{
		{"the service's help", askHelp, nil, exe, []string{"start_options", "permission_mode"}},
		{"an error for the service's help", "", map[string]claudecli.Printed{askHelp: broken}, exe, []string{"start_options", "permission_mode"}},
		{"an empty help", "", map[string]claudecli.Printed{askHelp: {}}, exe, []string{"start_options", "permission_mode"}},
		{"the help of claude", askClaude, nil, exe, []string{"usage_options", "command_names", "background_session"}},
		{"an error for the help of claude", "", map[string]claudecli.Printed{askClaude: broken}, exe, []string{"usage_options", "command_names", "background_session"}},
		{"the login", askLogin, nil, exe, account},
		{"an error for the login", "", map[string]claudecli.Printed{askLogin: broken}, exe, account},
		{"another exit code", "", map[string]claudecli.Printed{askLogin: {Stdout: []byte(`{}`), Code: 2}}, exe,
			account},
		{"the login's text", askEnds, nil, exe, []string{"login_end_early"}},
		{"an error for the login's text", "", map[string]claudecli.Printed{askEnds: broken}, exe, []string{"login_end_early"}},
		{"the help of the daemon", askDaemon, nil, exe, []string{"own_service"}},
		{"an error for the help of the daemon", "", map[string]claudecli.Printed{askDaemon: broken}, exe, []string{"own_service"}},
		{"the help of the plugins", askPlugin, nil, exe, []string{"plugin_by_hand"}},
		{"an error for the help of the plugins", "", map[string]claudecli.Printed{askPlugin: broken}, exe, []string{"plugin_by_hand"}},
		{"the trust", askTrust, nil, exe, []string{"trust_query"}},
		{"an error for the trust", "", map[string]claudecli.Printed{askTrust: broken}, exe, []string{"trust_query"}},
		{"an error of the backend, for the trust", "", map[string]claudecli.Printed{askTrust: backend}, exe, []string{"trust_query"}},
		{"nothing for the trust", "", map[string]claudecli.Printed{askTrust: {}}, exe, []string{"trust_query"}},
		{"an error of the backend, for the login", "", map[string]claudecli.Printed{askLogin: backend}, exe, account},
		{"nothing for the login", "", map[string]claudecli.Printed{askLogin: {}}, exe, account},
		{"an error of the backend, for the login's text", "", map[string]claudecli.Printed{askEnds: backend}, exe, []string{"login_end_early"}},
		{"nothing for the login's text", "", map[string]claudecli.Printed{askEnds: {}}, exe, []string{"login_end_early"}},
		{"the program file", "", nil, filepath.Join(t.TempDir(), "none"), []string{"keep_environment", "consent_key", "first_session"}},
	} {
		p := whole()
		p.fails = map[string]error{c.fails: claudecli.ErrNoAnswer}
		for cmd, r := range c.says {
			p.says[cmd] = r
		}
		var unknown []string
		got := find(t, p, c.exe, "2.1.358")
		for _, d := range OfExecutable() {
			f := got[d.Name]
			if f.Result == No && d.Name != notYet {
				t.Errorf("%s: %s is no", c.what, d.Name)
			}
			if f.Result == Unknown {
				unknown = append(unknown, d.Name)
				if f.By != "" {
					t.Errorf("%s: %s is unknown, and told by %q", c.what, d.Name, f.By)
				}
			}
		}
		if !slices.Equal(unknown, c.unknown) {
			t.Errorf("%s: unknown %q, want %q", c.what, unknown, c.unknown)
		}
	}
}

// Without a login with an account the status answers and says nothing of an
// account or of an end: unknown, but told, so that it is not asked again.
func TestAStatusWithoutAnAccountTellsNothingOfOne(t *testing.T) {
	exe := program(t, claudetext.KeepEnvironment, claudetext.ConsentKey, claudetext.HostPointer)
	for _, c := range []struct {
		what   string
		status claudecli.Printed
		state  Result
	}{
		{"logged out", claudecli.Printed{Stdout: []byte(`{"loggedIn": false, "authMethod": "none", "loginExpiresAt": null}`), Code: 1}, Yes},
		{"logged out, and no more", claudecli.Printed{Stdout: []byte(`{"loggedIn": false}`), Code: 1}, Unknown},
		{"a login by a token", claudecli.Printed{Stdout: []byte(`{"loggedIn": true, "authMethod": "oauth_token", "loginExpiresAt": null}`)}, Yes},
	} {
		p := whole()
		p.says[askLogin] = c.status
		got := find(t, p, exe, "2.1.358")
		if f := got["login_state"]; f.Result != c.state || f.By != decl.FoundByAnswer {
			t.Errorf("%s: %+v", c.what, f)
		}
		for _, name := range []string{"login_end", "login_end_early", "account_identity"} {
			if f := got[name]; f.Result != Unknown || f.By != decl.FoundByAnswer {
				t.Errorf("%s: %+v", c.what, f)
			}
		}
		if p.asked[askEnds] != 0 {
			t.Errorf("%s: the window was asked for", c.what)
		}
	}
}

func TestACancelledLookGivesAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Find(ctx, whole(), program(t), mustVersion(t, "2.1.358"), OfExecutable()); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
}

// The verification and the look after it share what the executable printed.
func TestACommandIsRunOnceForBoth(t *testing.T) {
	p := whole()
	o := Once(p)
	if err := Verify(context.Background(), o, mustVersion(t, "2.1.358"), nil); err != nil {
		t.Fatal(err)
	}
	find(t, o, program(t), "2.1.358")
	if p.asked[askHelp] != 1 || p.asked[askLogin] != 1 {
		t.Errorf("asked %v", p.asked)
	}
	p.fails = map[string]error{"plugin list": claudecli.ErrNoAnswer}
	for range 2 {
		_, _ = o.Short(context.Background(), "plugin", "list")
	}
	if p.asked["plugin list"] != 2 {
		t.Error("a command that gave no answer was not run again")
	}
}

func TestEveryCapabilityHasTheMeansToFindItOut(t *testing.T) {
	if slices.ContainsFunc(Needed(), func(c decl.Capability) bool { return c.Name == "command_names" }) {
		t.Error("a version is held for the names of its commands")
	}
	for _, c := range OfExecutable() {
		_, help := helps[c.Name]
		_, answer := answers[c.Name]
		_, text := texts[c.Name]
		if help != (c.Found == decl.FoundByHelp) || answer != (c.Found == decl.FoundByAnswer) || text != (c.Found == decl.FoundByText) || finders[c.Found] == nil {
			t.Errorf("%s, found by its %s: help %v, answer %v, text %v", c.Name, c.Found, help, answer, text)
		}
	}
	if o := usageOptions(); len(o) < 9 || slices.Contains(o, "--max-turns") || slices.Contains(o, "haiku") {
		t.Errorf("the options of a usage read: %q", o)
	}
}

// realClaude names real Claude Code executables, as in claudecli's tests.
const realClaude = "NESTBOX_REAL_CLAUDE"

// Each real Claude Code from the minimum on has what its version, its help, its
// answers and its program file tell. The home is the test's own, so there is no
// login, and nothing is said of an account.
func TestARealClaudeCodeHasEveryCapability(t *testing.T) {
	exes := filepath.SplitList(os.Getenv(realClaude))
	if len(exes) == 0 {
		t.Skip(realClaude + " names no real Claude Code")
	}
	for _, exe := range exes {
		home := t.TempDir()
		c, err := claudecli.New(exe, []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "DISABLE_AUTOUPDATER=1"}, clock.Real(), nil)
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.Version(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := Verify(context.Background(), c, v, nil); err != nil {
			t.Error(err)
		}
		got := find(t, c, exe, v.String())
		for _, d := range OfExecutable() {
			f := got[d.Name]
			t.Logf("%s %s: %s, by %q, %d in its list", v, d.Name, f.Result, f.By, len(f.Detail))
			switch d.Name {
			case "login_end", "login_end_early", "account_identity":
				if f.Result != Unknown || f.By != d.Found {
					t.Errorf("%s %s without a login: %+v", v, d.Name, f)
				}
			case "account_stop", "model_window": // the version's number says it
			case notYet:
				if f.Result != No || f.By != d.Found {
					t.Errorf("%s %s: %+v; a version that has it is worth a look at what it does", v, d.Name, f)
				}
			default:
				if f.Result != Yes {
					t.Errorf("%s %s: %+v", v, d.Name, f)
				}
			}
		}
	}
}
