package nestbox

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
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

func TestTheTrialsTimeIsGivenToTheKeeperWithEachTrial(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.checkNow()
	if up := e.handed(); len(up) != 1 || up[0].Trial == nil || up[0].Trial.Seconds != 120 {
		t.Fatalf("handed over %+v", up)
	}
	for text, seconds := range map[string]int{"10m": 600, "0": 0} {
		o := newEnv(t, setup{update: "trial = \"" + text + "\"\n"})
		o.site.Publish("1.1.0", script("1.1.0"))
		o.checkNow()
		up := o.handed()
		if len(up) != 1 || seconds == 0 && up[0].Trial != nil || seconds > 0 && (up[0].Trial == nil || up[0].Trial.Seconds != seconds) {
			t.Errorf("with %s: handed over %+v", text, up)
		}
	}
	n := newEnv(t, setup{})
	n.site.Publish("1.1.0", script("1.1.0"))
	n.updateNow()
	if up := n.handed(); len(up) != 1 || up[0].Trial != nil {
		t.Fatalf("asked for: %+v", up)
	}
}

func TestAnUpdateAskedForReachesOneThatAlreadyWaits(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{journal: atServices()})
	e.site.Publish("1.1.0", script("1.1.0"))
	e.busy(true, "a")
	e.wantProceeds("while a folder is at work", 0)
	e.updateNow()
	e.wantProceeds("asked for at once", 1)
}

// switchText is how nestbox's updates stand, as nestbox version says it below the version,
// without the check.
func (e *env) switchText() string {
	lines := e.shownAs()
	if try := e.m.Versions().LastTry; try != "" && slices.Contains(lines, try) {
		return lines[0] + "; " + try
	}
	return lines[0]
}

// lastSwitch is the line of nestbox version about the last switch, "" for none.
func (e *env) lastSwitch() string {
	for _, l := range e.shownAs() {
		if strings.HasPrefix(l, "last switch: ") || strings.HasPrefix(l, "last update: ") {
			return l
		}
	}
	return ""
}

// shownAs are the lines below the version.
func (e *env) shownAs() []string { // without that updates are off, as they are in most of these tests
	b, err := json.Marshal(api.VersionForm{Version: e.m.c.Version(), Nestbox: e.m.Versions()})
	var out bytes.Buffer
	if err == nil {
		err = textfmt.Version(b, textfmt.New(&out, textfmt.Plain, 0), time.Local)
	}
	if err != nil {
		e.T.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n")[1:] {
		lines = append(lines, strings.Replace(reLastCheck.ReplaceAllString(strings.TrimSpace(l), ""), "; updates off", "", 1))
	}
	return lines
}

var reLastCheck = regexp.MustCompile(`; (last check|no check has succeeded since) [-0-9]+ [0-9:]+`)

// With bin/nestbox at the new version, a service that still runs the one
// before is named by nestbox version, its JSON and the status.
func TestAServiceStillOnTheEarlierVersionIsNamedUntilItRunsTheNewOne(t *testing.T) {
	t.Parallel()
	e := updated(t, setup{})
	e.binAt("1.1.0")
	e.busy(true, "a", core.EntryFolder)
	e.health("1.1.0", "1.1.0")
	if got := e.shownAs(); !slices.Contains(got, "The service of a still runs 1.0.0.") || !slices.Contains(got, "The service of entry still runs 1.0.0.") {
		t.Errorf("shown as %q", got)
	}
	if u := e.nestboxUpdate(); !slices.Equal(u["other_version_in"].([]string), []string{"a", core.EntryFolder}) {
		t.Errorf("fields %v", u)
	}
	if v := e.w.c.Status().Folders["a"]["other_nestbox_version"].Value; v != "1.0.0" {
		t.Errorf("a's field %v", v)
	}
	e.busy(false, "a", core.EntryFolder)
	if got := strings.Join(e.shownAs(), " "); strings.Contains(got, "still runs") {
		t.Errorf("once they run it: %q", got)
	}
	if u := e.nestboxUpdate(); len(u["other_version_in"].([]string)) != 0 {
		t.Errorf("fields %v", u)
	}
	if v := e.w.c.Status().Folders["a"]["other_nestbox_version"].Value; v != "" {
		t.Errorf("a's field %v", v)
	}
}

