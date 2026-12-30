package nestbox

import (
	"testing"
	"time"

	"nestbox/internal/core"
)

// A folder that is at work all day holds an update by itself up for as long as
// update.idle_limit says, counted from when the wait began, also over a restart.
func TestAnUpdateByItselfWaitsForIdleFoldersAsLongAsItMay(t *testing.T) {
	t.Parallel()
	const limited = "idle_limit = \"2h\"\n"
	for name, c := range map[string]struct {
		during func(e *env) // after an hour
		goes   bool         // once two hours have passed
	}{
		"nothing happens":        {func(*env) {}, true},
		"nestbox starts again":   {func(e *env) { e.w.busy = true; e.Restart() }, true},
		"the limit is taken off": {func(e *env) { e.w.set("") }, false},
		"updates are turned off": {func(e *env) { e.w.set(limited + "nestbox = \"off\"\n") }, false},
		"a backup begins":        {func(e *env) { e.job("backup", true) }, false},
	} {
		e := updated(t, setup{journal: atServices(), update: limited})
		e.busy(true, "a")
		e.wantRestarts(name+": the idle one", core.EntryFolder)
		e.Advance(time.Hour)
		c.during(e)
		e.Advance(time.Hour - time.Minute)
		e.wantProceeds(name+": before two hours", 0)
		e.Advance(2 * time.Minute)
		want := 0
		if c.goes {
			want = 1
		}
		e.wantProceeds(name+": after two hours", want)
		if !c.goes {
			e.wantRestarts(name+": the folder at work", core.EntryFolder)
		}
		if name == "a backup begins" {
			e.job("backup", false)
			e.wantProceeds("once the backup has ended", 1)
		}
	}
	e := updated(t, setup{journal: atServices()})
	e.busy(true, "a")
	e.Advance(3 * time.Hour)
	e.wantProceeds("without a limit", 0)
	e.w.set("idle_limit = \"3h\"\n") // over at once
	e.Settle()
	e.wantProceeds("a limit that has passed already", 1)
}
