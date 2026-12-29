package app

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/cli"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
)

// pressed gives one key at each read, as a terminal does, and then waits for
// end, if there is one.
type pressed struct {
	keys []string
	end  chan struct{}
}

func (p *pressed) Read(b []byte) (int, error) {
	if len(p.keys) == 0 {
		if p.end != nil {
			<-p.end
		}
		return 0, io.EOF
	}
	n := copy(b, p.keys[0])
	p.keys = p.keys[1:]
	return n, nil
}

// menuHost is a warden with every setting of the program and one folder.
type menuHost struct {
	*coretest.Harness
	env     cli.Env
	journal string
}

func newMenuHost(t *testing.T) *menuHost {
	t.Helper()
	m := &menuHost{}
	mods := []core.Module{changes.New(changes.WithManagedDir(filepath.Join(t.TempDir(), "none"))),
		programKeys{versions: map[string]string{core.EntryFolder: "2.1.345", "journal": "2.1.345"}}}
	m.Harness = coretest.New(t, coretest.Options{Folders: []string{"journal"}, Before: func(l layout.Layout) {
		m.journal = filepath.Join(filepath.Dir(l.ConfigDir), "git", "journal")
		writeText(t, l.HostSettings(), "schema = 2\nhost_name = \"studio\"\n")
		writeText(t, l.FolderSettings(), "schema = 2\n\n[[folder]]\nshort = \"journal\"\npath = \""+m.journal+"\"\n")
		writeText(t, l.UserSettings(), `{"model":"opus"}`)
	}}, mods...)
	t.Setenv("HOME", m.Layout.Home)
	m.Settle()
	clk, stop := clocktest.Pumped()
	t.Cleanup(stop)
	m.env = cli.Env{Decls: core.Decls(mods...), Client: harnessTerminal{m.Harness}, Terminal: true, Layout: m.Layout, Zone: time.UTC,
		Clock: clk, KeysMode: func() (func(), error) { return func() {}, nil }}
	return m
}

