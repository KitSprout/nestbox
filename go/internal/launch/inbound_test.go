package launch_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/ipc"
)

func (w *world) userSettings(text string) {
	w.t.Helper()
	p := w.locator.UserSettings
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) serviceFile(folder string) string {
	b, _ := os.ReadFile(w.h.Layout.ServiceSettings(ipc.Folder(folder).Parts()))
	return string(b)
}

const bypassWeb = "[[folder]]\nshort = \"web\"\npath = \"/w\"\npermission_mode = \"bypassPermissions\"\n[[folder]]\nshort = \"docs\"\npath = \"/d\"\n"

func TestTheUsersOwnValueForLinesFromOutsideStands(t *testing.T) {
	t.Parallel()
	for value, takes := range map[string]bool{"accept": true, "hold": false, "refuse": false} {
		w := newWorldWith(t, []string{"web", "docs"}, func(w *world) { w.userSettings(`{"crossSessionInbound": "` + value + `"}`) })
		w.turns = map[string]bool{"web": true, "docs": true}
		w.writeSettings("", bypassWeb)
		w.restartNow("web")
		if strings.Contains(w.serviceFile("web"), "crossSessionInbound") {
			t.Errorf("%s: nestbox wrote a value over the user's", value)
		}
		for _, f := range []string{"web", "docs"} {
			if got := records.TakesLine(w.c, f, 0, "default"); got != takes {
				t.Errorf("%s: %s takes a line: %v", value, f, got)
			}
		}
	}
}

func TestAFoldersStricterValueKeepsTheLineOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web")
	p := filepath.Join(w.project("web"), ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"crossSessionInbound": "hold"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if records.TakesLine(w.c, "web", 0, "default") {
		t.Fatal("taken though the folder holds it")
	}
}

func TestAModeSetInClaudeCodesOwnSettingsCountsForTheLine(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "bypassPermissions"}}`) })
	w.turns = map[string]bool{"web": true}
	w.writeSettings("", "[[folder]]\nshort = \"web\"\npath = \"/w\"\n")
	if got := w.c.SettingSays("defaults.deliver", ""); !strings.Contains(got, "web") || records.TakesLine(w.c, "web", 0, "") {
		t.Fatalf("before the next start: %q", got)
	}
	w.restartNow("web")
	if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !records.TakesLine(w.c, "web", 0, "") {
		t.Fatalf("after it:\n%s", w.serviceFile("web"))
	}
	w = newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "dontAsk"}}`) })
	if !records.TakesLine(w.c, "web", 0, "") || !records.TakesLine(w.c, "web", 0, "default") {
		t.Fatal("a session in dontAsk, which denies a question alone, takes no line")
	}
}

const (
	waitsForStart = "web skips permission questions, so nestbox can begin turns there only after a restart; until then messages come in with your next message there."
	comesInToo    = "Letting nestbox begin turns in web also lets in messages that other sessions send there with Claude Code's own tools."
)

// In every mode, since a session can be switched to another at any time; and gone with
// the last item that has nestbox begin a turn there.
func TestWhereNestboxBeginsTurnsByItselfTheLineIsLetInFromTheNextStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.writeSettings("", bypassWeb)
	letsIn := func(when string, want bool) {
		t.Helper()
		for _, f := range []string{"web", "docs"} {
			w.restartNow(f)
			if got := strings.Contains(w.serviceFile(f), `"crossSessionInbound": "accept"`); got != want {
				t.Fatalf("%s: %s lets a line in: %v", when, f, got)
			}
		}
	}
	letsIn("where nestbox begins no turn", false)
	w.turns = map[string]bool{"web": true, "docs": true}
	if got := w.c.SettingSays("folder.deliver", "web"); got != comesInToo {
		t.Fatalf("where the hook that waits begins turns: %q", got)
	}
	w.updated(bypassWeb)
	for _, key := range []string{"defaults.deliver", "folder.deliver"} {
		if got := w.c.SettingSays(key, "web"); got != waitsForStart+" "+comesInToo {
			t.Fatalf("%s: the answer %q", key, got)
		}
	}
	if got := w.c.SettingSays("folder.deliver", "docs") + w.c.SettingSays("entry.deliver", ""); got != "" {
		t.Fatalf("the answer to a change of another list: %q", got)
	}
	if records.TakesLine(w.c, "web", 0, "bypassPermissions") || !records.TakesLine(w.c, "docs", 0, "default") || records.TakesLine(w.c, "docs", 0, "bypassPermissions") {
		t.Fatal("a line is taken only where permission questions are asked, before the next start")
	}
	if got := w.c.SettingSays("skillOverrides.deliver", ""); got != "" {
		t.Fatalf("a setting of Claude Code's own: the answer %q", got)
	}
	letsIn("with such an item", true)
	if !records.TakesLine(w.c, "web", 0, "bypassPermissions") || !records.TakesLine(w.c, "docs", 0, "bypassPermissions") {
		t.Fatal("not taken after the start")
	}
	if got := w.c.SettingSays("folder.deliver", "web"); got != comesInToo {
		t.Fatalf("the answer after the start: %q", got)
	}
	w.turns = map[string]bool{"docs": true}
	if got := w.c.SettingSays("folder.deliver", "web"); got != "Until web is restarted, other sessions can still write into its sessions that skip permission questions, with Claude Code's own tools. To end that, run 'nestbox restart web'; it restarts once it is idle." {
		t.Fatalf("the answer once the last one of web is gone: %q", got)
	}
	for key, folder := range map[string]string{"folder.deliver": "docs", "defaults.deliver": ""} {
		if got := w.c.SettingSays(key, folder); strings.Contains(got, "web") {
			t.Errorf("%s of %q speaks of another folder: %q", key, folder, got)
		}
	}
	w.turns = nil
	letsIn("once the last one is gone", false)
	if got := w.c.SettingSays("folder.deliver", "web"); got != "" {
		t.Fatalf("the answer without one: %q", got)
	}
}

