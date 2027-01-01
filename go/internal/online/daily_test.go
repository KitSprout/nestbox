package online

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the daylight-saving tests need the zone rules on every host

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// switcher stands in for the folder list: it owns the enabled fact, so a
// test can disable and enable a folder, and the Claude Code version fact.
type switcher struct {
	c       core.Core
	enabled map[string]bool
	// reread has the settings files read at a start, as the program does.
	reread bool
}

func (s *switcher) Name() string       { return "switcher" }
func (s *switcher) Declare(*decl.Decl) {}
func (s *switcher) Start(c core.Core) error {
	s.c = c
	if s.reread {
		if _, err := c.SettingsFiles().Reload(); err != nil {
			return err
		}
	}
	for f, en := range s.enabled {
		c.Publish(facts.SetEnabled(f, en))
	}
	return nil
}

func (s *switcher) set(f string, en bool) {
	s.c.Publish(facts.SetEnabled(f, en))
}

// dayFixture is a warden over the online module whose days run in loc. The
// fake clock starts at 09:00 UTC on 1 December 2026.
type dayFixture struct {
	*fixture
	sw *switcher
}

// newDay starts the fixture with the entry and folder a enabled; disabled
// lists folders that start disabled.
func newDay(t *testing.T, loc *time.Location, disabled ...string) *dayFixture {
	t.Helper()
	return newDayOn(t, coretest.Options{}, loc, disabled...)
}

// newDayOn is newDay on a harness with the options o.
func newDayOn(t *testing.T, o coretest.Options, loc *time.Location, disabled ...string) *dayFixture {
	t.Helper()
	w := &world{}
	n := &netState{}
	m := New(noProcesses(), WithProbe(n.probe), WithLocation(loc))
	sw := &switcher{enabled: map[string]bool{core.EntryFolder: true, "a": !slices.Contains(disabled, "a")}}
	h := coretest.New(t, o, w, sw, m)
	w.idle(core.EntryFolder, "a")
	h.Settle()
	return &dayFixture{fixture: &fixture{t: t, h: h, w: w, net: n, m: m}, sw: sw}
}

// plus14 is a zone whose midnight is one hour after the fake clock starts:
// the fixture begins at 23:00 on 1 December.
var plus14 = time.FixedZone("plus14", 14*3600)

func (f *dayFixture) history(args HistoryArgs) HistoryReply {
	f.t.Helper()
	r := f.h.Call(coretest.Terminal(), false, OpHistory, args)
	if !r.OK {
		f.t.Fatalf("history: %+v", r.Error)
	}
	var out HistoryReply
	f.h.Decode(r, &out)
	return out
}

// row finds one folder's row of a day.
func (f *dayFixture) row(folder, day string) (DayRow, bool) {
	for _, d := range f.history(HistoryArgs{Folder: folder, Limit: ptr(500)}).Days {
		if d.Day == day {
			return d, true
		}
	}
	return DayRow{}, false
}

func ptr(n int) *int { return &n }

func (f *dayFixture) mustRow(folder, day string) DayRow {
	f.t.Helper()
	r, ok := f.row(folder, day)
	if !ok {
		f.t.Fatalf("no row of %s for %s: %+v", folder, day, f.history(HistoryArgs{Limit: ptr(500)}).Days)
	}
	return r
}

func near(t *testing.T, what string, got int64, want, slack time.Duration) {
	t.Helper()
	if d := time.Duration(got)*time.Second - want; d < -slack || d > slack {
		t.Fatalf("%s: %ds, want %s within %s", what, got, want, slack)
	}
}

