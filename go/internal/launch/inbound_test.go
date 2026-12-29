package launch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core/records"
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
			if got := records.TakesLine(w.c, f, "default"); got != takes {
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
	if records.TakesLine(w.c, "web", "default") {
		t.Fatal("taken though the folder holds it")
	}
}

func TestAModeSetInClaudeCodesOwnSettingsCountsForTheLine(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "bypassPermissions"}}`) })
	w.turns = map[string]bool{"web": true}
	w.writeSettings("", "[[folder]]\nshort = \"web\"\npath = \"/w\"\n")
	if got := w.c.SettingSays("defaults.deliver", ""); !strings.Contains(got, "web") || records.TakesLine(w.c, "web", "") {
		t.Fatalf("before the next start: %q", got)
	}
	w.restartNow("web")
	if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !records.TakesLine(w.c, "web", "") {
		t.Fatalf("after it:\n%s", w.serviceFile("web"))
	}
	w = newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "dontAsk"}}`) })
	if !records.TakesLine(w.c, "web", "") || !records.TakesLine(w.c, "web", "default") {
		t.Fatal("a session in dontAsk, which denies a question alone, takes no line")
	}
}

func TestWhereNestboxBeginsTurnsByItselfTheLineIsLetInFromTheNextStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.writeSettings("", bypassWeb)
	w.restartNow("web")
	if strings.Contains(w.serviceFile("web"), "crossSessionInbound") {
		t.Fatal("let in where nestbox begins no turn")
	}
	w.turns = map[string]bool{"web": true, "docs": true}
	for _, key := range []string{"defaults.deliver", "folder.deliver", "entry.deliver"} {
		if got := w.c.SettingSays(key, "web"); got != "Permission questions are skipped in web, so until its service starts again nestbox begins no turn there and messages come in when you next speak there." {
			t.Fatalf("%s: the answer %q", key, got)
		}
	}
	if records.TakesLine(w.c, "web", "bypassPermissions") || !records.TakesLine(w.c, "docs", "default") || records.TakesLine(w.c, "docs", "bypassPermissions") {
		t.Fatal("a line is taken only where permission questions are asked, before the next start")
	}
	if got := w.c.SettingSays("skillOverrides.deliver", ""); got != "" {
		t.Fatalf("a setting of Claude Code's own: the answer %q", got)
	}
	w.restartNow("web")
	if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !records.TakesLine(w.c, "web", "bypassPermissions") {
		t.Fatalf("not let in after the start:\n%s", w.serviceFile("web"))
	}
	if got := w.c.SettingSays("folder.deliver", "web"); got != "" {
		t.Fatalf("the answer after the start: %q", got)
	}
	w.restartNow("docs")
	if strings.Contains(w.serviceFile("docs"), "crossSessionInbound") {
		t.Fatal("let in where it is not needed")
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
