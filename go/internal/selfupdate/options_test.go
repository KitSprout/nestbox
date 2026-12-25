package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// binAt points bin/nestbox at version v.
func (e *env) binAt(v string) {
	e.T.Helper()
	if err := os.MkdirAll(filepath.Dir(e.Layout.Bin()), 0o700); err != nil {
		e.T.Fatal(err)
	}
	if err := os.Symlink(e.Layout.NestboxExe(v), e.Layout.Bin()); err != nil {
		e.T.Fatal(err)
	}
}

func (e *env) updateRun(a coredecl.UpdateArgs) {
	e.T.Helper()
	if r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, a); !r.OK {
		e.T.Fatalf("update run: %+v", r.Error)
	}
	e.Settle()
}

func trialOf(m ipc.Message) string {
	if m.TrialTime == nil {
		return "none"
	}
	return time.Duration(*m.TrialTime).String()
}

func TestTheTrialsTimeIsGivenToTheKeeperWithEachTrial(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) != 1 || trialOf(up[0]) != "10m0s" {
		t.Fatalf("upgrade_warden %+v", up)
	}
	n := newEnv(t, setup{})
	n.site.Publish("1.1.0", script("1.1.0"))
	n.updateRun(coredecl.UpdateArgs{NoTrial: true})
	if up := n.upgrades(ipc.TypeUpgradeWarden); len(up) != 1 || trialOf(up[0]) != "0s" {
		t.Fatalf("with no trial: upgrade_warden %+v", up)
	}
}

// The options stay for the version they were given for across the warden's
// replacement, and the next version has none.
func TestUpdateRunsOptionsHoldForItsVersionOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.m.st = state{}
	if err := e.m.load(); err != nil {
		t.Fatal(err)
	}
	if o := e.m.optsFor("1.1.0"); !o.Now || !o.NoTrial {
		t.Fatalf("after a restart: %+v", o)
	}
	if o := e.m.optsFor("1.2.0"); o.Now || o.NoTrial {
		t.Fatalf("another version: %+v", o)
	}
}

func TestUpdateRunNowAndNoTrialReachAnUpdateThatAlreadyWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.site.Publish("1.1.0", script("1.1.0"))
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked while a folder is busy")
	}
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	if up := e.upgrades(ipc.TypeUpgradeKeeper); len(up) != 1 || trialOf(up[0]) != "0s" {
		t.Fatalf("upgrade_keeper %+v", up)
	}
}

func (e *env) switchText() string {
	var u coredecl.UpdateReply
	e.Decode(e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil), &u)
	for _, p := range u.Parts {
		if p.Row != nil {
			return p.Row.State
		}
	}
	return ""
}

func TestASwitchIsShownWithItsEndUntilBinMoves(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	at := func(d time.Duration) string {
		return "switching, done about " + e.Clock.Now().Add(d).Local().Format("15:04")
	}
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHealthReply, Version: "1.0.0", KnownGoodWarden: "1.0.0",
		WardenTrialEnds: e.Clock.Now().Add(4 * time.Minute)})
	e.Settle()
	if got := e.switchText(); got != at(14*time.Minute) {
		t.Errorf("the warden's trial: %q, want %q", got, at(14*time.Minute))
	}
	if u := e.nestboxUpdate(); u["switching_to"] != "1.1.0" || u["switching_done_at"] == "" {
		t.Errorf("fields %v", u)
	}
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
	e.health("1.0.0", "1.1.0", nil)
	if got := e.switchText(); got != "switching, waiting for idle folders" {
		t.Errorf("waiting for idle: %q", got)
	}
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Ends: e.Clock.Now().Add(7 * time.Minute)})
	if got := e.switchText(); got != at(7*time.Minute) {
		t.Errorf("the keeper's trial: %q, want %q", got, at(7*time.Minute))
	}
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	if got := e.switchText(); strings.Contains(got, "switching") {
		t.Errorf("after bin moved: %q", got)
	}
}

// With bin/nestbox at the new version, a service that still runs the one
// before is named in the update list, its JSON and the status.
func TestAServiceStillOnTheEarlierVersionIsNamedUntilItRunsTheNewOne(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.binAt("1.0.0")
	e.busy(true, "a", core.EntryFolder)
	e.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	if got, want := e.switchText(), "another version still runs in a, entry"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if u := e.nestboxUpdate(); !slices.Equal(u["other_version_in"].([]string), []string{"a", core.EntryFolder}) {
		t.Errorf("fields %v", u)
	}
	if v := e.w.c.Status().Folders["a"]["other_nestbox_version"].Value; v != "1.0.0" {
		t.Errorf("a's field %v", v)
	}
	e.busy(false, "a", core.EntryFolder)
	if got := e.switchText(); strings.Contains(got, "another version") {
		t.Errorf("once they run it: %q", got)
	}
	if u := e.nestboxUpdate(); len(u["other_version_in"].([]string)) != 0 {
		t.Errorf("fields %v", u)
	}
	if v := e.w.c.Status().Folders["a"]["other_nestbox_version"].Value; v != "" {
		t.Errorf("a's field %v", v)
	}
}