func TestARestartOnRequestAndALaterCrashAreBothCountedWithTheTimeNotOnline(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(5))
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}); !r.OK {
		t.Fatalf("restart %+v", r.Error)
	}
	f.h.Settle()
	f.online("a") // up again within a minute
	f.h.Advance(minutes(5))
	f.h.Keeper.Exit("a", 1)
	f.net.down = true
	f.h.Settle()
	f.h.Advance(minutes(7)) // the network is out, shorter than unreachableStopAfter: the service stays not online
	f.net.down = false
	f.connect("a")
	f.h.Advance(minutes(2))
	f.wantState("a", StateOnline, "")

	row := f.mustRow("a", "2026-12-01")
	if row.Restarts != 2 || row.UnplannedRestarts != 1 {
		t.Fatalf("restarts %d, unplanned %d; want 2 and 1", row.Restarts, row.UnplannedRestarts)
	}
	near(t, "offline", row.OfflineSeconds, 8*time.Minute, 2*time.Minute)
	if row.UnobservedSeconds != 0 {
		t.Fatalf("unobserved %d", row.UnobservedSeconds)
	}
	rep := f.history(HistoryArgs{})
	if rep.Schema != 1 || rep.Host == "" || !rep.Recording.On || rep.Recording.Retention != "2160h" || rep.Truncated {
		t.Fatalf("reply header %+v", rep)
	}
}

// Claude Code refuses a folder for some minutes after a planned restart that
// changed the way it starts: the runs that end meanwhile are no fault of the
// service. One that ends by itself later is.
func TestTheRunsClaudeCodeRefusesAfterAPlannedRestartAreNotUnplanned(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(5))
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}); !r.OK {
		t.Fatalf("restart %+v", r.Error)
	}
	f.h.Settle()
	for range 3 {
		f.h.Keeper.Output("a", alreadyServed, "")
		f.h.Advance(signalInterval)
		f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
		f.h.Settle()
	}
	f.online("a")
	if row := f.mustRow("a", "2026-12-01"); row.Restarts != 4 || row.UnplannedRestarts != 0 {
		t.Fatalf("restarts %d, unplanned %d; want 4 and 0", row.Restarts, row.UnplannedRestarts)
	}
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	f.online("a")
	if row := f.mustRow("a", "2026-12-01"); row.Restarts != 5 || row.UnplannedRestarts != 1 {
		t.Fatalf("after a crash: restarts %d, unplanned %d; want 5 and 1", row.Restarts, row.UnplannedRestarts)
	}
}

// A long network loss: the time held counts as offline; the trial starts
// that end without the network (exit 69) are no restart and each starts the
// service once; the start once the network is back is one planned restart.
func TestAHoldForALongNetworkLossCountsAsOfflineWithOnePlannedRestart(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.net.down = true
	f.reconnecting("a", "")
	runs := map[int]bool{}
	for i := 0; i < 25; i++ {
		f.h.Advance(time.Minute)
		if p := f.service("a"); p.State == ipc.StateRunning && i > 9 {
			runs[p.PID] = true
			f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
			f.h.Settle()
			if p := f.service("a"); p.State != ipc.StateHeld {
				t.Fatalf("not held after a trial: %+v", p)
			}
		}
	}
	if len(runs) < 2 {
		t.Fatalf("%d trial runs, want at least two", len(runs))
	}
	f.net.down = false
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	f.online("a")

	row := f.mustRow("a", "2026-12-01")
	if row.Restarts != 1 || row.UnplannedRestarts != 0 {
		t.Fatalf("restarts %d, unplanned %d; want 1 and 0", row.Restarts, row.UnplannedRestarts)
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartNetworkRecovered {
		t.Fatalf("last restart %+v", lr)
	}
	near(t, "offline", row.OfflineSeconds, 26*time.Minute, 2*time.Minute)
}

func TestAServiceThatStartsCountsAsNotOnlineUntilItRegisters(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.h.Advance(4 * time.Minute) // never registers: starting, then down
	f.online("a")
	row := f.mustRow("a", "2026-12-01")
	near(t, "offline", row.OfflineSeconds, 4*time.Minute, time.Minute)
	if row.Restarts != 0 {
		t.Fatalf("the first start is not a restart: %+v", row)
	}
}

func TestTheDayChangesAtLocalMidnightAndAnOutageIsSplitBetweenTheDays(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14) // 23:00 on 1 December, local
	f.online("a")
	f.h.Advance(minutes(55)) // 23:56
	f.h.Keeper.Exit("a", 1)
	f.net.down = true
	f.h.Settle()
	f.h.Advance(minutes(7)) // 00:03 on the 2nd, still not online (shorter than unreachableStopAfter)
	f.net.down = false
	f.connect("a")
	f.h.Advance(minutes(2))
	f.wantState("a", StateOnline, "")

	first, second := f.mustRow("a", "2026-12-01"), f.mustRow("a", "2026-12-02")
	if first.Restarts != 1 || second.Restarts != 0 {
		t.Fatalf("the restart belongs to the day it happened: %+v %+v", first, second)
	}
	near(t, "offline of the first day", first.OfflineSeconds, 4*time.Minute, time.Minute)
	near(t, "offline of the second day", second.OfflineSeconds, 3*time.Minute, time.Minute)
	days := f.history(HistoryArgs{Folder: "a"}).Days
	if len(days) != 2 || days[0].Day != "2026-12-02" || days[1].Day != "2026-12-01" {
		t.Fatalf("newest first: %+v", days)
	}
}

