package sessions_test

import (
	"testing"

	"nestbox/internal/core"
)

func TestAnotherPlaceOfASessionOpenedByHandIsTold(t *testing.T) {
	w := newWorld(t, "", nil)
	told := 0
	w.c.On(core.OnNotify(core.NotifyHandPlaced, core.Observe, func(any) { told++ }))
	hand := handSignals(t, w)
	step := func(what string, want int, do func()) {
		t.Helper()
		told = 0
		do()
		w.Settle()
		if told != want {
			t.Errorf("%s: told %d times, want %d", what, told, want)
		}
	}
	start := map[string]string{"cwd": "/srv/web", "session_id": "local-1"}
	step("its first signal", 1, func() { hand("SessionStart", start) })
	w.Advance(1e9)
	step("a turn", 0, func() { hand("UserPromptSubmit", start) })
	step("its folder removed", 1, func() { w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: "/srv/web"}) })
}
