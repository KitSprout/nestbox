package launch_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// below is the hook of the service's settings file that shows something below an answer;
// nil for none.
func (w *world) belowHook(folder string) map[string]any {
	w.t.Helper()
	var f struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(w.serviceFile(folder)), &f); err != nil {
		w.t.Fatal(err)
	}
	if len(f.Hooks) == 0 {
		return nil
	}
	g := f.Hooks["MessageDisplay"]
	if len(f.Hooks) != 1 || len(g) != 1 || g[0].Matcher != "" || len(g[0].Hooks) != 1 {
		w.t.Fatalf("hooks %+v", f.Hooks)
	}
	return g[0].Hooks[0]
}

// The hook of each shown text is there only while a notice stands below an answer, from
// the service's next start, and is no reason for one.
func TestTheHookOfAShownTextIsRegisteredWhileANoticeNeedsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "web", "docs")
	w.restartNow("web")
	w.restartNow("docs")
	if h := w.belowHook("web"); h != nil {
		t.Fatalf("without a notice: %v", h)
	}
	before := w.serviceFile("web")
	restarts := len(w.h.Keeper.Sent("restart"))
	w.below = map[string]bool{"web": true, "docs": true}
	const says = "Shown below an answer in docs, web only from the next start: until their services start again their sessions show nothing there. Run 'nestbox restart --all' to start again now."
	for _, key := range []string{"inbox.notice.way", "inbox.notice.format", "events.notice.first"} {
		if got := w.c.SettingSays(key, ""); got != says {
			t.Errorf("%s: %q", key, got)
		}
	}
	const brings = "You see the messages that come into docs, web only from the next start; until then Claude is given them and you are not shown them. Run 'nestbox restart --all' to start again now."
	for _, key := range []string{"defaults.deliver", "folder.deliver"} {
		if got := w.c.SettingSays(key, "web"); got != brings {
			t.Errorf("%s: %q", key, got)
		}
	}
	for _, key := range []string{"inbox.capacity", "folder.notice.way"} {
		if got := w.c.SettingSays(key, ""); got != "" {
			t.Errorf("%s: %q", key, got)
		}
	}
	w.c.Services().InvalidateSpecs()
	w.h.Settle()
	if w.serviceFile("web") != before || len(w.h.Keeper.Sent("restart")) != restarts {
		t.Error("the file of a running service was changed, or the service restarted")
	}
	w.restartNow("web")
	h := w.belowHook("web")
	if h == nil || h["type"] != "command" || h["command"] != "/bin/sh" || h["timeout"] != 1.0 {
		t.Fatalf("%v", h)
	}
	args, _ := h["args"].([]any)
	if exe := w.h.Layout.NestboxExe(w.c.Version()); len(args) != 4 || args[2] != exe || args[3] != "MessageDisplay" || !strings.HasSuffix(args[1].(string), "|| exit 1") {
		t.Errorf("args %v", args)
	}
	if got := w.c.SettingSays("inbox.notice.format", ""); got != "Shown below an answer in docs only from the next start: until its service starts again its sessions show nothing there. Run 'nestbox restart docs' to start again now." {
		t.Errorf("one left: %q", got)
	}
	w.below = nil
	w.restartNow("web")
	if h := w.belowHook("web"); h != nil {
		t.Errorf("after it was turned off: %v", h)
	}
}