func TestAFolderWithNothingWrongHasARowForEveryDayItWasEnabled(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14)
	f.online("a")
	f.h.Advance(61 * time.Minute)
	for _, day := range []string{"2026-12-01", "2026-12-02"} {
		if r := f.mustRow("a", day); r.Restarts != 0 || r.OfflineSeconds > 60 {
			t.Fatalf("%s: %+v", day, r)
		}
	}
}

func TestADisabledFolderCountsNoTimeAndAFolderDisabledAllDayHasNoRow(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14, "a")
	f.h.Advance(61 * time.Minute)
	if days := f.history(HistoryArgs{Folder: "a"}).Days; len(days) != 0 {
		t.Fatalf("a folder disabled all day has rows: %+v", days)
	}
	f.sw.set("a", true)
	f.h.Settle()
	f.online("a")
	f.h.Advance(minutes(10))
	f.sw.set("a", false)
	f.h.Settle()
	f.h.Advance(30 * time.Minute) // disabled time is not offline time
	row := f.mustRow("a", "2026-12-02")
	if row.OfflineSeconds > 90 {
		t.Fatalf("disabled time counted: %+v", row)
	}
}

func TestTimeTheWardenWasDownIsUnobservedAndNotOffline(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(10))
	f.h.W.Close()
	f.h.Clock.Advance(3 * time.Hour)
	f.h.Restart()
	f.h.Settle()
	row := f.mustRow("a", "2026-12-01")
	near(t, "unobserved", row.UnobservedSeconds, 3*time.Hour, 2*time.Minute)
	if row.OfflineSeconds > int64(2*time.Minute/time.Second) {
		t.Fatalf("the down time was counted as offline: %+v", row)
	}
}

func TestTheTimeTheHostSleptIsUnobserved(t *testing.T) {
	t.Parallel()
	f := newDayOn(t, coretest.Options{HostClock: true}, time.UTC)
	f.online("a")
	f.h.Advance(minutes(10))
	f.h.Clock.Sleep(2 * time.Hour)
	f.h.Advance(minutes(10))
	row := f.mustRow("a", "2026-12-01")
	near(t, "unobserved", row.UnobservedSeconds, 2*time.Hour, 2*time.Minute)
}

func TestTheClaudeCodeVersionsOfTheDayAreListed(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.350"))
	f.h.Settle()
	f.h.Advance(minutes(10))
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.351"))
	f.h.Settle()
	f.h.Advance(minutes(10))
	row := f.mustRow("a", "2026-12-01")
	if !slices.Equal(row.Versions, []string{"2.1.350", "2.1.351"}) {
		t.Fatalf("versions %v", row.Versions)
	}
}

func TestOnlyExitsAndOfflineRestartsAreUnplanned(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]bool{restartExited: true, restartOffline: true, restartRequested: false,
		restartNetworkRecovered: false, "version_switch": false, "start_options": false} {
		if got := unplannedRestart(reason); got != want {
			t.Errorf("%s: unplanned %v, want %v", reason, got, want)
		}
	}
}