// The options of nestbox update hold until every service runs the new version,
// one that is ending for it or has not started yet included.
func TestWhatWasAskedForStandsUntilEveryServiceRunsTheNewVersion(t *testing.T) {
	t.Parallel()
	inUpdate := func() *env {
		e := updated(t, setup{})
		e.binAt("1.1.0")
		e.m.st.Forced, e.m.st.AtOnce = "1.1.0", true
		return e
	}

	e := inUpdate()
	e.Keeper.Lingers = true
	e.busy(true, "a") // a change: the services are asked to restart
	e.health("1.1.0", "1.1.0")
	if specs, _, _ := e.Keeper.State(); specs[ipc.Folder("a")].SpecID == e.Keeper.Services()[0].SpecID {
		t.Fatal("the keeper does not hold a's new spec")
	}
	if !e.m.st.AtOnce {
		t.Error("the options are gone while a service on the earlier version ends")
	}
	e.Keeper.EndStopped()
	e.Settle()
	if e.m.st.AtOnce {
		t.Error("the options stay with every service on the new version")
	}

	e = inUpdate()
	e.w.missing["a"] = "not read yet"
	waiting := e.Keeper.Services()[0]
	waiting.State, waiting.PID = ipc.StateBackoff, 0
	e.Keeper.Report(waiting)
	e.health("1.1.0", "1.1.0")
	if !e.m.st.AtOnce {
		t.Error("the options are gone while a service is to start on the earlier version")
	}
	clear(e.w.missing)
	e.w.c.Services().InvalidateSpecs()
	e.Settle()
	if e.m.st.AtOnce || e.runs("a") != "1.1.0" {
		t.Errorf("a runs %q, at once: %v", e.runs("a"), e.m.st.AtOnce)
	}
}

// The last check found the version that runs by now: the update list no longer
// says that it was placed.
func TestAfterASwitchTheUpdateListSaysUpToDate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ running, found, state, want, code string }{
		{"1.1.0", "1.1.0", items.Verified, "up to date", api.OutcomeUpToDate},
		{"1.1.0", "", "", "up to date", api.OutcomeUpToDate}, // recorded by the nestbox before this one
		{"1.1.0", "1.2.0", items.Verified, "new version 1.2.0", api.OutcomeNewVersion},
		{"1.1.0", "1.2.0", items.Bad, "1.2.0 did not run here", api.OutcomeBad},
		{"1.3.0", "1.2.0", items.Bad, "up to date", api.OutcomeUpToDate}, // a newer one was installed since
		{"dev", "1.2.0", items.Verified, "new version 1.2.0", api.OutcomeNewVersion},
	} {
		e := newEnv(t, setup{version: c.running})
		e.m.st.LastCheck, e.m.st.Outcome, e.m.st.Found = e.Clock.Now(), api.OutcomeNewVersion, c.found
		e.m.setVersion("9.9.9", items.Bad, "warden", "") // an older finding, withdrawn since
		if c.found != "" {
			e.m.setVersion(c.found, c.state, "", "aa")
		}
		if got := e.switchText(); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
		if u := e.nestboxUpdate(); u["last_outcome"] != c.code || c.code == api.OutcomeUpToDate && u["last_found"] != "" {
			t.Errorf("%+v: as JSON %v, about %q", c, u["last_outcome"], u["last_found"])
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

// What a keeper of the version before the data was converted had noted is still told, and
// is no switch of this version's.
func TestARollbackThatAnEarlierKeeperNotedIsTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "1.1.0", Detail: "warden 1.1.0 -> 1.0.0: ended"})
	e.Restart()
	if ev := e.rolledBackEvents(); len(ev) != 1 || ev[0]["version"] != "1.1.0" || e.m.st.LastSwitch != nil {
		t.Errorf("events %v, the last switch %+v", ev, e.m.st.LastSwitch)
	}
	if v := e.m.vers["1.1.0"]; v == nil || v.State != items.Bad {
		t.Errorf("record %+v", v)
	}
}

func TestWhatUpdateRunAskedForEndsOnceItIsComplete(t *testing.T) {
	t.Parallel()
	n := newEnv(t, setup{version: "1.1.0"})
	n.binAt("1.1.0")
	n.m.st.Forced, n.m.st.AtOnce = "1.1.0", true
	n.health("1.1.0", "1.1.0")
	if n.m.st.AtOnce || n.m.st.Forced != "" {
		t.Fatalf("once complete: %+v", n.m.st)
	}
}

// What the release check finds, or that it finds nothing, makes no difference
// to an update that already waits.
func TestARequestReachesAWaitingUpdateWhateverTheCheckFinds(t *testing.T) {
	t.Parallel()
	for name, site := range map[string]func(e *env){
		"no release":        func(e *env) {},
		"an older release":  func(e *env) { e.site.Publish("1.0.0", script("1.0.0")) },
		"a check under way": func(e *env) { e.post(asked.OpUpdate, struct{}{}) },
	} {
		e := updated(t, setup{journal: atServices()})
		site(e)
		e.busy(true, "a")
		e.updateNow()
		e.wantProceeds(name, 1)
		if !e.m.askedFor("1.1.0") {
			t.Errorf("%s: forgotten before the update was complete", name)
		}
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

func TestTheVersionThatTheLinkNamesIsReliedOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0"})
	e.binAt("1.0.0")
	if got := e.m.relied(); !slices.Equal(got, []string{"1.1.0", "1.0.0"}) {
		t.Errorf("relied on: %v", got)
	}
}
