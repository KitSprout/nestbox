package launch_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
	"nestbox/internal/launch/background"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// room is a world whose Claude Code is the stand-in, run as processes: claude --bg
// opens sessions that go on by themselves.
type room struct {
	*world
	dir     string // the stand-in's sessions
	records string
	seq     map[string]int
	kept    []opened.Session // what the sessions' keeper was given
	ended   []opened.Ended
	told    []opened.Session
	retired []string // the folders that were removed
	claude  string   // what runs the stand-in, for a script in its place
}

// Name and Record are what the module that keeps the sessions does.
func (r *room) Name(_ *store.Tx, folder, words string) (opened.Name, error) {
	r.seq[folder]++
	n := strconv.Itoa(r.seq[folder])
	return opened.Name{Seq: r.seq[folder], Address: "box/" + folder + "/" + n, Title: strings.TrimSpace(folder + "/" + n + " " + words)}, nil
}

func (r *room) Record(_ *store.Tx, s opened.Session, _ opened.Name, _ string, _ time.Time) error {
	r.kept = append(r.kept, s)
	return nil
}

var line = question.DeliveryLine(1, "k3x")

func says(time.Time) string { return line }

func newRoom(t *testing.T, c fakeclaude.Control, folders ...string) *room {
	t.Helper()
	return newRoomIn(t, c, nil, folders...)
}

// newRoomIn is newRoom with further options of the module.
func newRoomIn(t *testing.T, c fakeclaude.Control, opts []launch.Option, folders ...string) *room {
	t.Helper()
	r := &room{dir: t.TempDir(), records: t.TempDir(), seq: map[string]int{}}
	c.RecordDir = r.records
	if c.Background == nil {
		c.Background = &fakeclaude.Session{}
	}
	c.Background.Dir, c.Background.Lines = r.dir, true
	exe, env := fakeclaude.Setup(t, c)
	t.Cleanup(func() { r.endAll(t) })
	r.world = newWorldWith(t, folders, func(w *world) {
		w.opts = opts
		w.from = clock.Real().Now() // the processes' starts are held against it
		w.keeps, w.options = claudecheck.Yes, []string{claudecli.NoFirstSession}
		w.login = append(slices.Clone(env), "FROM_PROFILE=yes")
		w.before = func(lay layout.Layout) {
			w.login = append(w.login, "CLAUDE_CONFIG_DIR="+lay.ConfigDir) // dropped for a service, so the home says it
			w.login = append(slices.DeleteFunc(w.login, func(v string) bool { return strings.HasPrefix(v, "HOME=") }), "HOME="+lay.Home)
			at := lay.ClaudeExe(claudeV)
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			// What makes the test binary the stand-in cannot stand in the environment: the
			// command is given only what Claude Code needs.
			for _, v := range env[2:] {
				name, value, _ := strings.Cut(v, "=")
				r.claude += "export " + name + "='" + value + "'\n"
			}
			r.claude += "claude='" + exe + "'\n"
			r.wrap(t, at, `exec "$claude" "$@"`)
		}
		w.start = func(c core.Core) {
			c.Contribute(core.SessionBook(r))
			c.Contribute(core.FolderReader(func(*store.Tx) (out records.FolderRecords, err error) {
				for _, f := range folders {
					out.Known = append(out.Known, records.KnownFolder{Short: f, Path: r.project(f), Retired: slices.Contains(r.retired, f)})
				}
				return out, nil
			}))
			c.On(core.OnNotify(core.NotifySessionOpened, core.Observe, func(d any) { r.told = append(r.told, d.(opened.Session)) }))
			c.On(core.OnNotify(core.NotifySessionGone, core.Observe, func(d any) { r.ended = append(r.ended, d.(opened.Ended)) }))
			c.Publish(facts.SetClaudeInUse(claudeV))
		}
	})
	r.h.Settle()
	return r
}

// endAll takes the folders of the stand-in's sessions away, which ends each.
func (r *room) endAll(t *testing.T) {
	dirs, _ := filepath.Glob(filepath.Join(r.dir, "bg", "*"))
	for _, d := range dirs {
		pid := pidIn(d)
		eventually(t, "the session's folder goes", func() bool { return os.RemoveAll(d) == nil })
		eventually(t, "the session ends", func() bool { return !alive(pid) })
	}
}

func pidIn(dir string) int {
	b, _ := os.ReadFile(filepath.Join(dir, "pid"))
	n, _ := strconv.Atoi(string(b))
	return n
}

func alive(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for rc, by := clock.Real(), clock.Real().Now().Add(20*time.Second); !ok(); {
		if !rc.Now().Before(by) {
			t.Fatalf("never: %s", what)
		}
		_ = clock.Sleep(context.Background(), rc, 20*time.Millisecond)
	}
}

// answer is what who asked for a session was told.
type answer struct {
	s    opened.Session
	err  error
	told bool
}

// ask asks for a session and lets nothing pass.
func (r *room) ask(folder, words string) *answer {
	a := &answer{}
	core.OpenSession(r.c, opened.Request{Folder: folder, Words: words, Line: says}, func(s opened.Session, err error) { *a = answer{s, err, true} })
	r.h.Settle()
	return a
}

// pass lets the warden look at its sessions until ok holds; the stand-in's processes
// take real time for what they do.
func (r *room) pass(what string, ok func() bool) {
	r.t.Helper()
	eventually(r.t, what, func() bool {
		if ok() {
			return true
		}
		r.h.Advance(500 * time.Millisecond)
		return ok()
	})
}