func TestWithTheRecordSwitchedOffNoRowIsAddedOrChangedAndEarlierRowsAreStillQueried(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14)
	f.online("a")
	f.h.Advance(61 * time.Minute) // rows of 1 and 2 December
	before := f.history(HistoryArgs{Folder: "a"}).Days
	f.writeSettings("[folders]\nhistory = false\n")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	f.h.Clock.Advance(26 * time.Hour) // 3 December comes, and the host looks once
	f.h.Settle()
	after := f.history(HistoryArgs{Folder: "a"})
	if after.Recording.On {
		t.Fatal("the reply says the record is on")
	}
	if len(after.Days) != len(before) {
		t.Fatalf("rows %d before, %d after", len(before), len(after.Days))
	}
	if after.Days[0].Restarts != before[0].Restarts || after.Days[0].OfflineSeconds > before[0].OfflineSeconds+90 {
		t.Fatalf("a row changed while the record was off: %+v then %+v", before[0], after.Days[0])
	}
	if !after.Recording.On && after.Recording.Retention != "2160h" {
		t.Fatalf("recording %+v", after.Recording)
	}
}

// Nobody watched while the record was off, as folders states says too.
func TestTheTimeTheRecordWasOffIsUnobserved(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.writeSettings("[folders]\nhistory = false\n")
	f.h.Clock.Advance(3 * time.Hour)
	f.h.Settle()
	f.writeSettings("[folders]\nhistory = true\n")
	f.h.Advance(minutes(5))
	r := f.mustRow("a", "2026-12-01")
	near(t, "unobserved", r.UnobservedSeconds, 3*time.Hour, time.Minute)
	if r.OfflineSeconds > 60 {
		t.Fatalf("offline %d", r.OfflineSeconds)
	}
}

func TestTheSweepDeletesRowsOlderThanTheRetentionAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14)
	f.h.Advance(61 * time.Minute) // rows of 1 and 2 December
	f.writeSettings("[folders]\nhistory = false\nhistory_retention = \"48h\"\n")
	// The retention counts from a day's end: at the start of 4 December the
	// first day ended 36 hours ago, the second 12 hours ago.
	f.sweepAt(time.Date(2026, 12, 4, 0, 0, 0, 0, plus14))
	if _, ok := f.row("a", "2026-12-01"); !ok {
		t.Fatal("a row inside the retention was deleted")
	}
	f.sweepAt(time.Date(2026, 12, 4, 12, 0, 0, 0, plus14))
	if _, ok := f.row("a", "2026-12-01"); ok {
		t.Fatal("a row past the retention is still there")
	}
	if _, ok := f.row("a", "2026-12-02"); !ok {
		t.Fatal("a row inside the retention was deleted")
	}
}

func TestWithTheRetentionOffNothingIsDeleted(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.h.Advance(minutes(5))
	f.writeSettings("[folders]\nhistory_retention = \"off\"\n")
	f.sweepAt(f.h.Clock.Now().Add(100000 * time.Hour))
	if _, ok := f.row("a", "2026-12-01"); !ok {
		t.Fatal("rows were deleted with the retention off")
	}
}

func TestTheDefaultsAndBoundsOfTheRecordSettings(t *testing.T) {
	t.Parallel()
	if keyHistory.Default() != "true" || keyHistoryRetention.Default() != `"90d"` || !keyHistoryRetention.OffAllowed() {
		t.Fatalf("defaults %s %s off=%v", keyHistory.Default(), keyHistoryRetention.Default(), keyHistoryRetention.OffAllowed())
	}
	f := newDay(t, time.UTC)
	path := f.h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schema = 2\n[folders]\nhistory_retention = \"1h\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.w.c.SettingsFiles().Reload(); err == nil || !strings.Contains(err.Error(), "at least 24h") {
		t.Fatalf("a retention under 24 hours was taken: %v", err)
	}
}