// The options of update run hold until every service runs the new version,
// one that is ending for it or has not started yet included.
func TestUpdateRunsOptionsEndOnlyOnceEveryServiceRunsTheNewVersion(t *testing.T) {
	t.Parallel()
	inUpdate := func() *env {
		e := updated(t, setup{})
		e.binAt("1.1.0")
		e.m.st.Forced, e.m.st.Opts = "1.1.0", coredecl.UpdateArgs{Now: true, NoTrial: true}
		return e
	}

	e := inUpdate()
	old := e.Keeper.Services()[0]
	e.busy(true, "a") // a change: the services are restarted
	replaced := e.Keeper.Services()[0]
	if e.runs("a") != "1.1.0" {
		t.Fatalf("a runs %q", e.runs("a"))
	}
	e.Keeper.Report(old) // it has not ended yet
	e.health("1.1.0", "1.1.0", nil)
	if !e.m.st.Opts.Now {
		t.Error("the options are gone while a service on the earlier version ends")
	}
	e.Keeper.Report(replaced)
	e.Settle()
	if e.m.st.Opts.Now {
		t.Error("the options stay with every service on the new version")
	}

	e = inUpdate()
	e.w.missing["a"] = "not read yet"
	waiting := e.Keeper.Services()[0]
	waiting.State, waiting.PID = ipc.StateBackoff, 0
	e.Keeper.Report(waiting)
	e.health("1.1.0", "1.1.0", nil)
	if !e.m.st.Opts.Now {
		t.Error("the options are gone while a service is to start on the earlier version")
	}
	clear(e.w.missing)
	e.w.c.Services().InvalidateSpecs()
	e.Settle()
	if e.m.st.Opts.Now || e.runs("a") != "1.1.0" {
		t.Errorf("a runs %q, options %+v", e.runs("a"), e.m.st.Opts)
	}
}

// The last check found the version that runs by now: the update list no longer
// says that it was placed.
func TestAfterASwitchTheUpdateListSaysUpToDate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ running, found, state, want string }{
		{"1.1.0", "1.1.0", statePlaced, "up to date"},
		{"1.1.0", "", "", "up to date"}, // recorded by the nestbox before this one
		{"1.1.0", "1.2.0", statePlaced, "new version placed"},
		{"1.1.0", "1.2.0", stateBad, "newest release failed its trial"},
		{"1.3.0", "1.2.0", stateBad, "up to date"}, // a newer one was installed since
		{"dev", "1.2.0", statePlaced, "new version placed"},
	} {
		e := newEnv(t, setup{version: c.running})
		e.m.st.LastCheck, e.m.st.Outcome, e.m.st.Found = e.Clock.Now(), outcomeNew, c.found
		e.m.setVersion("9.9.9", stateBad, "warden", "") // an older finding, withdrawn since
		if c.found != "" {
			e.m.setVersion(c.found, c.state, "", "aa")
		}
		if got := e.switchText(); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
		if u := e.nestboxUpdate(); u["last_outcome"] != outcomeNew {
			t.Errorf("the JSON keeps what the check found: %v", u["last_outcome"])
		}
	}
}

func TestTheVersionACheckFoundOutlastsTheWarden(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateNow()
	e.m.st = state{}
	if err := e.m.load(); err != nil || e.m.st.Found != "1.1.0" {
		t.Fatalf("found %q, %v", e.m.st.Found, err)
	}
}

func TestAVersionListedBadIsNoSwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.health("1.0.0", "1.1.0", nil)
	e.m.setVersion("1.1.0", stateBad, "keeper", "")
	if to, _ := e.m.switching(); to != "" {
		t.Fatalf("switching to %s", to)
	}
}

// The check of a new version reads its name and version only: the line may
// go on with a switch under way.
func TestANewVersionThatTellsOfASwitchIsStillThatVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	exe := filepath.Join(t.TempDir(), "nestbox")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho 'nestbox 1.2.0 (1.3.0 switching, done about 14:20)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := readVersion(t.Context(), e.Clock, exe, "1.2.0"); err != nil {
		t.Error(err)
	}
	if err := readVersion(t.Context(), e.Clock, exe, "1.3.0"); err == nil {
		t.Error("taken for another version")
	}
}

// rolledBack has the keeper report that version v failed its trial.
func (e *env) rolledBack(v string) {
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypePendingRecords,
		Records: []ipc.Record{{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: v, Detail: "ended"}}})
	e.Settle()
}

func TestUpdateRunsOptionsEndWhenTheVersionIsRolledBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.rolledBack("1.1.0")
	e.updateNow()
	up := e.upgrades(ipc.TypeUpgradeWarden)
	if len(up) != 2 || !up[1].Retry || trialOf(up[1]) != "10m0s" {
		t.Fatalf("a plain update run after the rollback: %+v", up)
	}
	if o := e.m.optsFor("1.1.0"); o != (coredecl.UpdateArgs{}) {
		t.Fatalf("options %+v", o)
	}
}