func (r *room) open(folder, words string) opened.Session {
	r.t.Helper()
	a := r.ask(folder, words)
	// Within the time that a session has, whatever the stand-in's processes take.
	eventually(r.t, "the session is known", func() bool {
		if !a.told && len(r.sessionsOf()) > 0 {
			r.h.Advance(500 * time.Millisecond)
		}
		return a.told
	})
	if a.err != nil {
		r.t.Fatalf("no session of %s: %v", folder, a.err)
	}
	return a.s
}

// sessionsOf are the folders of the stand-in's sessions that have a record.
func (r *room) sessionsOf() []string {
	dirs, _ := filepath.Glob(filepath.Join(r.dir, "bg", "*", "ready"))
	for i := range dirs {
		dirs[i] = filepath.Dir(dirs[i])
	}
	return dirs
}

func (r *room) folderOf(s opened.Session) string { return filepath.Join(r.dir, "bg", s.ID[:8]) }

func (r *room) rows() (rows []background.Row) {
	r.t.Helper()
	if err := r.c.Tx(func(tx *store.Tx) (err error) { rows, err = background.Load(tx); return }); err != nil {
		r.t.Fatal(err)
	}
	return rows
}

// calls are the arguments of each run whose first one is word.
func (r *room) calls(word string) (out [][]string) {
	for _, c := range fakeclaude.Records(r.t, r.records) {
		if len(c.Args) > 0 && c.Args[0] == word {
			out = append(out, c.Args)
		}
	}
	return out
}

// The folder's settings file, mode and environment, its title with the address first
// and nestbox's line as the first prompt: no service of the folder has to run.
func TestASessionIsOpenedWithItsFoldersSettingsAndNoService(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	r.writeSettings("", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\npermission_mode = \"plan\"\n")
	r.restartNow("alpha")
	r.c.Services().Hold(ipc.Folder("alpha"), "test") // its service does not run
	r.h.Settle()
	s := r.open("alpha", "the build is red")
	lay := r.h.Layout
	want := []string{"--bg", "--remote-control", "--name", "alpha/1 the build is red", "--settings", lay.SessionSettings("alpha", 1),
		"--debug-file", lay.SessionDebugLog("folder", "alpha", 1), "--permission-mode", "plan", line}
	if got := r.calls("--bg"); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("claude %q\nwant   %q", got, want)
	}
	if len(r.kept) != 1 || r.kept[0] != s || len(r.told) != 1 || r.told[0] != s || s.Address != "box/alpha/1" || s.Folder != "alpha" {
		t.Errorf("recorded %+v, told %+v of %+v", r.kept, r.told, s)
	}
	i, err := proc.System().Get(s.PID)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := core.Opened(r.c).Of(s.PID, i.Start, i.Run); !ok || got != s {
		t.Errorf("its process is not known: %+v %v", got, ok)
	}
	if cwd, err := proc.Cwd(s.PID); err != nil || cwd != r.project("alpha") {
		t.Errorf("it runs in %s (%v)", cwd, err)
	}
}