// seedRows writes n daily rows of folder a, one per day ending at the
// clock's day, oldest first.
func (f *dayFixture) seedRows(n int) {
	f.t.Helper()
	err := f.w.c.Tx(func(tx *store.Tx) error {
		for i := 0; i < n; i++ {
			day := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i)
			if _, err := tx.Exec(`INSERT INTO online_daily (folder, day, day_start, day_end, restarts) VALUES (?, ?, ?, ?, ?)`,
				"seed", day.Format("2006-01-02"), day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli(), i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestAToolCallGetsFiftyRowsByDefaultAndACommandGetsEveryRow(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.seedRows(60)
	rep := f.history(HistoryArgs{Folder: "seed"})
	if len(rep.Days) != 60 || rep.Truncated || rep.Total != 60 || rep.Days[0].Restarts != 59 {
		t.Fatalf("a command call: rows %d truncated %v total %d first %+v", len(rep.Days), rep.Truncated, rep.Total, rep.Days[0])
	}
	var text string
	f.h.Decode(f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"folder": "seed"}), &text)
	if n := strings.Count(text, "seed"); n != coredecl.ListRows || !strings.Contains(text, "... 10 more (limit takes up to 500)") {
		t.Fatalf("a tool call: %d rows\n%s", n, text)
	}
	if strings.Contains(text, "limit 0") {
		t.Fatalf("a tool is not told to give a limit of 0:\n%s", text)
	}

	if rep := f.history(HistoryArgs{Folder: "seed", Limit: ptr(5)}); len(rep.Days) != 5 || !rep.Truncated || rep.Total != 60 {
		t.Fatalf("limit 5: %d rows, truncated %v, total %d", len(rep.Days), rep.Truncated, rep.Total)
	}
	if rep := f.history(HistoryArgs{Folder: "seed", Limit: ptr(60)}); len(rep.Days) != 60 || rep.Truncated {
		t.Fatalf("limit 60: %d rows, truncated %v", len(rep.Days), rep.Truncated)
	}
}

func TestALimitOutsideOneToFiveHundredIsRefusedForATool(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	for _, n := range []int{0, -1, coredecl.ListMaxRows + 1} {
		r := f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"limit": n})
		if r.OK || r.Error.Code != api.CodeBadArgs {
			t.Fatalf("limit %d: %+v", n, r)
		}
	}
	if r := f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"limit": 1}); !r.OK {
		t.Fatalf("limit 1: %+v", r.Error)
	}
}

func TestTheCommandTakesLimitZeroAsNoCap(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.seedRows(60)
	rep := f.history(HistoryArgs{Folder: "seed", Limit: ptr(0)})
	if len(rep.Days) != 60 || rep.Truncated {
		t.Fatalf("limit 0: %d rows, truncated %v", len(rep.Days), rep.Truncated)
	}
}

func TestTheQueryFiltersByFolderAndByTheRangeOfDays(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.seedRows(60) // 1 June to 29 July 2026
	rep := f.history(HistoryArgs{Folder: "seed", Since: "2026-06-10", Until: "2026-06-12"})
	var days []string
	for _, d := range rep.Days {
		days = append(days, d.Day)
	}
	if !slices.Equal(days, []string{"2026-06-12", "2026-06-11", "2026-06-10"}) {
		t.Fatalf("days %v", days)
	}
	if rep := f.history(HistoryArgs{Folder: "nobody"}); len(rep.Days) != 0 || rep.Total != 0 {
		t.Fatalf("an unknown folder: %+v", rep)
	}
	if rep := f.history(HistoryArgs{Folder: "a", Since: "2026-12-01"}); len(rep.Days) != 1 {
		t.Fatalf("a's rows since the first: %+v", rep.Days)
	}
	if r := f.h.Call(coretest.Terminal(), false, OpHistory, HistoryArgs{Since: "yesterday-ish"}); r.OK || r.Error.Code != api.CodeBadArgs {
		t.Fatalf("a bad time: %+v", r)
	}
}

func TestTheCommandDeclaresTheDaysAsAListCutAtFiftyAndTheCommandGetsEveryRow(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(2))
	var cmd decl.Command
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range d.Commands() {
		if c.Name == "folders history" {
			cmd = c
		}
	}
	if cmd.List == nil || cmd.Kind != decl.CommandQuery || cmd.Op != OpHistory || cmd.List.Rows != "days" || cmd.List.Limit != 50 {
		t.Fatalf("command %+v", cmd)
	}
	if !cmd.List.LimitArg {
		t.Fatal("the command sends its cut to the warden")
	}
	for _, fl := range cmd.Flags {
		if fl.Name == "limit" {
			t.Fatal("the shared layer takes --limit")
		}
	}
	r := f.h.Call(coretest.Terminal(), false, OpHistory, HistoryArgs{Folder: "a"})
	// The same result as JSON keeps the fields the tool gives.
	var m map[string]any
	if json.Unmarshal(r.Data, &m) != nil || m["days"] == nil || m["total"] == nil || m["truncated"] == nil {
		t.Fatalf("json %s", r.Data)
	}
}

