package launch_test

import (
	"path/filepath"
	"testing"

	"nestbox/internal/core"
)

func (w *world) statusField(folder, field string) any {
	w.t.Helper()
	v, ok := w.c.Status().Folders[folder][field]
	if !ok {
		w.t.Fatalf("status has no %s of %s", field, folder)
	}
	return v.Value
}

// A new folder with no start mode and no user setting: no mode is passed, the
// status shows the bypass mark where no sandbox is in effect.
func TestANewFolderStartsWithoutAModeAndStatusShowsTheBypassMark(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	if hasArg(w.spec("alpha").Args, "--permission-mode") {
		t.Fatal("no mode is passed")
	}
	if w.statusField("alpha", "can_bypass_confirmation") != true {
		t.Error("no sandbox in effect: the bypass mark")
	}
	sb := w.statusField("alpha", "sandbox").(map[string]any)
	if sb["in_effect"] != false || sb["source"] != "" {
		t.Errorf("sandbox %v", sb)
	}
}

// A sandbox in one folder's local file and none for another: status shows
// the first in effect from that file, the second with the bypass mark, and no
// event opens.
func TestAFoldersSandboxIsShownFromItsFileAndAnotherFolderHasTheBypassMark(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha", "beta")
	alpha := w.project("alpha")
	local := filepath.Join(alpha, ".claude", "settings.local.json")
	writeRaw(t, local, `{"sandbox":{"enabled":true}}`)
	w.h.Settle()
	sb := w.statusField("alpha", "sandbox").(map[string]any)
	if sb["in_effect"] != true || sb["source"] != local {
		t.Errorf("alpha sandbox %v", sb)
	}
	if w.statusField("alpha", "can_bypass_confirmation") != false {
		t.Error("a contained service has no bypass mark")
	}
	if sb := w.statusField("beta", "sandbox").(map[string]any); sb["in_effect"] != false {
		t.Errorf("beta sandbox %v", sb)
	}
	if w.statusField("beta", "can_bypass_confirmation") != true {
		t.Error("beta carries the bypass mark")
	}
	if len(w.h.Events(true)) != 0 {
		t.Errorf("no event: %+v", w.h.Events(true))
	}
}

func TestASandboxInTheUserSettingsCoversEveryServiceAndAHandEditShowsAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	if w.statusField("alpha", "can_bypass_confirmation") != true {
		t.Fatal("the mark first")
	}
	writeRaw(t, w.locator.UserSettings, `{"sandbox":{"enabled":true}}`)
	if w.statusField("alpha", "can_bypass_confirmation") != false || w.statusField(core.EntryFolder, "can_bypass_confirmation") != false {
		t.Fatal("the user's sandbox contains every service, read at the request")
	}
}

func TestADenyRuleOnTheCommandToolTakesTheBypassMarkAway(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	writeRaw(t, filepath.Join(w.project("alpha"), ".claude", "settings.json"), `{"permissions":{"deny":["Bash"]}}`)
	if w.statusField("alpha", "can_bypass_confirmation") != false {
		t.Fatal("no command tool, no mark")
	}
}

func TestStatusIsUnknownWhereManagedSettingsCannotBeRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	// A managed file that is a folder cannot be read as a file.
	writeRaw(t, filepath.Join(w.locator.ManagedDir, "managed-settings.json", "x"), `{}`)
	for _, field := range []string{"sandbox", "can_bypass_confirmation"} {
		if v := w.c.Status().Folders["alpha"][field]; v.Value != nil || !v.Unread {
			t.Errorf("%s %+v, want unread", field, v)
		}
	}
}