// One session of a folder that asks was switched to skip the questions: it is named.
func TestASessionSwitchedToSkipPermissionQuestionsIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.turns = map[string]bool{"docs": true}
	w.sessions = []records.SessionRecord{{ID: "a", Address: w.c.Host() + "/docs/1", Folder: "docs", Active: true, Mode: "bypassPermissions"},
		{ID: "b", Address: w.c.Host() + "/docs/2", Folder: "docs", Active: true, Mode: "default"},
		{ID: "c", Address: w.c.Host() + "/docs/3", Folder: "docs", Mode: "bypassPermissions"},
		{ID: "d", Address: w.c.Host() + "/web/1", Folder: "web", Active: true, Mode: "bypassPermissions"}}
	w.updated("")
	want := "docs/1 skips permission questions, so nestbox can begin turns there only after a restart of docs; until then messages come in with your next message there. " +
		strings.ReplaceAll(comesInToo, "in web", "in docs/1")
	want = strings.ReplaceAll(want, "in web", "in docs/1")
	if got := w.c.SettingSays("folder.deliver", "docs"); got != want {
		t.Fatalf("before the next start: %q", got)
	}
}

func TestTheModeAFoldersSessionsStartInIsReadForOthers(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"web", "docs"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "dontAsk"}}`) })
	w.writeSettings("", bypassWeb)
	if web, docs := records.StartMode(w.c, "web"), records.StartMode(w.c, "docs"); web != "bypassPermissions" || docs != "dontAsk" {
		t.Fatalf("web %q, docs %q", web, docs)
	}
}

// The user's own value holds at once, though the service still runs with nestbox's.
func TestAValueTheUserSetsWhileTheServiceRunsKeepsTheLineOut(t *testing.T) {
	t.Parallel()
	for value, takes := range map[string]bool{"accept": true, "hold": false, "refuse": false} {
		for _, where := range []string{"user", "folder", "managed"} {
			w := newWorld(t, "web")
			w.turns = map[string]bool{"web": true}
			w.restartNow("web")
			if !records.TakesLine(w.c, "web", 0, "default") {
				t.Fatal("not taken before")
			}
			text := `{"crossSessionInbound": "` + value + `"}`
			path := w.locator.UserSettings
			switch where {
			case "folder":
				path = filepath.Join(w.project("web"), ".claude", "settings.json")
			case "managed":
				path = filepath.Join(w.locator.ManagedDir, "managed-settings.json")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := records.TakesLine(w.c, "web", 0, "default"); got != takes {
				t.Errorf("%s, by the %s's file: takes a line %v", value, where, got)
			}
		}
	}
}

// Items of new sessions alone let the line into these from their beginning, so nothing
// waits for the service's next start.
func TestANewSessionTakesALineWithoutAStartOfTheService(t *testing.T) {
	t.Parallel()
	r := newRoom(t, fakeclaude.Control{}, "web")
	r.writeSettings("", bypassWeb)
	r.restartNow("web")
	before := r.open("web", "")
	r.turns, r.newOnly = map[string]bool{"web": true}, true
	if got := r.c.SettingSays("folder.deliver", "web"); got != comesInToo {
		t.Errorf("the answer: %q", got)
	}
	after := r.open("web", "")
	for s, takes := range map[opened.Session]bool{before: false, after: true} {
		if got := records.TakesLine(r.c, "web", numberOf(s), "bypassPermissions"); got != takes {
			t.Errorf("%s takes a line: %v", s.Address, got)
		}
	}
	if records.TakesLine(r.c, "web", 0, "bypassPermissions") {
		t.Error("so does a session of the service, before its next start")
	}
}

func numberOf(s opened.Session) int {
	n, _ := strconv.Atoi(s.Address[strings.LastIndex(s.Address, "/")+1:])
	return n
}

// A notice that begins turns lets the line in as an item does, and its answer says so in its own words.
func TestANoticeThatBeginsTurnsSaysWhatItLetsIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.writeSettings("", bypassWeb)
	w.restartNow("web")
	w.updated(bypassWeb)
	w.turns = map[string]bool{"web": true}
	for key, want := range map[string]string{
		"inbox.notice.way":    "web skips permission questions, so nestbox can begin turns there only after a restart. " + comesInToo,
		"inbox.notice.repeat": "",
	} {
		if got := w.c.SettingSays(key, ""); got != want {
			t.Errorf("%s: %q", key, got)
		}
	}
}

// Settings that keep out what comes from outside keep out a wake as well, which asks no
// setting of Claude Code's; without one, and with the value that lets it in, none does.
func TestASettingThatKeepsOutWhatComesFromOutsideIsTold(t *testing.T) {
	t.Parallel()
	for value, shut := range map[string]bool{"": false, "accept": false, "hold": true, "refuse": true} {
		w := newWorldWith(t, []string{"web"}, func(w *world) {
			if value != "" {
				w.userSettings(`{"crossSessionInbound": "` + value + `"}`)
			}
		})
		if got := records.ClosedOutside(w.c, "web", 0); got != shut {
			t.Errorf("%q: keeps it out %v", value, got)
		}
	}
}

// updated has another version of nestbox run, whose plugin the services have only from their
// next start.
func (w *world) updated(folders string) {
	w.t.Helper()
	w.h.RestartAs("1.0.1")
	w.writeSettings("", folders)
}