// Claude Code's supervisor keeps the environment of the command that started it, for the
// sessions that the user opens too. So the command is given what Claude Code needs to
// start and nothing of nestbox's or of the user's own; that stands in a settings file of
// the session's, which goes with it.
func TestTheRestOfTheEnvironmentStandsInTheSessionsOwnSettingsFile(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	r.mu.Lock()
	r.login = append(r.login, "LC_ALL=C.UTF-8", "PWD=/somewhere", "SHLVL=1", "TOKEN=a secret", "UNWANTED=x", "BY_SETTINGS=of the profile", "NESTBOX_ROLE=entry")
	r.mu.Unlock()
	r.userSettings(`{"env": {"BY_SETTINGS": "of the settings"}}`)
	r.h.Restart()
	r.writeSettings("[env]\nexclude = [\"UNWANTED\"]\n", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n")
	s := r.open("alpha", "")
	lay := r.h.Layout
	names := map[string]string{}
	for _, c := range fakeclaude.Records(t, r.records) {
		if len(c.Args) > 0 && c.Args[0] == "--bg" {
			for _, v := range c.Env {
				name, value, _ := strings.Cut(v, "=")
				names[name] = value
			}
		}
	}
	for name := range names {
		if known := []string{"PATH", "HOME", "LC_ALL", "CLAUDE_CODE_PLUGIN_DIRS"}; !slices.Contains(known, name) &&
			!strings.HasPrefix(name, "FAKECLAUDE_") && !slices.Contains([]string{"GORACE", "PWD", "OLDPWD", "SHLVL", "_"}, name) { // of the script around it
			t.Errorf("the command is given %s", name)
		}
	}
	if names["PWD"] == "/somewhere" || names["LC_ALL"] != "C.UTF-8" || names["CLAUDE_CODE_PLUGIN_DIRS"] != lay.NestboxPlugin(r.c.Version()) {
		t.Errorf("the command's environment is %v", names)
	}
	file := lay.SessionSettings("alpha", 1)
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("its settings file: %v %v", st, err)
	}
	var doc struct {
		Env     map[string]string
		Plugins map[string]bool `json:"enabledPlugins"`
	}
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &doc) != nil {
		t.Fatalf("%v %s", err, b)
	}
	if doc.Env["TOKEN"] != "a secret" || doc.Env["FROM_PROFILE"] != "yes" || doc.Env["NESTBOX_ROLE"] != "folder" || doc.Env["DISABLE_AUTOUPDATER"] != "1" ||
		!doc.Plugins["nestbox@inline"] {
		t.Errorf("its settings file: %s", b)
	}
	for _, name := range []string{"UNWANTED", "PWD", "SHLVL", "HOME", "PATH", "BY_SETTINGS"} {
		if v, there := doc.Env[name]; there {
			t.Errorf("its settings file has %s=%s", name, v)
		}
	}
	if err := syscall.Kill(s.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	r.pass("it has ended", func() bool { return len(r.ended) == 1 })
	if left, _ := os.ReadDir(lay.SessionsOpening()); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

// A settings file that cannot be written opens nothing and leaves nothing.
func TestASessionWhoseSettingsFileCannotBeWrittenIsNotOpened(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	if err := os.MkdirAll(filepath.Join(r.h.Layout.SessionSettings("alpha", 1), "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := r.ask("alpha", "")
	if !a.told || logx.CodeOf(a.err) != "open_failed" || len(r.calls("--bg")) != 0 || len(r.rows()) != 0 || len(r.ended) != 1 {
		t.Errorf("%+v, rows %+v, told %+v", a, r.rows(), r.ended)
	}
}

// The file is gone also where a warden was killed between writing it and opening the
// session, or before the record of one that had ended was gone.
func TestTheSettingsFileOfASessionThatNeverWasIsDeleted(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	lay := r.h.Layout
	of := []string{lay.SessionSettings("alpha", 7), lay.SessionSettings("alpha", 8), lay.SessionOutput("alpha", 8)}
	if err := os.MkdirAll(lay.SessionsOpening(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range of {
		if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.c.Tx(func(tx *store.Tx) error {
		return background.Save(tx, background.Row{Folder: "alpha", Name: opened.Name{Seq: 7, Address: "box/alpha/7", Title: "alpha/7"}, Claude: claudeV, Began: r.c.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	r.h.Restart()
	there := func() (out []string) {
		for _, f := range of {
			if _, err := os.Stat(f); err == nil {
				out = append(out, f)
			}
		}
		return out
	}
	if got := there(); !slices.Equal(got, of[:1]) {
		t.Errorf("at the start: %v", got)
	}
	r.h.Advance(40 * time.Second)
	if got := there(); len(got) != 0 || len(r.calls("--bg")) != 0 || len(r.ended) != 1 {
		t.Errorf("given up: %v, told %+v", got, r.ended)
	}
}

func TestAFolderOfWhichNoSessionCanBeOpened(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha", "beta")
	r.h.SetEnabled("beta", false)
	for folder, code := range map[string]string{"beta": "folder_disabled", "gone": "folder_not_listed"} {
		if a := r.ask(folder, ""); logx.CodeOf(a.err) != code || !a.told {
			t.Errorf("%s: %+v", folder, a)
		}
	}
	r.c.Publish(facts.SetClaudeInUse(""))
	if a := r.ask("alpha", ""); logx.CodeOf(a.err) != "claude_unavailable" {
		t.Errorf("without a Claude Code: %+v", a)
	}
	if n := len(r.calls("--bg")); n != 0 || len(r.rows()) != 0 {
		t.Errorf("%d runs, rows %+v", n, r.rows())
	}
}

// An error of who asked, once the name is known, calls it off with nothing left.
func TestWhoAsksCanCallTheOpeningOffOnceTheNameIsKnown(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	no := errors.New("no")
	var named opened.Name
	var got error
	core.OpenSession(r.c, opened.Request{Folder: "alpha", Line: says, Named: func(_ *store.Tx, n opened.Name, _ time.Time) error { named = n; return no }},
		func(_ opened.Session, err error) { got = err })
	r.h.Settle()
	if !errors.Is(got, no) || named.Address != "box/alpha/1" || len(r.rows()) != 0 || len(r.calls("--bg")) != 0 {
		t.Errorf("%v, named %+v, rows %+v", got, named, r.rows())
	}
}

// A changed mode counts from the service's next start, for these sessions too: the
// settings file that they are given is the one of the mode that the service has.
func TestASessionHasTheModeThatTheServiceRunsWith(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	r.writeSettings("", "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\npermission_mode = \"plan\"\n")
	r.ask("alpha", "")
	r.restartNow("alpha")
	r.ask("alpha", "")
	got := r.calls("--bg")
	if len(got) != 2 {
		t.Fatalf("%q", got)
	}
	slices.SortFunc(got, func(a, b []string) int { return strings.Compare(a[3], b[3]) })
	if mode, _ := argAfter(got[0], "--permission-mode"); mode != "default" { // the service has none set
		t.Errorf("before the restart: %q", got[0])
	}
	if mode, _ := argAfter(got[1], "--permission-mode"); mode != "plan" {
		t.Errorf("after it: %q", got[1])
	}
}

// Where no mode is set the session has the one that nestbox tells of, by Claude Code's own
// settings, and never the one in which claude --bg begins by itself.
func TestASessionHasTheModeThatIsToldOfWhereNoneIsSet(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		folder     string
		user, own  string // Claude Code's settings of the user, and the folder's own
		want       string
		skipsAsked bool // of the warning before the mode that asks nothing
	}{
		"nowhere":                           {"alpha", "", "", "default", false},
		"of the entry":                      {core.EntryFolder, "", "", "default", false},
		"in the user's settings":            {"alpha", `{"permissions":{"defaultMode":"acceptEdits"}}`, "", "acceptEdits", false},
		"auto in the user's settings":       {"alpha", `{"permissions":{"defaultMode":"auto"}}`, "", "auto", false},
		"in the folder's own":               {"alpha", "", `{"permissions":{"defaultMode":"plan"}}`, "plan", false},
		"auto in the folder's own":          {"alpha", "", `{"permissions":{"defaultMode":"auto"}}`, "default", false},
		"skipping them in the folder's own": {"alpha", "", `{"permissions":{"defaultMode":"bypassPermissions"}}`, "default", false},
		"skipping them in the user's":       {"alpha", `{"permissions":{"defaultMode":"bypassPermissions"}}`, "", "bypassPermissions", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRoom(t, fakeclaude.Control{}, "alpha")
			if c.user != "" {
				r.userSettings(c.user)
			}
			if c.own != "" {
				writeRaw(t, filepath.Join(r.project(c.folder), ".claude", "settings.json"), c.own)
			}
			if err := os.MkdirAll(r.h.Layout.Entry, 0o700); err != nil {
				t.Fatal(err)
			}
			s := r.open(c.folder, "the build is red")
			if got := records.StartMode(r.c, c.folder); got != c.want {
				t.Errorf("told of: %q", got)
			}
			if got := r.calls("--bg"); len(got) != 1 {
				t.Errorf("claude %q", got)
			} else if mode, _ := argAfter(got[0], "--permission-mode"); mode != c.want {
				t.Errorf("claude --bg %q", got[0])
			}
			b, err := os.ReadFile(r.h.Layout.SessionSettings(c.folder, s.Seq))
			if err != nil || strings.Contains(string(b), "skipDangerousModePermissionPrompt") != c.skipsAsked {
				t.Errorf("its settings file: %s %v", b, err)
			}
		})
	}
}

// A session that nestbox opens edits the folder's own files, as one of its service does. Claude
// Code would give it a worktree and a branch of its own, which it pushes without asking. Where
// the folder's sessions have worktrees, or the user's settings of Claude Code say which, it stays so.
func TestAnOpenedSessionEditsTheFolderItselfUnlessTheSettingsSayOtherwise(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		folder          string
		host, user, own string // nestbox's settings of the host, Claude Code's of the user and of the folder
		want            string // in the session's file, "" for nothing
	}{
		"nothing set":                 {"alpha", "", "", "", "none"},
		"of the entry":                {core.EntryFolder, "", "", "", "none"},
		"same-dir":                    {"alpha", "[defaults]\nspawn = \"same-dir\"\n", "", "", "none"},
		"worktrees for every folder":  {"alpha", "[defaults]\nspawn = \"worktree\"\n", "", "", ""},
		"said in the user's settings": {"alpha", "", `{"worktree":{"bgIsolation":"worktree"}}`, "", ""},
		"said in the folder's own":    {"alpha", "", "", `{"worktree":{"bgIsolation":"worktree"}}`, ""},
		"another key of the same":     {"alpha", "", `{"worktree":{"baseRef":"head"}}`, "", "none"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRoom(t, fakeclaude.Control{}, "alpha")
			if c.host != "" {
				r.writeSettings(c.host, "[[folder]]\nshort = \"alpha\"\npath = \"/p/alpha\"\n")
			}
			if c.user != "" {
				r.userSettings(c.user)
			}
			if c.own != "" {
				writeRaw(t, filepath.Join(r.project(c.folder), ".claude", "settings.json"), c.own)
			}
			if err := os.MkdirAll(r.h.Layout.Entry, 0o700); err != nil {
				t.Fatal(err)
			}
			s := r.open(c.folder, "the build is red")
			var doc struct{ Worktree map[string]string }
			b, err := os.ReadFile(r.h.Layout.SessionSettings(c.folder, s.Seq))
			if err != nil || json.Unmarshal(b, &doc) != nil || doc.Worktree["bgIsolation"] != c.want {
				t.Errorf("its settings file: %s %v", b, err)
			}
		})
	}
}

// What is not read yet is not removed: a start that knows of no folder ends no session.
func TestAStartThatDoesNotKnowTheFoldersYetEndsNoSession(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	r.writeSettings("", "") // as while no list is there
	r.h.Restart()
	r.h.Advance(time.Minute)
	if len(r.calls("stop")) != 0 || !alive(s.PID) || !core.Opened(r.c).Has(s.ID) {
		t.Errorf("claude stop %q", r.calls("stop"))
	}
}

// Two at once are two sessions, each with its own process.
func TestTwoSessionsOpenedAtOnceAreToldApart(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	a, b := r.ask("alpha", "one"), r.ask("alpha", "two")
	eventually(t, "both are known", func() bool {
		if len(r.sessionsOf()) == 2 {
			r.h.Advance(500 * time.Millisecond)
		}
		return a.told && b.told
	})
	if a.err != nil || b.err != nil || a.s.PID == b.s.PID || a.s.ID == b.s.ID || a.s.Address != "box/alpha/1" || b.s.Address != "box/alpha/2" {
		t.Fatalf("%+v (%v) and %+v (%v)", a.s, a.err, b.s, b.err)
	}
	for _, s := range []opened.Session{a.s, b.s} {
		if pidIn(r.folderOf(s)) != s.PID {
			t.Errorf("%s is process %d", s.Address, s.PID)
		}
	}
}

// stepped is a process table read after the host's clock was set by so much: on Linux a start
// is worked out by the clock at the first look. macOS keeps the time of the start itself, so
// there nothing moves.
type stepped struct {
	proc.Proc
	by time.Duration
}

func (s stepped) Get(pid int) (proc.Info, error) {
	i, err := s.Proc.Get(pid)
	if runtime.GOOS == "linux" {
		i.Start = i.Start.Add(s.by)
	}
	return i, err
}

// A session that nestbox has just opened is known, however the clock was set between its
// record and the first look at it.
func TestASessionJustOpenedIsKnownWhateverTheClockDid(t *testing.T) {
	t.Parallel()
	for _, by := range []time.Duration{5 * time.Second, time.Hour, -5 * time.Second, -time.Hour} {
		t.Run(by.String(), func(t *testing.T) {
			t.Parallel()
			r := newRoomIn(t, fakeclaude.Control{}, []launch.Option{launch.WithProc(stepped{proc.System(), by})}, "alpha")
			a := r.ask("alpha", "one")
			r.pass("it is known or given up", func() bool { return a.told })
			if a.err != nil || a.s.PID == 0 || pidIn(r.folderOf(a.s)) != a.s.PID {
				t.Errorf("%+v (%v)", a.s, a.err)
			}
		})
	}
}

// Its process gone, by the supervisor or by anybody, it is ended and never brought back.
func TestASessionHasEndedOnceItsProcessIsGone(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	if err := syscall.Kill(s.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is gone", func() bool { return !alive(s.PID) })
	r.h.Advance(5 * time.Second)
	if want := (opened.Ended{ID: s.ID, Address: s.Address}); len(r.ended) != 1 || r.ended[0] != want {
		t.Errorf("told %+v", r.ended)
	}
	if len(r.rows()) != 0 || core.Opened(r.c).Has(s.ID) {
		t.Errorf("it is still known: %+v", r.rows())
	}
	r.h.Advance(time.Minute)
	if len(r.calls("--bg")) != 1 || len(r.calls("stop")) != 0 {
		t.Errorf("it was brought back, or stopped: %q %q", r.calls("--bg"), r.calls("stop"))
	}
}

// Archived in the app its process goes on: nestbox sees it and ends the process.
func TestASessionArchivedInTheAppIsStopped(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s, other := r.open("alpha", ""), opened.Session{}
	other = r.open("alpha", "")
	r.pass("the ids at the backend are seen", func() bool {
		return !slices.ContainsFunc(r.rows(), func(row background.Row) bool { return !row.Bridged })
	})
	fakeclaude.Steer(t, r.folderOf(s), "archive", "")
	r.pass("the archived one has ended", func() bool { return len(r.ended) > 0 })
	if want := (opened.Ended{ID: s.ID, Address: s.Address, Archived: true}); r.ended[0] != want {
		t.Errorf("told %+v", r.ended)
	}
	if got := r.calls("stop"); len(got) != 1 || !slices.Equal(got[0], []string{"stop", s.ID[:8]}) {
		t.Errorf("claude stop %q", got)
	}
	r.stopsWithLittle()
	if alive(s.PID) || !alive(other.PID) {
		t.Error("the archived one goes on, or the other one does not")
	}
}

// stopsWithLittle checks that claude stop, which may start the supervisor, is given
// nothing that a session of the user's must not have.
func (r *room) stopsWithLittle() {
	r.t.Helper()
	n := 0
	for _, c := range fakeclaude.Records(r.t, r.records) {
		if len(c.Args) == 0 || c.Args[0] != "stop" {
			continue
		}
		n++
		for _, v := range c.Env {
			if strings.HasPrefix(v, "NESTBOX_") || strings.HasPrefix(v, "FROM_PROFILE=") {
				r.t.Errorf("claude stop is given %s", v)
			}
		}
	}
	if n == 0 {
		r.t.Error("claude stop did not run")
	}
}

// Whoever asked for a session can have it end; the id of any other ends nothing.
func TestASessionIsStoppedByItsIDAndNoOther(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s, other, mine := r.open("alpha", ""), r.open("alpha", ""), r.byHand("alpha")
	r.c.Notify(core.NotifySessionBlank, "pid:"+strconv.Itoa(mine))
	r.c.Notify(core.NotifySessionBlank, "")
	r.h.Settle()
	if len(r.calls("stop")) != 0 {
		t.Fatalf("claude stop %q", r.calls("stop"))
	}
	r.c.Notify(core.NotifySessionBlank, s.ID)
	r.pass("it has ended", func() bool { return len(r.ended) == 1 })
	if alive(s.PID) || !alive(other.PID) || !alive(mine) || r.ended[0].ID != s.ID {
		t.Errorf("told %+v", r.ended)
	}
}

// Either sign of an archived session alone does not end one.
func TestOneSignOfAnArchivedSessionAloneEndsNone(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	r.h.Advance(5 * time.Second)
	log := r.h.Layout.SessionDebugLog("folder", "alpha", 1)
	if err := os.WriteFile(log, []byte("this session was ended or archived from another device or app (code 4090)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.h.Advance(time.Minute)
	if len(r.ended) != 0 || len(r.calls("stop")) != 0 || !alive(s.PID) {
		t.Errorf("by the log alone: %+v", r.ended)
	}
}

// Its folder removed, a session is stopped, also one that is just being opened; those
// of other folders go on, and so does one that a person opened in the same folder.
func TestTheSessionsOfARemovedFolderAreStopped(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha", "beta")
	a, b := r.open("alpha", ""), r.open("beta", "")
	mine := r.byHand("alpha")
	r.h.SetEnabled("alpha", false)
	r.h.Advance(time.Minute)
	if len(r.calls("stop")) != 0 || !alive(a.PID) {
		t.Fatal("a disabled folder's session was stopped")
	}
	r.remove("alpha")
	r.pass("the folder's session has ended", func() bool { return len(r.ended) == 1 })
	if r.ended[0].ID != a.ID || r.ended[0].Archived || alive(a.PID) {
		t.Errorf("told %+v", r.ended)
	}
	if !alive(b.PID) || !alive(mine) {
		t.Error("another folder's session, or one that a person opened, was stopped")
	}
	if got := r.calls("stop"); len(got) != 1 {
		t.Errorf("claude stop %q", got)
	}
}

// remove does what the module that keeps the list does once a folder is removed.
func (r *room) remove(folder string) {
	r.retired = append(r.retired, folder)
	r.h.RemoveFolder(folder)
	r.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: folder})
	r.h.Settle()
}

// byHand opens a session with claude --bg as a person does in a folder, and gives its
// process.
func (r *room) byHand(folder string) int {
	r.t.Helper()
	before := r.sessionsOf()
	_, err := proc.Run(context.Background(), proc.Command{Path: r.h.Layout.ClaudeExe(claudeV), Dir: r.project(folder), Env: r.login, Group: proc.OwnSession,
		Args: []string{"--bg", "--remote-control", "--name", folder + "/1", "hello"}, Clock: clock.Real()})
	if err != nil {
		r.t.Fatal(err)
	}
	dir := ""
	eventually(r.t, "the session by hand is there", func() bool {
		for _, d := range r.sessionsOf() {
			if !slices.Contains(before, d) {
				dir = d
			}
		}
		return dir != ""
	})
	return pidIn(dir)
}

// Another process that has a session's short id, as one that a person has gone on with
// by hand, is never stopped, and neither is anything while it is there.
func TestNothingIsStoppedWhereAnotherProcessHasTheID(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{Background: &fakeclaude.Session{Transcript: true}}, "alpha")
	s := r.open("alpha", "")
	mine := r.byHand("alpha")
	config := r.h.Layout.ConfigDir
	// Until its first turn is over it writes its record anew. The prompt is in its
	// transcript once the record says busy; its title stands there before that.
	record := func() (is struct{ SessionID, Status string }) {
		b, _ := os.ReadFile(filepath.Join(config, "sessions", strconv.Itoa(mine)+".json"))
		_ = json.Unmarshal(b, &is)
		return is
	}
	eventually(t, "its first turn", func() bool {
		said, _ := filepath.Glob(filepath.Join(config, "projects", "*", record().SessionID+".jsonl"))
		if record().SessionID == "" || len(said) != 1 {
			return false
		}
		b, _ := os.ReadFile(said[0])
		return strings.Contains(string(b), "hello")
	})
	eventually(t, "the end of it", func() bool { return record().Status == "idle" })
	b, err := os.ReadFile(filepath.Join(config, "sessions", strconv.Itoa(s.PID)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	of := filepath.Join(config, "sessions", strconv.Itoa(mine)+".json")
	started := regexp.MustCompile(`"procStart":"[^"]*"`) // each process writes its own
	own, err := os.ReadFile(of)
	if err != nil {
		t.Fatal(err)
	}
	b = started.ReplaceAll(b, started.Find(own))
	if err := os.WriteFile(of, b, 0o600); err != nil {
		t.Fatal(err)
	}
	r.remove("alpha")
	r.h.Advance(time.Minute)
	if len(r.calls("stop")) != 0 || !alive(s.PID) || !alive(mine) {
		t.Fatalf("claude stop %q", r.calls("stop"))
	}
	if err := os.Remove(of); err != nil {
		t.Fatal(err)
	}
	r.h.Advance(5 * time.Minute) // the next try is no later
	if len(r.ended) != 1 || alive(s.PID) {
		t.Errorf("it was not stopped after all: %+v", r.ended)
	}
	if !alive(mine) {
		t.Error("the one that a person opened was stopped")
	}
}

// A warden that is killed is followed by one that knows the sessions, whatever of an
// opening was recorded by then.
func TestTheNextWardenGoesOnWithTheSessions(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	for _, c := range []struct {
		name string
		row  func(background.Row) background.Row
	}{
		{"known", func(b background.Row) background.Row { return b }},
		{"its id printed and recorded", func(b background.Row) background.Row {
			b.Session, b.PID, b.Start, b.Run = "", 0, time.Time{}, ""
			return b
		}},
		{"its id printed alone", func(b background.Row) background.Row {
			b.Job, b.Session, b.PID, b.Start, b.Run = "", "", 0, time.Time{}, ""
			return b
		}},
	} {
		if err := r.c.Tx(func(tx *store.Tx) error {
			rows, err := background.Load(tx)
			if err != nil || len(rows) != 1 {
				t.Fatalf("%s: rows %+v %v", c.name, rows, err)
			}
			return background.Save(tx, c.row(rows[0]))
		}); err != nil {
			t.Fatal(err)
		}
		r.h.Restart()
		r.pass(c.name, func() bool { return core.Opened(r.c).Has(s.ID) })
		if got := r.rows(); len(got) != 1 || got[0].PID != s.PID {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if len(r.calls("--bg")) != 1 {
		t.Error("another one was opened")
	}
	// It ended while no warden ran.
	if err := syscall.Kill(s.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is gone", func() bool { return !alive(s.PID) })
	r.ended = nil
	r.h.Restart()
	r.h.Advance(5 * time.Second)
	if len(r.ended) != 1 || r.ended[0].ID != s.ID {
		t.Errorf("told %+v", r.ended)
	}
}

// A process that has a session's id since is not the session.
func TestAProcessIDGivenAgainIsNotTheSession(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	if err := r.c.Tx(func(tx *store.Tx) error {
		rows, err := background.Load(tx)
		rows[0].Start, rows[0].Run = rows[0].Start.Add(-time.Hour), "an earlier start"
		return errors.Join(err, background.Save(tx, rows[0]))
	}); err != nil {
		t.Fatal(err)
	}
	r.h.Restart()
	r.h.Advance(5 * time.Second)
	if len(r.ended) != 1 || len(r.calls("stop")) != 0 || !alive(s.PID) || core.Opened(r.c).Has(s.ID) {
		t.Errorf("told %+v, stopped %q", r.ended, r.calls("stop"))
	}
}

// Without Claude Code's record of it a session is not known: whoever asked hears so,
// and one whose record comes later is nestbox's all the same.
func TestASessionWhoseRecordDoesNotComeInTimeIsNotKnown(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	config := r.h.Layout.ConfigDir
	hidden := filepath.Join(config, "sessions")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hidden, nil, 0o600); err != nil { // no record can be written
		t.Fatal(err)
	}
	a := r.ask("alpha", "")
	r.h.Advance(29 * time.Second)
	if a.told {
		t.Fatalf("given up before its time: %+v", a)
	}
	if opening, _ := core.Opened(r.c).Opening(""); !opening {
		t.Fatal("it is not being opened")
	}
	r.h.Advance(2 * time.Second)
	if !a.told || logx.CodeOf(a.err) != "open_failed" {
		t.Fatalf("%+v", a)
	}
	if opening, _ := core.Opened(r.c).Opening(""); opening || len(r.ended) != 1 || r.ended[0] != (opened.Ended{Address: "box/alpha/1"}) {
		t.Errorf("still being opened (%v), told %+v", opening, r.ended)
	}
	if err := os.Remove(hidden); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the session is there", func() bool { return len(r.sessionsOf()) == 1 })
	dir := r.sessionsOf()[0]
	record := `{"sessionId":"` + filepath.Base(dir) + `-1","jobId":"` + filepath.Base(dir) + `","status":"idle","messagingSocketPath":"/s"}`
	if err := os.MkdirAll(hidden, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, strconv.Itoa(pidIn(dir))+".json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	r.h.Advance(5 * time.Second)
	if len(r.told) != 1 || r.told[0].PID != pidIn(dir) {
		t.Errorf("told %+v", r.told)
	}
}

// A command that fails opens nothing, and nothing stays of it.
func TestACommandThatFailsOpensNoSession(t *testing.T) {
	t.Parallel()
	help, err := os.ReadFile(filepath.Join("..", "fakeclaude", "claude-help-2.1.358.txt"))
	if err != nil {
		t.Fatal(err)
	}
	r := newRoom(t, fakeclaude.Control{ClaudeHelpText: strings.Replace(string(help), "  --debug-file <path>", "  --other <path>", 1)}, "alpha")
	a := r.ask("alpha", "secret words")
	if !a.told || logx.CodeOf(a.err) != "" && logx.CodeOf(a.err) != "open_failed" || a.err == nil || strings.Contains(a.err.Error(), "secret") {
		t.Fatalf("%+v", a)
	}
	if opening, _ := core.Opened(r.c).Opening(""); opening {
		t.Error("it is still being opened")
	}
	r.h.Advance(40 * time.Second) // an id could still have come
	if len(r.rows()) != 0 || len(r.ended) != 1 {
		t.Errorf("rows %+v", r.rows())
	}
	if left, _ := os.ReadDir(r.h.Layout.SessionsOpening()); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

// Without a warden, as in an uninstall, each session on record ends and no other: one
// whose id was only printed, one that is gone already and one that another process has
// the id of are told apart as the warden does it.
func TestEverySessionOnRecordIsStoppedWithoutAWarden(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	known, printed, taken := r.open("alpha", ""), r.open("alpha", ""), r.open("alpha", "")
	mine := r.byHand("alpha")
	rows := r.rows()
	rows[1].Job, rows[1].Session, rows[1].PID, rows[1].Start, rows[1].Run = "", "", 0, time.Time{}, ""
	rows[2].Run, rows[2].Start = "an earlier start", rows[2].Start.Add(-time.Hour)

	db, err := store.Open(coretest.TempLayout(t), store.Options{Reader: 1000, Version: "1.0.0", Clock: clock.Real()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lay := r.h.Layout
	all := background.All{DB: db, Output: lay.SessionOutput, Settings: lay.SessionSettings, Files: lay.SessionsOpening(), Exe: func(string) string { return "" }, Newest: lay.ClaudeExe(claudeV),
		Env: r.login, ConfigDir: lay.ConfigDir, Proc: proc.System(), UID: os.Getuid(), Clock: clock.Real()}
	none := all
	none.Files = "" // the files are of the sessions below
	if err := background.StopAll(context.Background(), none); err != nil {
		t.Fatalf("records of a version that opened none: %v", err)
	}
	d := decl.New("launch")
	launch.New().Declare(d)
	if err := db.Migrate(store.Module{Name: "launch", Migrations: d.Migrations()}); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		return errors.Join(background.Save(tx, rows[0]), background.Save(tx, rows[1]), background.Save(tx, rows[2]))
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := background.Running(context.Background(), db, proc.System(), clock.Real().Now()); n != 2 || err != nil { // of the third its process has ended
		t.Errorf("%d run, %v", n, err)
	}
	if err := background.StopAll(context.Background(), all); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(lay.SessionsOpening()); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
	r.stopsWithLittle()
	if alive(known.PID) || alive(printed.PID) || !alive(taken.PID) || !alive(mine) {
		t.Errorf("alive: %v %v, and of others %v %v", alive(known.PID), alive(printed.PID), alive(taken.PID), alive(mine))
	}
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		left, err := background.Load(tx)
		if len(left) != 0 {
			t.Errorf("left: %+v", left)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// wrapped puts a shell script in the place of the Claude Code in use, which finds the
// stand-in as $claude.
func (r *room) wrapped(script string) {
	r.t.Helper()
	r.wrap(r.t, r.h.Layout.ClaudeExe(claudeV), script)
}

func (r *room) wrap(t *testing.T, at, script string) {
	t.Helper()
	progtest.Script(t, at, r.claude+script)
}

// A command that fails after it opened the session: who asked hears that there is none,
// and the session is stopped with its folder all the same.
func TestASessionWhoseCommandFailedIsStillNestboxs(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	r.wrapped(`"$claude" "$@"; case $1 in --bg) exit 1;; esac`)
	a := r.ask("alpha", "")
	if !a.told || a.err == nil {
		t.Fatalf("%+v", a)
	}
	r.pass("the session is known", func() bool { return len(r.told) == 1 })
	r.remove("alpha")
	r.pass("the session has ended", func() bool { return !alive(r.told[0].PID) })
}

// Where systemd holds nestbox, the command runs in a scope of its own, with what
// systemd-run finds the user's systemd by.
func TestTheCommandRunsOutsideTheUnitThatHoldsNestbox(t *testing.T) {
	t.Parallel()
	const unit = "0::/user.slice/user-1000.slice/user@1000.service/app.slice/nestbox.service\n"
	for _, c := range []struct {
		name, cgroup string
		scope        bool
	}{
		{"a service of the user's", unit, true},
		{"in a terminal", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-term.scope\n", false},
		{"in a container", "0::/\n", false},
		{"no Linux", "", false},
	} {
		log := filepath.Join(t.TempDir(), "asked")
		run := filepath.Join(t.TempDir(), "systemd-run")
		progtest.Script(t, run, `echo "$XDG_RUNTIME_DIR $*" > '`+log+`'; while [ "$1" != -- ]; do shift; done; shift; exec "$@"`)
		r := newRoomIn(t, fakeclaude.Control{}, []launch.Option{
			launch.WithUnit(c.cgroup, func(string) (string, error) { return run, nil }),
			launch.WithBaseEnv(func() []string { return []string{"SHELL=/bin/zsh", "XDG_RUNTIME_DIR=/run/user/7"} })}, "alpha")
		if r.c.Environment() != layout.Linux.String() {
			t.Skip("systemd is Linux's")
		}
		r.open("alpha", "")
		got, _ := os.ReadFile(log)
		if want := "/run/user/7 --user --scope --quiet --collect -- " + r.h.Layout.ClaudeExe(claudeV) + " --bg "; strings.HasPrefix(string(got), want) != c.scope {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

// After a warden was away for longer than a session has, its first hooks still wait
// until the first look has said what became of the opening.
func TestAnOpeningOfLongAgoIsLookedAtBeforeItIsGivenUp(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	if err := r.c.Tx(func(tx *store.Tx) error {
		rows, err := background.Load(tx)
		rows[0].Session, rows[0].PID, rows[0].Start, rows[0].Run = "", 0, time.Time{}, ""
		return errors.Join(err, background.Save(tx, rows[0]))
	}); err != nil {
		t.Fatal(err)
	}
	// None runs meanwhile: one that did would write down again what it knows of the session.
	if err := r.h.W.Close(); err != nil {
		t.Fatal(err)
	}
	r.h.Clock.Advance(time.Hour / 2)
	atStart := false
	start := r.world.start
	r.world.start = func(c core.Core) {
		start(c)
		c.At(c.Now(), core.Observe, "before_the_look", func() { atStart, _ = core.Opened(c).Opening("") })
	}
	r.h.Restart()
	if !atStart || !core.Opened(r.c).Has(s.ID) {
		t.Errorf("being opened at the start: %v, known without a wait: %v", atStart, core.Opened(r.c).Has(s.ID))
	}
}

// A stop that goes on at a start has the user's environment.
func TestAStopAtAStartWaitsForTheEnvironment(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	r.retired = []string{"alpha"}
	r.h.Restart()
	r.h.Settle()
	if alive(s.PID) || len(r.calls("stop")) != 1 {
		t.Errorf("claude stop %q", r.calls("stop"))
	}
}

// An uninstall gives a session that is just being opened its time, and one that has no
// record yet stays on record and is named.
func TestASessionThatIsBeingOpenedIsNotForgottenWithoutAWarden(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "alpha")
	s := r.open("alpha", "")
	row := r.rows()[0]
	row.Session, row.PID, row.Start, row.Run = "", 0, time.Time{}, ""
	config := r.h.Layout.ConfigDir
	file := filepath.Join(config, "sessions", strconv.Itoa(s.PID)+".json")
	record, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(coretest.TempLayout(t), store.Options{Reader: 1000, Version: "1.0.0", Clock: clock.Real()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := decl.New("launch")
	launch.New().Declare(d)
	if err := db.Migrate(store.Module{Name: "launch", Migrations: d.Migrations()}); err != nil {
		t.Fatal(err)
	}
	began := func(ago time.Duration) {
		row.Began = clock.Real().Now().Add(-ago)
		if err := db.Tx(context.Background(), func(tx *store.Tx) error {
			return errors.Join(background.Delete(tx, row.Name.Address), background.Save(tx, row))
		}); err != nil {
			t.Fatal(err)
		}
	}
	lay := r.h.Layout
	all := background.All{DB: db, Output: lay.SessionOutput, Settings: lay.SessionSettings, Files: lay.SessionsOpening(), Exe: func(string) string { return "" }, Newest: lay.ClaudeExe(claudeV),
		Env: r.login, ConfigDir: config, Proc: proc.System(), UID: os.Getuid(), Clock: clock.Real()}
	began(time.Minute)
	if err := background.StopAll(context.Background(), all); err == nil || !strings.HasPrefix(err.Error(), "alpha/1: ") || !alive(s.PID) {
		t.Errorf("without a record: %v", err)
	}
	began(0)
	go func() {
		_ = clock.Sleep(context.Background(), clock.Real(), 200*time.Millisecond)
		_ = os.WriteFile(file, record, 0o600)
	}()
	if err := background.StopAll(context.Background(), all); err != nil || alive(s.PID) {
		t.Errorf("the record came meanwhile: %v", err)
	}
}
