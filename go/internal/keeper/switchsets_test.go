package keeper

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// Of two conversions in a row the second fails, while it converts and then at its
// start: its own set is put back and goes, that of the first stays, by which the host
// can still go back further. Once a second one has succeeded only its own set is left.
func TestTheSetOfAnEarlierConversionStaysUntilALaterOneSucceeds(t *testing.T) {
	t.Parallel()
	const first = "set-20261001T080000Z-0.4.1"
	l := switchHost(t)
	if err := saveSet(l, aSwitch(func(j *switchlog.Journal) { j.Set, j.From, j.To = first, "0.4.1", "0.4.9" }), true); err != nil {
		t.Fatal(err)
	}
	sets := func(wantFirst, wantSecond bool) {
		t.Helper()
		setThere(t, l, first, wantFirst)
		setThere(t, l, setName, wantSecond)
	}
	sets(true, false)

	h, execs := switchKeeper(t, l, harnessVersion, "")
	h.hello()
	tellStandIn(t, l, switchTo, "convert fail row 7 of events")
	h.mustSwitch(aSwitch(nil))
	h.hello()
	h.waitResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeConvertFailed)
	wantData(t, l, dataBefore)
	sets(true, false)

	tellStandIn(t, l, switchTo, "")
	h.mustSwitch(aSwitch(nil))
	h.waitExec(execs, l.NestboxExe(switchTo))
	sets(true, true)
	h, execs = nextKeeper(t, l)
	h.keeperHello()
	h.endWarden()
	if r := h.waitExec(execs, ownExe(t)).journal.Result; r == nil || r.Outcome != switchlog.OutcomeReturned || r.Stage != switchlog.StageStart {
		t.Fatalf("the result of a start that failed: %+v", r)
	}
	wantData(t, l, dataBefore)
	sets(true, false)

	converted(t, l)
	writeJournal(t, l, aSwitch(handedOver))
	h, _ = nextKeeper(t, l)
	h.keeperHello()
	h.helloTo()
	h.healthKnownGood("h", "0.4.9")
	if r := h.request(ipc.Message{Type: ipc.TypeSwitchCanary, ID: "c", Canary: &ipc.SwitchCanary{Folder: "web", OK: true}}); !r.OK {
		t.Fatalf("switch_canary: %+v", r)
	}
	h.waitResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	wantData(t, l, dataConverted())
	eventually(t, "the first set to go", func() bool {
		_, err := os.Stat(l.BackupSet(first))
		return errors.Is(err, fs.ErrNotExist)
	})
	sets(false, true)
}
