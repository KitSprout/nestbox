package launch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core"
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

func TestWherePermissionQuestionsAreSkippedTheLineIsLetInFromTheNextStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.writeSettings("", bypassWeb)
	w.restartNow("web")
	if strings.Contains(w.serviceFile("web"), "crossSessionInbound") {
		t.Fatal("let in with the question off")
	}
	w.writeSettings("inbox.waiting_notice_after = \"12h\"\n", bypassWeb)
	if core.TakesLine(w.c, "web", "bypassPermissions") || !core.TakesLine(w.c, "docs", "default") || core.TakesLine(w.c, "docs", "bypassPermissions") {
		t.Fatal("a line is taken only where permission questions are asked, before the next start")
	}
	if got := w.c.SettingSays("inbox.waiting_notice_after", ""); got != "Where permission questions are skipped it asks only from the service's next start: web." {
		t.Fatalf("the answer: %q", got)
	}
	w.restartNow("web")
	if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !core.TakesLine(w.c, "web", "bypassPermissions") {
		t.Fatalf("not let in after the start:\n%s", w.serviceFile("web"))
	}
	w.restartNow("docs")
	if strings.Contains(w.serviceFile("docs"), "crossSessionInbound") {
		t.Fatal("let in where it is not needed")
	}
	if got := w.c.SettingSays("inbox.waiting_notice_after", ""); got != "" {
		t.Fatalf("the answer after the start: %q", got)
	}
}

func TestTheUsersOwnValueForLinesFromOutsideStands(t *testing.T) {
	t.Parallel()
	for value, takes := range map[string]bool{"accept": true, "hold": false, "refuse": false} {
		w := newWorldWith(t, []string{"web", "docs"}, func(w *world) { w.userSettings(`{"crossSessionInbound": "` + value + `"}`) })
		w.writeSettings("inbox.waiting_notice_after = \"12h\"\n", bypassWeb)
		w.restartNow("web")
		if strings.Contains(w.serviceFile("web"), "crossSessionInbound") {
			t.Errorf("%s: nestbox wrote a value over the user's", value)
		}
		for _, f := range []string{"web", "docs"} {
			if got := core.TakesLine(w.c, f, "default"); got != takes {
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
	if core.TakesLine(w.c, "web", "default") {
		t.Fatal("taken though the folder holds it")
	}
}

func TestAModeSetInClaudeCodesOwnSettingsCountsForTheLine(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "bypassPermissions"}}`) })
	w.writeSettings("inbox.waiting_notice_after = \"12h\"\n", "[[folder]]\nshort = \"web\"\npath = \"/w\"\n")
	if got := w.c.SettingSays("inbox.waiting_notice_after", ""); !strings.Contains(got, "web") || core.TakesLine(w.c, "web", "") {
		t.Fatalf("before the next start: %q", got)
	}
	w.restartNow("web")
	if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !core.TakesLine(w.c, "web", "") {
		t.Fatalf("after it:\n%s", w.serviceFile("web"))
	}
	w = newWorldWith(t, []string{"web"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "dontAsk"}}`) })
	if core.TakesLine(w.c, "web", "") || !core.TakesLine(w.c, "web", "default") {
		t.Fatal("a session that starts in dontAsk is asked, or one switched from it is not")
	}
}

func TestASubscriptionThatBringsMessagesInByItselfLetsTheLineInFromTheNextStart(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ host, folders, key string }{
		"the host default": {"defaults.subscribe = [{when = \"auto\"}]\n", bypassWeb, "defaults.subscribe"},
		"the folder's own": {"", "[[folder]]\nshort = \"web\"\npath = \"/w\"\npermission_mode = \"bypassPermissions\"\nsubscribe = [{when = \"ask\"}]\n" +
			"[[folder]]\nshort = \"docs\"\npath = \"/d\"\n", "folder.subscribe"},
	} {
		w := newWorld(t, "web", "docs")
		w.writeSettings("defaults.subscribe = [\"messages\"]\n", bypassWeb)
		w.restartNow("web")
		if strings.Contains(w.serviceFile("web"), "crossSessionInbound") {
			t.Fatalf("%s: let in for a subscription at the next turn", name)
		}
		w.writeSettings(c.host, c.folders)
		if got := w.c.SettingSays(c.key, "web"); got != "Where permission questions are skipped messages come in by themselves or are asked about only from the service's next start: web." {
			t.Fatalf("%s: the answer %q", name, got)
		}
		w.restartNow("web")
		if !strings.Contains(w.serviceFile("web"), `"crossSessionInbound": "accept"`) || !core.TakesLine(w.c, "web", "bypassPermissions") {
			t.Fatalf("%s: not let in after the start:\n%s", name, w.serviceFile("web"))
		}
		if got := w.c.SettingSays(c.key, "web"); got != "" {
			t.Fatalf("%s: the answer after the start: %q", name, got)
		}
	}
}

func TestTheModeAFoldersSessionsStartInIsReadForOthers(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, []string{"web", "docs"}, func(w *world) { w.userSettings(`{"permissions": {"defaultMode": "dontAsk"}}`) })
	w.writeSettings("", bypassWeb)
	if web, docs := core.StartMode(w.c, "web"), core.StartMode(w.c, "docs"); web != "bypassPermissions" || docs != "dontAsk" {
		t.Fatalf("web %q, docs %q", web, docs)
	}
}
