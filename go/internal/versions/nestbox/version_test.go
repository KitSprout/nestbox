package nestbox

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

func (e *env) look() *api.NestboxVersions {
	e.T.Helper()
	done := false
	e.m.Look(func() { done = true })
	e.Settle()
	if !done {
		e.T.Fatal("not told of the end")
	}
	return e.m.Versions()
}

// What a check found out by fetching a release is not forgotten by a look, which fetches
// nothing.
func TestALookKeepsWhyAReleaseWaitsForAnExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	if err := e.install("notes", extension.Record{}); err != nil {
		t.Fatal(err)
	}
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0")) // it has a command of that name
	e.Advance(time.Hour)
	if v := e.look(); v.Outcome != api.OutcomeWaiting || v.Reason != api.ReasonExtension || v.Available != "1.1.0" {
		t.Errorf("%+v", v)
	}
	publish(e.site, info("1.2.0", "1.0.0", "1.0.0"))
	if v := e.look(); v.Outcome != api.OutcomeNewVersion || v.Available != "1.2.0" {
		t.Errorf("a later release: %+v", v)
	}
}

func TestAPreparedUpdateNamesTheJobItWaitsFor(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.job("backup", true)
	e.updateRun(coredecl.UpdateArgs{})
	if v := e.m.Versions(); v.Switch == nil || v.Switch.To != "1.1.0" || v.Switch.WaitingFor != "backup" || v.Outcome != "switching" {
		t.Fatalf("%+v, %+v", v, v.Switch)
	}
	checked := e.m.st.LastCheck
	e.Advance(time.Second)
	if e.look(); !e.m.st.LastCheck.Equal(checked) {
		t.Error("a look was made while an update is prepared")
	}
}

func TestAnUpdateAskedForDuringALookIsMadeAfterIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly + "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	done := false
	e.m.Look(func() { done = true })
	e.updateRun(coredecl.UpdateArgs{})
	if !done || len(e.tried()) != 1 {
		t.Errorf("told %v, tried %v", done, e.tried())
	}
}

func TestALookRecordsARefusedRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.site.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("no signature"))
	v := e.look()
	if x := e.m.vers["1.1.0"]; v.Outcome != api.OutcomeRefused || v.Reason == "" || x == nil || x.State != items.Refused {
		t.Errorf("%+v, row %+v", v, x)
	}
}

// A folder that is held keeps the earlier version until its hold ends.
func TestAFolderOnTheEarlierVersionIsNamedWithItsHold(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.busy(true, "a")
	e.health("1.0.0", "1.0.0")
	e.w.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	e.Settle()
	v := e.m.Versions()
	i := slices.IndexFunc(v.FoldersOnOtherVersion, func(o api.OtherVersion) bool { return o.Folder == "a" })
	if b, _ := json.Marshal(v.FoldersOnOtherVersion); i < 0 || v.FoldersOnOtherVersion[i].Version != "1.0.0" || v.FoldersOnOtherVersion[i].Hold != "login_invalid" {
		t.Errorf("%s", b)
	}
}

// A sweep that a check kept from running runs once that has ended, one time, and none runs
// while a check does.
func TestASweepThatMeetsACheckRunsOnceItHasEnded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly + "nestbox = \"off\"\n"})
	e.Settle()
	ran := 0
	e.m.Look(func() {})
	if _, now := e.m.Shelf(); now {
		t.Fatal("no check is under way")
	}
	e.m.SweepLater(func() {
		if _, now := e.m.Shelf(); !now {
			t.Error("run during a check")
		}
		ran++
	})
	e.Settle()
	e.m.Look(func() {})
	e.Settle()
	if ran != 1 {
		t.Errorf("run %d times", ran)
	}

	// Before the keeper's hello nothing is known of what runs: it waits for that too.
	e = newEnv(t, setup{silent: true, update: "nestbox = \"off\"\n"})
	ran = 0
	e.m.SweepLater(func() { ran++ })
	e.m.repairCheck()
	e.Settle()
	if ran != 0 {
		t.Error("run before the keeper said what runs")
	}
	coretest.NewFakeKeeper(t).Attach(e.W)
	e.Settle()
	if ran != 1 {
		t.Errorf("run %d times after the keeper's hello", ran)
	}
}

// What a conversion could not keep is told by its own record until the next switch of
// nestbox, also once the journal is that of a switch of Claude Code.
func TestWhatAConversionCouldNotKeepIsToldByItsRecord(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	j.End(switchlog.OutcomeDone, "", "", time.Unix(1_800_000_000, 0))
	e := updated(t, setup{journal: j})
	if err := switchlog.WriteRecord(e.m.c.Layout(), e.m.c.Clock(), j.ID, "1.1.0", []switchlog.Line{{What: "rules", Entry: "r", Text: "A rule names a former tool.", Tell: true}}); err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"by its own journal", "by Claude Code's"} {
		if l := e.m.Versions().LastSwitch; l == nil || l.To != "1.1.0" || !slices.Equal(l.Notes, []string{"A rule names a former tool."}) {
			t.Errorf("%s: %+v", when, l)
		}
		c := &switchlog.Journal{ID: "sw-c", Caller: switchlog.CallerAutomatic, Kind: switchlog.KindClaude, From: "2.1.1", To: "2.1.2"}
		c.Begin(switchlog.StageServices, time.Unix(1_800_000_100, 0))
		c.End(switchlog.OutcomeDone, "", "", time.Unix(1_800_000_200, 0))
		e.SwitchGoesTo(c)
	}
}