func TestUpdateRunsOptionsEndWhenAnotherVersionIsTakenOrTheirsIsComplete(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
	e.site.Publish("1.2.0", script("1.2.0"))
	e.updateNow()
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) != 2 || up[1].Version != "1.2.0" || trialOf(up[1]) != "10m0s" {
		t.Fatalf("the next version: %+v", up)
	}

	n := newEnv(t, setup{version: "1.1.0"})
	n.binAt("1.0.0")
	n.m.st.Forced, n.m.st.Opts = "1.1.0", coredecl.UpdateArgs{Now: true, NoTrial: true}
	n.health("1.1.0", "1.1.0", &ipc.KeeperTrial{Version: "1.1.0", Attempts: 1, Stable: true})
	if o := n.m.st.Opts; o != (coredecl.UpdateArgs{}) {
		t.Fatalf("once complete: %+v", o)
	}
}

// What the release check finds, or that it finds nothing, makes no difference
// to an update that already waits.
func TestUpdateRunsOptionsReachAWaitingUpdateWhateverTheCheckFinds(t *testing.T) {
	t.Parallel()
	for name, site := range map[string]func(e *env){
		"no release":       func(e *env) {},
		"an older release": func(e *env) { e.site.Publish("1.0.0", script("1.0.0")) },
		"a bad release": func(e *env) {
			e.site.Publish("1.2.0", script("1.2.0"))
			e.m.setVersion("1.2.0", stateRefused, "signature", "")
		},
		"a check under way": func(e *env) { e.m.checking = true },
	} {
		e := newEnv(t, setup{version: "1.1.0"})
		e.binAt("1.0.0")
		site(e)
		e.w.c.Publish(facts.SetBusy(facts.BusySessions, "a", true))
		e.health("1.0.0", "1.1.0", nil)
		e.updateRun(coredecl.UpdateArgs{Now: true, NoTrial: true})
		if up := e.upgrades(ipc.TypeUpgradeKeeper); len(up) != 1 || trialOf(up[0]) != "0s" {
			t.Errorf("%s: upgrade_keeper %+v", name, up)
		}
		if o := e.m.optsFor("1.1.0"); !o.Now || !o.NoTrial {
			t.Errorf("%s: the options went before the update was complete", name)
		}
	}
}

// A keeper older than the trial's time says no end and gives the new keeper
// ten minutes whatever the setting.
func TestWithAKeeperOlderThanTheTrialsTimeBothTrialsCountAsTenMinutes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.w.set("trial = \"1m\"")
	e.m.st.UpdatedAt = e.Clock.Now()
	e.health("1.0.0", "1.0.0", nil)
	want := "switching, done about " + e.Clock.Now().Add(20*time.Minute).Local().Format("15:04")
	if got := e.switchText(); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestInOffModeASwitchNobodyAskedForIsNotShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	e.w.set("nestbox = \"off\"")
	e.health("1.0.0", "1.1.0", nil)
	if got := e.switchText(); strings.Contains(got, "switching") {
		t.Errorf("%q", got)
	}
	e.m.st.Forced = "1.1.0"
	if got := e.switchText(); !strings.Contains(got, "switching") {
		t.Errorf("asked for: %q", got)
	}
}

// A check that fails starts no update: a later one by itself has the trial
// and waits for idle.
func TestTheOptionsOfAFailedCheckDoNotReachALaterUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	asked := coredecl.UpdateArgs{Now: true, NoTrial: true}
	e.m.asked = &asked
	e.m.checkDone(checkOut{Version: "1.1.0"}, errors.New("the download broke off"), false)
	if o := e.m.optsFor("1.1.0"); o.Now || o.NoTrial {
		t.Fatalf("after the failed check: %+v", o)
	}
	if e.m.st.Forced != "1.1.0" {
		t.Fatalf("the version asked for is %q", e.m.st.Forced)
	}
}

func TestNoTrialIsWrittenAsAnyZeroTime(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"0", "0s", "0m"} {
		if got, err := settings.ParseText(keyTrial, v); err != nil || got != `"0"` {
			t.Errorf("%s: %s, %v", v, got, err)
		}
	}
	for _, v := range []string{"59s", "-1m"} {
		if _, err := settings.ParseText(keyTrial, v); err == nil {
			t.Errorf("%s is taken", v)
		}
	}
}

func TestTheWordsOfANewVersionAreReadFromItsVersionAsJSON(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	exe := filepath.Join(t.TempDir(), "nestbox")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$1 $2\" = \"version --json\" ] && echo '{\"version\": \"1.2.0\", \"words\": [\"status\", \"notes\"]}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if words, err := readWords(t.Context(), e.Clock, exe); err != nil || strings.Join(words, " ") != "status notes" {
		t.Errorf("%v %v", words, err)
	}
}