func TestTheRecordIsDeclaredWithItsKeysTableToolAndCommand(t *testing.T) {
	t.Parallel()
	d := decl.New(Name)
	New().Declare(d)
	var keys []string
	for _, k := range d.Keys() {
		keys = append(keys, k.Name())
	}
	for _, want := range []string{"folders.history", "folders.history_retention"} {
		if !slices.Contains(keys, want) {
			t.Errorf("key %s is not declared", want)
		}
	}
	if !slices.Contains(d.Tables(), "online_daily") {
		t.Errorf("tables %v", d.Tables())
	}
	var tool decl.Tool
	for _, x := range d.Tools() {
		if x.Name == "folders_history" {
			tool = x
		}
	}
	if tool.Op != OpHistory || tool.Confirm != decl.NoConfirm || !strings.Contains(string(tool.Schema), `"folder"`) {
		t.Fatalf("tool %+v", tool)
	}
	if errs := decl.Check(core.Decls(New())...); len(errs) > 0 {
		t.Fatalf("declarations: %v", errs)
	}
}

func TestDaysEndAtLocalMidnightAcrossTheSpringForwardAndFallBack(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		from, to time.Time
		days     []string
		lengths  []time.Duration
	}{
		{"spring forward (23-hour day)", time.Date(2027, 3, 13, 12, 0, 0, 0, ny), time.Date(2027, 3, 15, 12, 0, 0, 0, ny),
			[]string{"2027-03-13", "2027-03-14", "2027-03-15"}, []time.Duration{24 * time.Hour, 23 * time.Hour, 24 * time.Hour}},
		{"fall back (25-hour day)", time.Date(2027, 11, 6, 12, 0, 0, 0, ny), time.Date(2027, 11, 8, 12, 0, 0, 0, ny),
			[]string{"2027-11-06", "2027-11-07", "2027-11-08"}, []time.Duration{24 * time.Hour, 25 * time.Hour, 24 * time.Hour}},
	} {
		spans := daySpans(c.from, c.to, ny)
		if len(spans) != len(c.days) {
			t.Fatalf("%s: %d spans", c.name, len(spans))
		}
		for i, s := range spans {
			if s.Day != c.days[i] {
				t.Errorf("%s: day %d is %s, want %s", c.name, i, s.Day, c.days[i])
			}
			if s.End.Sub(s.Start) != c.lengths[i] {
				t.Errorf("%s: day %s lasts %s, want %s", c.name, s.Day, s.End.Sub(s.Start), c.lengths[i])
			}
			if i > 0 && !s.Start.Equal(spans[i-1].End) {
				t.Errorf("%s: day %s starts %s, the one before ends %s", c.name, s.Day, s.Start, spans[i-1].End)
			}
		}
	}
}

func TestADayThatLosesAnHourToTheClockChangeEndsAtTheNextLocalMidnight(t *testing.T) {
	t.Parallel()
	ny, _ := time.LoadLocation("America/New_York")
	s := daySpans(time.Date(2027, 3, 14, 6, 0, 0, 0, ny), time.Date(2027, 3, 14, 7, 0, 0, 0, ny), ny)[0]
	if got := s.End.Sub(s.Start); got != 23*time.Hour {
		t.Fatalf("the day of the change lasts %s", got)
	}
	if next := nextMidnight(time.Date(2027, 3, 14, 6, 0, 0, 0, ny), ny); !next.Equal(time.Date(2027, 3, 15, 0, 0, 0, 0, ny)) {
		t.Fatalf("the next midnight is %s", next)
	}
}

func TestAnOutageAcrossTheSpringForwardNightIsCountedByTheClockNotTheDate(t *testing.T) {
	t.Parallel()
	// An outage from 22:00 on the 7th to 06:00 on the 8th (local) lasts 7
	// hours, 2 in the first day and 5 in the second.
	ny, _ := time.LoadLocation("America/New_York")
	from, to := time.Date(2026, 3, 7, 22, 0, 0, 0, ny), time.Date(2026, 3, 8, 6, 0, 0, 0, ny)
	f := newDay(t, ny)
	f.tx(func(tx *store.Tx) error {
		for _, d := range daySpans(from, to, ny) {
			if err := putDay(tx, "x", d.Start, ny, dayTime{}); err != nil {
				return err
			}
		}
		return writeStates(tx, "x", []stateChange{{from.Add(-time.Hour), stateKept{State: StateOnline}},
			{from, stateKept{StateDown, reasonUnreachable}}, {to, stateKept{State: StateOnline}}})
	})
	f.want("x", "2026-03-07", 2*time.Hour, 0)
	f.want("x", "2026-03-08", 5*time.Hour, 0)
}