var (
	oneKey   = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z~]|(?s:.)`)
	screened = regexp.MustCompile(`(?s)\x1b\[\?25l.*\x1b\[\?25h`)
)

// run runs a command with the keys pressed and gives what stays on the screen
// after the menu, and all that was shown.
func (m *menuHost) run(keys string, args ...string) (code int, left, all string) {
	var out strings.Builder
	env := m.env
	env.Stdin, env.Stdout, env.Stderr = &pressed{keys: oneKey.FindAllString(keys, -1)}, &out, &out
	code = cli.Run(env, args)
	return code, screened.ReplaceAllString(out.String(), ""), out.String()
}

func (m *menuHost) file(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// records are the changes, the newest first.
func (m *menuHost) records(t *testing.T) []change.RecordReply {
	t.Helper()
	var list change.ListReply
	m.Decode(m.Call(coretest.Terminal(), true, coredecl.OpList, map[string]any{"all": true}), &list)
	return list.Changes
}

// states are the states of every change, the newest first.
func (m *menuHost) states(t *testing.T) string {
	t.Helper()
	var out []string
	for _, c := range m.records(t) {
		out = append(out, c.State)
	}
	return strings.Join(out, " ")
}

const (
	keyUp, keyDown, keyEnter, keyEsc, keyBack = "\x1b[A", "\x1b[B", "\r", "\x1b", "\x7f"
)

func TestSettingsSetWithoutAKeyChangesSettingsInAMenu(t *testing.T) {
	m := newMenuHost(t)
	keys := "backup.sched" + keyEnter + strings.Repeat(keyBack, 5) + "04:15" + keyEnter + keyEsc + // the time of the backup
		"journal" + keyEnter + keyDown + keyEnter + strings.Repeat(keyBack, 4) + "haiku" + keyEnter + keyEsc + keyEsc + // journal's model
		keyEsc + keyEnter // save
	code, left, all := m.run(keys, "settings", "set")
	if code != 0 || left != "2 settings were changed.\n" {
		t.Fatalf("%d %q\n%s", code, left, all)
	}
	if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, `schedule = "04:15"`) {
		t.Errorf("host settings:\n%s", s)
	}
	if s := m.file(t, filepath.Join(m.journal, ".claude", "settings.local.json")); !strings.Contains(s, `"model": "haiku"`) {
		t.Errorf("journal's settings:\n%s", s)
	}
	for _, s := range []string{"Settings of studio", "03:30 → 04:15", "opus → haiku", "Save these changes?", "File: ~/git/journal/.claude/settings.local.json"} {
		if !strings.Contains(all, s) {
			t.Errorf("%q was not shown", s)
		}
	}
	if s := m.states(t); s != "applied" {
		t.Errorf("changes: %s", s)
	}
}

// Settings that need no yes are saved by Save without another question. One among them
// that needs it has all of them listed first.
func TestTheMenuAsksOnlyWhereASettingNeedsTheYes(t *testing.T) {
	m := newMenuHost(t)
	turn := "usage.record" + keyEnter + keyEsc // the search ends, the first row is chosen
	save := keyUp + keyUp + keyEnter
	code, left, all := m.run(turn+save, "settings", "set")
	if code != 0 || left != "usage.record is false.\n" || strings.Contains(all, "Save these changes?") || m.states(t) != "applied" {
		t.Errorf("%d %q, changes %s\n%s", code, left, m.states(t), all)
	}
	if s := m.file(t, m.Layout.HostSettings()); !strings.Contains(s, "record = false") {
		t.Errorf("host settings:\n%s", s)
	}
	both := turn + "actions.unatt" + keyEnter + keyEsc
	code, left, all = m.run(both+save+"\x03", "settings", "set")
	if code != 0 || left != "Nothing was changed.\n" || !strings.Contains(all, "Save these changes?") {
		t.Errorf("%d %q\n%s", code, left, all)
	}
	code, left, all = m.run(both+save+keyEnter, "settings", "set")
	if code != 0 || left != "2 settings were changed.\n" || !strings.Contains(all, "Save these changes?") {
		t.Errorf("%d %q\n%s", code, left, all)
	}
}

// Esc is what people press to get out: with changes it lists them, whatever they are,
// and saves nothing by itself, nor proposes it.
func TestEscWithChangesNeverSavesByItself(t *testing.T) {
	m := newMenuHost(t)
	before := m.file(t, m.Layout.HostSettings())
	out := "usage.record" + keyEnter + keyEsc + keyEsc
	for name, keys := range map[string]string{"discarded": out + keyUp + keyEnter, "ctrl-c": out + "\x03", "the end of the keys": out,
		"back, then cancelled": out + keyEsc + keyUp + keyEnter} {
		code, left, all := m.run(keys, "settings", "set")
		if code != 0 || left != "Nothing was changed.\n" || !strings.Contains(all, "Save these changes?") || !strings.Contains(all, "Discard them") {
			t.Errorf("%s: %d %q\n%s", name, code, left, all)
		}
	}
	if s := m.states(t); s != "" || m.file(t, m.Layout.HostSettings()) != before {
		t.Errorf("changes: %s", s)
	}
	if code, left, all := m.run(out+keyEnter, "settings", "set"); code != 0 || left != "usage.record is false.\n" || m.states(t) != "applied" {
		t.Errorf("saved in the list: %d %q\n%s", code, left, all)
	}
}

func TestLeavingTheMenuChangesNothing(t *testing.T) {
	m := newMenuHost(t)
	before := m.file(t, m.Layout.HostSettings())
	turn := "actions.unatt" + keyEnter + keyEsc
	for name, keys := range map[string]string{"nothing changed": keyEsc, "discarded": turn + keyEsc + keyUp + keyEnter, "ctrl-c at the question": turn + keyEsc + "\x03", "the terminal is gone": turn + keyEsc} {
		code, left, all := m.run(keys, "settings", "set")
		if code != 0 || left != "Nothing was changed.\n" {
			t.Errorf("%s: %d %q\n%s", name, code, left, all)
		}
	}
	if s := m.states(t); s != "rejected rejected rejected" {
		t.Errorf("changes: %s", s)
	}
	if m.file(t, m.Layout.HostSettings()) != before {
		t.Error("the file was written")
	}
}

func TestASignalEndsTheMenuAndTakesTheChangeBack(t *testing.T) {
	m := newMenuHost(t)
	var out strings.Builder
	sig, end := make(chan os.Signal, 1), make(chan struct{})
	defer close(end)
	restored := false
	env := m.env
	env.KeysMode = func() (func(), error) { return func() { restored = true }, nil }
	env.Signals = func() (<-chan os.Signal, func()) { return sig, func() {} }
	env.Stdin = &signalled{pressed{keys: oneKey.FindAllString("actions.unatt"+keyEnter+keyEsc+keyEsc, -1), end: end}, sig}
	env.Stdout, env.Stderr = &out, &out
	if code := cli.Run(env, []string{"settings", "set"}); code != 0 || !restored || m.states(t) != "rejected" {
		t.Errorf("exit %d, restored %v, changes %s\n%s", code, restored, m.states(t), out.String())
	}
}

func TestLeavingTheMenuSaysWhenTheChangeWasConfirmedElsewhere(t *testing.T) {
	m := newMenuHost(t)
	var out strings.Builder
	env := m.env
	env.Stdin = &confirmed{pressed: pressed{keys: oneKey.FindAllString("actions.unatt"+keyEnter+keyEsc+keyEsc+"\x03", -1)}, m: m}
	env.Stdout, env.Stderr = &out, &out
	code := cli.Run(env, []string{"settings", "set"})
	left := screened.ReplaceAllString(out.String(), "")
	if s := m.states(t); s != "applied" || code != 1 || !strings.Contains(left, "was not cancelled") || strings.Contains(left, "Nothing was changed") {
		t.Errorf("exit %d, changes %s, %q", code, s, left)
	}
}

// confirmed has another terminal confirm the change proposed before the last
// key is read.
type confirmed struct {
	pressed
	m *menuHost
}

func (c *confirmed) Read(b []byte) (int, error) {
	if len(c.keys) == 1 {
		var list change.ListReply
		c.m.Decode(c.m.Call(coretest.Terminal(), true, coredecl.OpList, map[string]any{}), &list)
		for _, x := range list.Changes {
			c.m.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: x.ID})
		}
		c.m.Settle()
	}
	return c.pressed.Read(b)
}

// signalled sends a hang-up once every key was read.
type signalled struct {
	pressed
	sig chan os.Signal
}

func (s *signalled) Read(b []byte) (int, error) {
	if len(s.keys) == 0 {
		s.sig <- syscall.SIGHUP
	}
	return s.pressed.Read(b)
}

func TestTheMenuOpensOnAFolder(t *testing.T) {
	m := newMenuHost(t)
	code, left, all := m.run("\x03", "settings", "set", "--folder", "journal")
	if code != 0 || left != "Nothing was changed.\n" || !strings.Contains(all, "Settings of journal") || strings.Contains(all, "Settings of studio") {
		t.Errorf("%d %q\n%s", code, left, all)
	}
	code, left, _ = m.run("", "settings", "set", "--folder", "gone")
	if code != 1 || !strings.Contains(left, "error: there is no listed folder gone\n") {
		t.Errorf("%d %q", code, left)
	}
}

func TestWhereNoMenuCanBeShownTheCommandSaysHow(t *testing.T) {
	m := newMenuHost(t)
	usage := "Usage: nestbox settings set [<key> [<value>]] [--claude <target>] [--folder <name>] [--remove | --add <item> | --drop <item>] [--now]\n"
	for _, c := range []struct {
		name string
		set  func(*cli.Env)
		args []string
		code int
		says string
	}{
		{"a pipe", func(e *cli.Env) { e.Terminal, e.KeysMode = false, nil }, nil, 2, "error: missing <key>\n" + usage},
		{"--json", nil, []string{"--json"}, 2, `"missing \u003ckey\u003e; usage: nestbox settings set [`},
		{"--now", nil, []string{"--now"}, 2, "error: option --now goes with a key\n" + usage},
		{"a key alone", nil, []string{"usage.record"}, 2, "error: give exactly one operation for usage.record: a value, --remove, --add <item> or --drop <item>\n" + usage},
		{"--claude alone", nil, []string{"--claude", "user"}, 2, "error: option --claude goes with a key\n" + usage},
		{"an operation alone", nil, []string{"--remove"}, 2, "error: option --remove goes with a key\n" + usage},
		{"a dumb terminal", func(e *cli.Env) { e.KeysMode = nil }, nil, 1, "error: the settings are changed in a menu, and this terminal cannot show one; " +
			"see the keys with 'nestbox settings keys' and set one with 'nestbox settings set <key> <value>'\n"},
		{"a session", func(e *cli.Env) { e.FromClaude = func() bool { return true } }, nil, 3, "run it in your own terminal on the host"},
	} {
		env := m.env
		if c.set != nil {
			c.set(&env)
		}
		had := m.env
		m.env = env
		code, left, _ := m.run("", append([]string{"settings", "set"}, c.args...)...)
		m.env = had
		if code != c.code || !strings.Contains(left, c.says) {
			t.Errorf("%s: exit %d, %q", c.name, code, left)
		}
	}
}

func TestAPathTypedInTheMenuBeginsAtHome(t *testing.T) {
	m := newMenuHost(t)
	if err := os.MkdirAll(filepath.Join(m.Layout.Home, "copies"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, left, all := m.run("backup.dest"+keyEnter+"~/copies"+keyEnter+keyEsc+keyEsc+keyEnter, "settings", "set")
	if code != 0 || !strings.Contains(m.file(t, m.Layout.HostSettings()), `destination = "`+m.Layout.Home+`/copies"`) {
		t.Errorf("%d %q\n%s", code, left, all)
	}
}