func TestTheRolloverTimerFiresAtTheNextLocalMidnightOfTheZone(t *testing.T) {
	t.Parallel()
	f := newDay(t, plus14)
	f.h.Advance(59 * time.Minute) // 23:59 local
	if _, ok := f.row("a", "2026-12-02"); ok {
		t.Fatal("a row of the new day before midnight")
	}
	f.h.Advance(2 * time.Minute) // 00:01 local
	if r, ok := f.row("a", "2026-12-02"); !ok || r.Restarts != 0 {
		t.Fatalf("no row of the new day at its start: %+v", r)
	}
}

// writeSettings writes host.toml and has the warden read it.
func (f *dayFixture) writeSettings(text string) {
	f.t.Helper()
	writeHostSettings(f.t, f.h, f.w.c, "schema = 2\n"+text)
}

// sweepAt sends the log sweep's notification as of a time.
func (f *dayFixture) sweepAt(at time.Time) {
	f.t.Helper()
	f.w.c.Notify(core.NotifySweep, core.Sweep{At: at})
	f.h.Settle()
}

// writeHostSettings writes host.toml and has the warden read it, as a
// confirmed change of the file does.
func writeHostSettings(t *testing.T, h *coretest.Harness, c core.Core, text string) {
	t.Helper()
	path := h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	c.Notify(core.NotifySettings, nil)
	h.Settle()
}

// A few zones move their clocks at local midnight: the first minute of the
// day does not exist, and the day starts at 01:00.
func TestDaysInAZoneWhoseClockJumpsAtMidnightStartAtTheirFirstInstant(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		zone       string
		before     time.Time // on the evening before the jump
		day, next  string
		nextStart  time.Time // first instant of the next day
		dayLength  time.Duration
		nextLength time.Duration
	}{
		{"America/Havana", time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC), "2026-03-07", "2026-03-08",
			time.Date(2026, 3, 8, 1, 0, 0, 0, time.FixedZone("", -4*3600)), 24 * time.Hour, 23 * time.Hour},
		{"America/Santiago", time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC), "2026-09-05", "2026-09-06",
			time.Date(2026, 9, 6, 1, 0, 0, 0, time.FixedZone("", -3*3600)), 24 * time.Hour, 23 * time.Hour},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		now := c.before.In(loc)
		now = time.Date(now.Year(), now.Month(), now.Day(), 23, 0, 1, 0, loc) // the last hour before the jump
		next := nextMidnight(now, loc)
		if !next.After(now) || !next.Equal(c.nextStart) {
			t.Errorf("%s: the next midnight after %s is %s, want %s", c.zone, now, next, c.nextStart)
		}
		if d := dayOf(now, loc); d.Day != c.day || !d.End.Equal(c.nextStart) {
			t.Errorf("%s: day %s ends %s", c.zone, d.Day, d.End)
		}
		after := dayOf(c.nextStart.Add(time.Hour), loc)
		if after.Day != c.next || !after.Start.Equal(c.nextStart) {
			t.Errorf("%s: the new day is %s starting %s, want %s starting %s", c.zone, after.Day, after.Start, c.next, c.nextStart)
		}
		from := now.Add(-time.Hour)
		to := c.nextStart.Add(2 * time.Hour)
		spans := daySpans(from, to, loc)
		if len(spans) != 2 {
			t.Fatalf("%s: %d spans across the jump", c.zone, len(spans))
		}
		if spans[0].Day != c.day || spans[1].Day != c.next || !spans[0].End.Equal(spans[1].Start) ||
			spans[0].End.Sub(spans[0].Start) != c.dayLength || spans[1].End.Sub(spans[1].Start) != c.nextLength {
			t.Errorf("%s: %+v", c.zone, spans)
		}
	}
}

func TestAVersionOfAServiceThatIsNotRunningIsNotListedForTheDay(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.350"))
	f.h.Settle()
	f.h.Advance(minutes(10))
	// The service stops; the version fact keeps its last value.
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, SpecID: f.service("a").SpecID})
	f.h.Settle()
	f.w.c.Publish(facts.SetClaudeVersion(ipc.Folder("a"), "2.1.351"))
	f.h.Settle()
	f.h.Advance(minutes(10))
	row := f.mustRow("a", "2026-12-01")
	if !slices.Equal(row.Versions, []string{"2.1.350"}) {
		t.Fatalf("versions %v: a version the service did not run is listed", row.Versions)
	}
}

func TestAClosedFolderIsNoLongerLookedAtEveryMinute(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.h.Advance(minutes(5))
	f.sw.enabled["a"] = false
	f.sw.set("a", false)
	f.h.Settle()
	f.sw.c.Publish(facts.RemoveFolder("a"))
	f.h.Settle()
	f.h.Advance(minutes(5))
	if _, there := f.m.day["a"]; there {
		t.Fatal("the closed folder still has a look in the warden's memory")
	}
}

func TestAToolAnswersTextAndOnlyItsLimitIsBounded(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.seedRows(3)
	var text string
	f.h.Decode(f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"folder": "seed"}), &text)
	if !strings.Contains(text, "DAY  FOLDER  RESTARTS") || !strings.Contains(text, "seed") {
		t.Errorf("text:\n%s", text)
	}
	var asked string
	f.h.Decode(f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"folder": "seed", "json": true}), &asked)
	if strings.HasPrefix(asked, "{") {
		t.Errorf("a tool never answers JSON: %s", asked)
	}
	for _, d := range f.h.W.Declarations() {
		for _, tl := range d.Tools() {
			if d.Module() == Name && strings.Contains(string(tl.Schema), `"json"`) {
				t.Errorf("tool %s has a json argument", tl.Name)
			}
		}
	}
	if r := f.h.Tool(core.EntryFolder, "c1", ToolHistory, map[string]any{"limit": coredecl.ListMaxRows + 1}); r.OK {
		t.Error("a tool's limit above the largest is refused")
	}
	if r := f.h.Call(coretest.Terminal(), false, OpHistory, HistoryArgs{Limit: ptr(coredecl.ListMaxRows + 1)}); !r.OK {
		t.Errorf("a command's limit above the largest is taken: %+v", r.Error)
	}
}

// A stop and start of the whole system service (an install over a running one, a
// reboot) ends each service with the warden away and starts it again after
// the new warden is up: one planned restart of the folder's service in the
// day's record, as the owner counts it. A service the keeper kept running
// while the warden alone restarted is no restart.
func TestAStopAndStartOfTheSystemServiceCountsAsOnePlannedRestart(t *testing.T) {
	t.Parallel()
	f := newDay(t, time.UTC)
	f.online("a")
	f.h.Advance(minutes(10))
	// The warden alone restarts; the service runs on.
	f.h.W.Close()
	f.h.Restart()
	f.h.Settle()
	if row := f.mustRow("a", "2026-12-01"); row.Restarts != 0 {
		t.Fatalf("a warden restart counted %d restarts", row.Restarts)
	}
	// The whole system service: the warden ends, then the service; the new keeper
	// starts it again under the new warden.
	f.h.W.Close()
	f.h.Keeper.Exit("a", 0)
	f.h.Restart()
	f.h.Settle()
	f.online("a")
	row := f.mustRow("a", "2026-12-01")
	if row.Restarts != 1 || row.UnplannedRestarts != 0 {
		t.Fatalf("restarts %d, unplanned %d; want one planned", row.Restarts, row.UnplannedRestarts)
	}
}

func TestAFolderAwayForWeeksOfSleepWarnsOfANewComputer(t *testing.T) {
	t.Parallel()
	f := newDayOn(t, coretest.Options{HostClock: true}, time.UTC)
	f.online("a")
	f.sw.set("a", false)
	f.h.Settle()
	f.h.Clock.Sleep(35 * 24 * time.Hour)
	if got := f.h.W.Impact("a", core.ImpactEnable); len(got) != 1 || !strings.Contains(got[0], "35d") {
		t.Fatalf("five weeks away: %v", got)
	}
}
