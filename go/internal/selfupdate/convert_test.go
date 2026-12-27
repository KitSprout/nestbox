package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switching"
	"nestbox/internal/sysinfo"
)

// target is a stand-in executable of version v that answers version --json
// and extensions check <folder> --json: it does not run an extension of the
// interface 1.
func target(v string, words ...string) []byte {
	w, _ := json.Marshal(append([]string{"status"}, words...))
	return []byte(`#!/bin/sh
case "$1 $2" in
"version --json") echo '{"version":"` + v + `","words":` + string(w) + `}' ;;
"extensions check")
	[ "$4" = --json ] || exit 9
	if grep -q '"interface": *1,' "$3/extension.json"; then
		echo '{"schema":1,"name":"x","version":"9","ok":false,"problems":["interface 1 is not served by this version"],"warnings":[],"skipped":[]}'
		exit 1
	fi
	echo '{"schema":1,"name":"x","version":"9","ok":true,"problems":[],"warnings":["w"],"skipped":[]}' ;;
*) exit 9 ;;
esac
`)
}

// runTarget runs a stand-in on the real clock: the system may refuse the start
// of a file just written for a moment, which no test's clock lets pass.
func runTarget(ctx context.Context, _ clock.Clock, exe string) (exeSays, error) {
	return readExe(ctx, clock.Real(), exe)
}

// convertEnv is a host of 1.0.0 whose site has 1.1.0, which every host
// below it converts to.
func convertEnv(t *testing.T, s setup, i releases.Info, also ...releases.Info) *env {
	t.Helper()
	s.before = func(site *fakerelease.NestboxSite) {
		site.PublishInfo(i, target(i.Version))
		for _, x := range also {
			site.PublishInfo(x, target(x.Version))
		}
	}
	if s.update == "" {
		s.update = "nestbox = \"off\"\n"
	}
	if s.version == "" {
		s.version = "1.0.0"
	}
	if s.plugin == nil {
		s.plugin = func(l layout.Layout) string { return l.NestboxPlugin(s.version) }
	}
	e := newEnv(t, s)
	e.m.readExe = runTarget
	e.health(s.version, s.version, nil)
	return e
}

// oldKeeperEnv is a host whose warden is of 0.4.1 while its keeper is still
// of 0.4.0, which knows no switch; its site has 0.5.0, which it converts to.
func oldKeeperEnv(t *testing.T, also ...releases.Info) *env {
	t.Helper()
	e := convertEnv(t, setup{version: "0.4.1"}, info("0.5.0", "0.5.0", "0.4.1"), also...)
	e.binAt("0.4.0")
	e.health("0.4.0", "0.4.1", nil)
	return e
}

func toOne() releases.Info { return info("1.1.0", "1.1.0", "1.0.0") }

// progress asks where the update stands, as the command does first.
func (e *env) progress() Progress {
	e.T.Helper()
	var p Progress
	e.Decode(e.Call(coretest.Terminal(), true, OpUpdateFollow, FollowArgs{After: -1}), &p)
	return p
}

func (e *env) cancel() bool {
	e.T.Helper()
	var r CancelReply
	e.Decode(e.Call(coretest.Terminal(), true, OpUpdateCancel, struct{}{}), &r)
	return r.Cancelled
}

func (e *env) journal() *switching.Journal {
	e.T.Helper()
	j, err := switching.Read(e.Layout.SwitchJournal())
	if err != nil {
		e.T.Fatal(err)
	}
	return j
}

// standing is what the database keeps of an update asked for.
func (e *env) standing() string {
	return strings.TrimSpace(e.m.st.Forced + " " + fmt.Sprint(e.m.st.Opts.Now) + " " + e.m.st.ForcedBy)
}

const nothingStands = "false"

func (e *env) busy(folder string, b bool) {
	e.w.c.Publish(facts.SetBusy(facts.BusySessions, folder, b))
	e.Settle()
}

// installExtension puts an extension of the interface n from a folder of its
// author's.
func (e *env) installExtension(name, version string, n int) string {
	e.T.Helper()
	dir := e.T.TempDir()
	m := fmt.Sprintf(`{"name":"%s","version":"%s","interface": %d,"description":"x"}`, name, version, n)
	if err := os.WriteFile(filepath.Join(dir, "extension.json"), []byte(m), 0o600); err != nil {
		e.T.Fatal(err)
	}
	r := extension.Record{V: 1, Version: version, Source: extension.Source{Kind: extension.FromFolder, Address: dir}}
	if err := extension.Save(e.Layout, name, r); err != nil {
		e.T.Fatal(err)
	}
	return dir
}

// fetched makes an installed extension one of a version fetched from a
// repository.
func (e *env) fetched(name, version string, n int) {
	e.T.Helper()
	dir := e.installExtension(name, version, n)
	at := e.Layout.ExtensionVersion(name, version)
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.Rename(dir, at)); err != nil {
		e.T.Fatal(err)
	}
	r := extension.Record{V: 1, Version: version, Source: extension.Source{Kind: extension.FromGit, Address: "https://git.example/" + name}}
	if err := extension.Save(e.Layout, name, r); err != nil {
		e.T.Fatal(err)
	}
}

func TestUpdateRunHandsAConversionToTheKeeper(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, info("1.9.0", "1.9.0", "1.4.0"), info("1.4.0", "1.4.0", "1.0.0"))
	e.fetched("notes", "1.2.0", 1)
	e.fetched("jobs", "2.0.0", 2)
	e.updateRun(coredecl.UpdateArgs{})

	p := e.progress()
	line := "notes 1.2.0 rests until it is updated: interface 1 is not served by this version. " +
		"Then run 'nestbox extensions update notes'; nestbox updates it after the switch where a version is out."
	want := []string{line, "nestbox updates to 1.9.0 now and goes on without this command. Run 'nestbox version' to see which version runs."}
	if p.State != runEnded || p.Outcome != outcomeStarted || p.To != "1.9.0" || !slices.Equal(p.Lines, want) || len(p.Interrupts) != 0 {
		t.Errorf("progress %+v", p)
	}
	j := e.journal()
	if j == nil {
		t.Fatal("no journal")
	}
	at := e.Clock.Now()
	if j.ID != switching.NewID(at, "1.9.0") || j.Caller != switching.CallerUpdate || j.Kind != switching.KindConversion || j.From != "1.0.0" ||
		j.To != "1.9.0" || !slices.Equal(j.ByWay, []string{"1.4.0"}) || j.Stage != switching.StageBackup || j.OnFailure != switching.OnFailureReturn ||
		j.Set != switching.SetName(at, "1.0.0") || j.Driver != nil || j.Result != nil || !j.Since[switching.StageBackup].Equal(at.Truncate(time.Second)) {
		t.Errorf("journal %+v", j)
	}
	if j.AskedBy == nil || *j.AskedBy != (switching.AskedBy{Type: switching.AskedTerminal}) {
		t.Errorf("asked by %+v", j.AskedBy)
	}
	if len(j.Extensions) != 1 || j.Extensions[0].Name != "notes" || j.Extensions[0].Version != "1.2.0" ||
		!slices.Equal(j.Extensions[0].Problems, []string{"interface 1 is not served by this version"}) {
		t.Errorf("extensions %+v", j.Extensions)
	}
	if sent := e.upgrades(ipc.TypeSwitch); len(sent) != 1 || sent[0].Journal != e.Layout.SwitchJournal() {
		t.Errorf("sent %+v", sent)
	}
	for _, v := range []string{"1.9.0", "1.4.0"} {
		if _, err := os.Stat(e.Layout.NestboxExe(v)); err != nil {
			t.Errorf("%s is not placed: %v", v, err)
		}
	}
	if s := e.standing(); s != nothingStands {
		t.Errorf("%q still stands: it would begin again on the data put back", s)
	}
	if len(e.tried()) != 0 || len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Error("another way was taken too")
	}
}

func TestAnExtensionNamedAsACommandOfTheTargetRests(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.site.PublishInfo(toOne(), target("1.1.0", "jobs"))
	e.installExtension("jobs", "2.0.0", 2)
	e.updateRun(coredecl.UpdateArgs{})
	if j := e.journal(); j == nil || len(j.Extensions) != 1 || !slices.Equal(j.Extensions[0].Problems, []string{"nestbox has a command of this name"}) {
		t.Fatalf("journal %+v", j)
	}
	if e.open("extension_name_clash") != 0 {
		t.Error("the clash was told as one that stops the update")
	}
}

// What makes an extension run again depends on where it came from: an update
// of it, a change in its author's folder, or another name. The journal has the
// same for each.
func TestEachRestingExtensionIsToldWithWhatHelpsIt(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.site.PublishInfo(toOne(), target("1.1.0", "jobs", "runs"))
	e.fetched("notes", "1.2.0", 1)
	mine := e.installExtension("mine", "0.3.0", 1)
	home := filepath.Join(e.Layout.Home, "ext", "homely")
	if err := errors.Join(os.MkdirAll(filepath.Dir(home), 0o700), os.Rename(e.installExtension("homely", "0.4.0", 1), home),
		extension.Save(e.Layout, "homely", extension.Record{V: 1, Version: "0.4.0", Source: extension.Source{Kind: extension.FromFolder, Address: home}})); err != nil {
		t.Fatal(err)
	}
	e.fetched("jobs", "2.0.0", 2)
	e.installExtension("runs", "2.1.0", 1) // both: a change in the folder leaves the name
	e.updateRun(coredecl.UpdateArgs{})

	const old, taken = "interface 1 is not served by this version", "nestbox has a command of this name"
	renamed := func(x, name string) string {
		return x + " rests: nestbox 1.1.0 has a command of this name. Run 'nestbox extensions remove " + name + "', then add it again with --as <another name>."
	}
	want := []string{
		"homely 0.4.0 rests until it is changed: " + old + ". It runs in place from ~/ext/homely; change it there.",
		renamed("jobs 2.0.0", "jobs"),
		"mine 0.3.0 rests until it is changed: " + old + ". It runs in place from " + mine + "; change it there.",
		"notes 1.2.0 rests until it is updated: " + old + ". Then run 'nestbox extensions update notes'; nestbox updates it after the switch where a version is out.",
		renamed("runs 2.1.0", "runs"),
	}
	p := e.progress()
	if len(p.Lines) != len(want)+1 || !slices.Equal(p.Lines[:len(want)], want) {
		t.Errorf("told\n%s\nwant\n%s", strings.Join(p.Lines, "\n"), strings.Join(want, "\n"))
	}
	rests := []switching.Extension{{Name: "homely", Version: "0.4.0", Problems: []string{old}}, {Name: "jobs", Version: "2.0.0", Problems: []string{taken}},
		{Name: "mine", Version: "0.3.0", Problems: []string{old}}, {Name: "notes", Version: "1.2.0", Problems: []string{old}},
		{Name: "runs", Version: "2.1.0", Problems: []string{old, taken}}}
	if j := e.journal(); j == nil || !reflect.DeepEqual(j.Extensions, rests) {
		t.Errorf("the journal has %+v", j)
	}
	if !reflect.DeepEqual(p.Extensions, rests) {
		t.Errorf("the answer has %+v", p.Extensions)
	}
}

func TestTheFoldersAtWorkAreNamedBeforeTheFirstServiceStops(t *testing.T) {
	t.Parallel()
	named := "Working now and interrupted by the update: a, c."
	busyEnv := func(i releases.Info) *env {
		e := convertEnv(t, setup{folders: []string{"a", "b", "c"}}, i)
		e.busy("a", true)
		e.busy("c", true)
		return e
	}

	e := busyEnv(toOne())
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); len(p.Lines) != 2 || p.Lines[0] != named || !slices.Equal(p.Interrupts, []string{"a", "c"}) || p.Outcome != outcomeStarted {
		t.Errorf("handed on: %+v", p)
	}

	i := toOne()
	i.ClaudeMinimum = "2.1.400"
	e = busyEnv(i)
	e.updateRun(coredecl.UpdateArgs{})
	want := []string{"Updating Claude Code first: nestbox 1.1.0 needs 2.1.400 or newer."}
	if p := e.progress(); !slices.Equal(p.Lines, want) || p.Begun || p.State != runGoing || e.w.wanted == nil || e.journal() != nil {
		t.Fatalf("Claude Code is looked for: %+v", p)
	}
	e.w.wanted.Begin() // it is there, and the first service is about to be switched
	want = append(want, named)
	if p := e.progress(); !slices.Equal(p.Lines, want) || !p.Begun || !slices.Equal(p.Interrupts, []string{"a", "c"}) {
		t.Fatalf("Claude Code is switched to: %+v", p)
	}
	e.w.haveClaude("2.1.401")
	e.Settle()
	if p := e.progress(); len(p.Lines) != 3 || p.Outcome != outcomeStarted || e.journal() == nil {
		t.Errorf("then the switch: %+v", p)
	}

	e = oldKeeperEnv(t)
	e.busy("a", true)
	e.updateRun(coredecl.UpdateArgs{})
	want = []string{"Working now and interrupted by the update: a.", "Bringing the keeper to 0.4.1 first; all services restart."}
	if p := e.progress(); !slices.Equal(p.Lines, want) || !p.Begun || e.journal() != nil {
		t.Errorf("the keeper first: %+v", p)
	}
	if up := e.upgrades(ipc.TypeUpgradeKeeper); len(up) != 1 || up[0].Version != "0.4.1" || trialOf(up[0]) != "0s" {
		t.Errorf("upgrade_keeper %+v", up)
	}
}

func TestAClaudeCodeThatCannotBeHadEndsTheUpdate(t *testing.T) {
	t.Parallel()
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
	e := convertEnv(t, setup{}, i)
	e.updateRun(coredecl.UpdateArgs{})
	if e.w.wanted == nil || e.w.wanted.Minimum != "2.1.400" {
		t.Fatalf("wanted %+v", e.w.wanted)
	}
	e.w.wanted.Done("the newest on the channel stable is 2.1.350")
	e.Settle()
	p := e.progress()
	if p.Outcome != outcomeFailed || p.Code != "claude_minimum" || p.Error != "nestbox 1.1.0 needs Claude Code 2.1.400 or newer: the newest on the channel stable is 2.1.350." {
		t.Errorf("progress %+v", p)
	}
	if e.journal() != nil || e.standing() != nothingStands || e.waits() != "1.1.0" {
		t.Errorf("journal %+v, standing %q, waits %q", e.journal(), e.standing(), e.waits())
	}
}

func TestTheUpdateWaitsForWhatItWouldCutShortAndSaysForWhat(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	block := func(source string, on bool) { e.w.c.Publish(facts.SetRestartBlock(source, on)); e.Settle() }
	e.health("1.0.0", "0.9.0", nil) // this version is on trial as the warden
	block("login", true)
	block("backup", true)
	e.updateRun(coredecl.UpdateArgs{})
	var want []string
	look := func(line string) {
		t.Helper()
		want = append(want, line)
		if p := e.progress(); !slices.Equal(p.Lines, want) || p.Begun || e.journal() != nil {
			t.Fatalf("%+v, want %q", p, want)
		}
	}
	look("Waiting for the login renewal to end.")
	block("login", false)
	look("Waiting for the backup to end.")
	block("backup", false)
	look("Waiting for the update to 1.0.0 on trial to end.")
	e.health("1.0.0", "1.0.0", nil)
	if p := e.progress(); p.Outcome != outcomeStarted || e.journal() == nil {
		t.Errorf("%+v", p)
	}
}

func TestAnUpdateWithoutEnoughDiskIsRefusedWithBothFigures(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	put := func(path string, size int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const mb = 1 << 20
	put(filepath.Join(e.Layout.Confirmed(), "x"), 10*mb)               // twice in the set and beside it
	put(filepath.Join(e.Layout.Extension("notes"), "report.json"), mb) // so too
	put(filepath.Join(e.Layout.ExtensionData("notes"), "own"), 50*mb)  // not copied
	put(filepath.Join(e.Layout.ExtensionVersion("notes", "1"), "code"), 50*mb)
	put(e.Layout.ClaudeExe("2.1.300"), 30*mb) // once: it stays beside a later one
	e.w.haveClaude("2.1.300")

	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 40 * mb})
	e.updateRun(coredecl.UpdateArgs{})
	p := e.progress()
	if p.Outcome != outcomeFailed || p.Code != switching.CodeNoSpace ||
		!regexp.MustCompile(`^nestbox 1\.1\.0 needs 5[2-4]\.\d MB free to update, and 40\.0 MB are free\.$`).MatchString(p.Error) {
		t.Errorf("progress %+v", p)
	}
	if n := e.site.Hits("1.1.0", fakerelease.Named("1.1.0")); n != 0 || e.journal() != nil || e.standing() != nothingStands {
		t.Errorf("fetched %d times, journal %+v, standing %q", n, e.journal(), e.standing())
	}

	// It gets full while the update waits: looked at once more at the end.
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1 << 39})
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 1 * mb})
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if p := e.progress(); p.Code != switching.CodeNoSpace || e.journal() != nil || len(e.upgrades(ipc.TypeSwitch)) != 0 {
		t.Errorf("full at the end: %+v", p)
	}
}

func TestAKeeperOfTheVersionBeforeIsBroughtUpFirstAndTheUpdateGoesOnByItself(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]bool{"a keeper that waits": false, "a keeper whose trial failed": true} {
		e := convertEnv(t, setup{version: "0.4.1"}, info("0.5.0", "0.5.0", "0.4.1"))
		e.binAt("0.4.0")
		if bad {
			e.m.setVersion("0.4.1", stateBad, "keeper", "")
		}
		e.health("0.4.0", "0.4.1", nil)
		e.busy("a", true)
		if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 0 {
			t.Fatalf("%s: asked for %d times before", name, n)
		}
		r := e.Call(core.Caller{Class: 1, PID: 4002, UID: os.Getuid(), Folder: "a", Session: "cse_1"}, false, coredecl.OpToolCall,
			coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate, Args: json.RawMessage(`{}`)})
		if !r.OK {
			t.Fatalf("%s: %+v", name, r.Error)
		}
		up := e.upgrades(ipc.TypeUpgradeKeeper)
		if len(up) != 1 || up[0].Retry != bad || trialOf(up[0]) != "0s" {
			t.Fatalf("%s: upgrade_keeper %+v", name, up)
		}

		// The warden is started again before the keeper was replaced: it asks
		// again, and nobody has to.
		e.Restart()
		e.m.readExe = runTarget
		if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 2 || e.journal() != nil {
			t.Fatalf("%s: after a restart asked %d times, %+v", name, n, e.progress())
		}
		if e.cancel() {
			t.Errorf("%s: cancelled though services were stopped", name)
		}

		// The new keeper runs, and with it a new warden.
		e.Keeper.Version, e.Keeper.KnownGood = "0.4.1", "0.4.1"
		e.Keeper.Trial = &ipc.KeeperTrial{Version: "0.4.1", Attempts: 1, Stable: true}
		e.Restart()
		j := e.journal()
		if j == nil || len(e.upgrades(ipc.TypeSwitch)) != 1 {
			t.Fatalf("%s: the update did not go on: %+v", name, e.progress())
		}
		if j.AskedBy == nil || *j.AskedBy != (switching.AskedBy{Type: switching.AskedSession, Folder: "a",
			Session: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "box/a/2"}) {
			t.Errorf("%s: asked by %+v", name, j.AskedBy)
		}
		if l, _ := os.Readlink(e.Layout.Bin()); l != e.Layout.NestboxExe("0.4.1") {
			t.Errorf("%s: bin/nestbox still names %s", name, l)
		}
		if s := e.standing(); s != nothingStands {
			t.Errorf("%s: %q still stands", name, s)
		}
	}
}

func TestAKeeperThatCannotBeBroughtUpEndsTheUpdate(t *testing.T) {
	t.Parallel()
	refused := oldKeeperEnv(t)
	refused.busy("a", true)
	refused.Keeper.Refuse = "no room"
	refused.updateRun(coredecl.UpdateArgs{})
	if p := refused.progress(); p.Outcome != outcomeFailed || p.Error != "The keeper could not be brought to 0.4.1: no room." || refused.standing() != nothingStands {
		t.Errorf("refused: %+v, standing %q", p, refused.standing())
	}

	fails := oldKeeperEnv(t)
	fails.busy("a", true)
	fails.updateRun(coredecl.UpdateArgs{})
	fails.rolledBack("0.4.1")
	if p := fails.progress(); p.Outcome != outcomeFailed || p.Code != switching.CodeStartFailed || fails.standing() != nothingStands {
		t.Errorf("rolled back: %+v, standing %q", p, fails.standing())
	}
	n := len(fails.upgrades(ipc.TypeUpgradeKeeper))
	fails.Restart()
	if m := len(fails.upgrades(ipc.TypeUpgradeKeeper)); m != n || fails.journal() != nil {
		t.Errorf("asked again by itself: %d times, then %d", n, m)
	}
}

func TestAnUpdateIsCancelledUntilTheFirstServiceStops(t *testing.T) {
	t.Parallel()
	waits := convertEnv(t, setup{}, toOne())
	waits.w.c.Publish(facts.SetRestartBlock("backup", true))
	waits.updateRun(coredecl.UpdateArgs{})
	if s := waits.standing(); !strings.HasPrefix(s, "1.1.0 false {") {
		t.Errorf("standing %q", s)
	}
	if !waits.cancel() || waits.standing() != nothingStands {
		t.Errorf("standing %q", waits.standing())
	}
	waits.w.c.Publish(facts.SetRestartBlock("backup", false))
	waits.Settle()
	waits.Restart()
	if p := waits.progress(); waits.journal() != nil || p.State == runGoing {
		t.Errorf("went on: %+v", p)
	}

	// While the target is fetched: what the worker brings counts for nothing.
	fetches := convertEnv(t, setup{}, toOne())
	fetches.m.readExe = func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
		req, _ := api.NewRequest(OpUpdateCancel, "", struct{}{})
		req.TTY = true
		fetches.W.Request(coretest.Terminal(), req, func(api.Response) {})
		return runTarget(ctx, clk, exe)
	}
	fetches.updateRun(coredecl.UpdateArgs{})
	if p := fetches.progress(); p.Outcome != outcomeCancelled || p.Code != switching.CodeCancelled || fetches.journal() != nil ||
		fetches.standing() != nothingStands || len(fetches.upgrades(ipc.TypeSwitch)) != 0 {
		t.Errorf("%+v, standing %q", p, fetches.standing())
	}
	if n := len(fetches.w.restarts); n != 0 {
		t.Errorf("%d services restarted", n)
	}

	later := oldKeeperEnv(t)
	later.updateRun(coredecl.UpdateArgs{})
	if later.cancel() || later.standing() == nothingStands || later.progress().State != runGoing {
		t.Errorf("cancelled after the keeper was asked: %+v", later.progress())
	}
	if (&env{Harness: later.Harness, m: later.m, w: later.w, site: later.site}).cancel() {
		t.Error("cancelled by a second command")
	}
}

func TestAnUpdateCancelledDuringItsCheckTakesNothing(t *testing.T) {
	t.Parallel()
	ask := func(e *env, op string) {
		req, err := api.NewRequest(op, "", struct{}{})
		if err != nil {
			t.Fatal(err)
		}
		req.TTY = true
		e.W.Request(coretest.Terminal(), req, func(api.Response) {})
	}
	for name, silent := range map[string]bool{"while it reads the site": false, "while it waits for the keeper": true} {
		e := newEnv(t, setup{silent: silent, update: "nestbox = \"off\"\n"})
		publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
		ask(e, coredecl.OpUpdateNw)
		ask(e, OpUpdateCancel) // handled before the check's result
		e.Settle()
		if silent {
			e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "1.0.0", KnownGoodWarden: "1.0.0"})
			e.Settle()
		}
		if p := e.progress(); p.Outcome != outcomeCancelled || e.m.vers["1.1.0"] != nil || e.m.st.Forced != "" || !e.m.st.LastCheck.IsZero() {
			t.Errorf("%s: %+v, %+v", name, p, e.m.st)
		}
		ask(e, coredecl.OpUpdateNw)
		e.Settle()
		if e.m.vers["1.1.0"] == nil || e.progress().State != runNone {
			t.Errorf("%s: the next update run takes nothing: %+v", name, e.progress())
		}
	}
}

func TestAKeepersRefusalOfTheSwitchIsWrittenAndShown(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.Keeper.Refuse, e.Keeper.RefuseCode = "its file is writable by others", switching.CodeFileRefused
	e.updateRun(coredecl.UpdateArgs{})
	p := e.progress()
	if p.Outcome != outcomeFailed || p.Code != switching.CodeFileRefused || p.Error != "nestbox 1.1.0 was not switched to: its file is writable by others." {
		t.Errorf("progress %+v", p)
	}
	j := e.journal()
	if j == nil || j.Result == nil || j.Result.Outcome != switching.OutcomeFailed || j.Result.Code != switching.CodeFileRefused ||
		j.Result.Detail != "its file is writable by others" || j.Result.Stage != switching.StageBackup {
		t.Fatalf("journal %+v", j)
	}
	if v := e.m.vers["1.1.0"]; v != nil && v.State == stateBad || e.waits() != "1.1.0" {
		t.Errorf("the version is %+v, waits %q", v, e.waits())
	}
}

func TestTheCommandLearnsWhichUpdateThereIsAndWhyACheckFailed(t *testing.T) {
	t.Parallel()
	none := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	if p := none.progress(); p.State != "" {
		t.Errorf("nothing asked for: %+v", p)
	}
	publish(none.site, info("1.1.0", "1.0.0", "1.0.0"))
	none.updateNow()
	if p := none.progress(); p.State != runNone || p.To != "" || p.Outcome != "" {
		t.Errorf("a rolling update: %+v", p)
	}

	away := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	away.offline()
	away.updateNow()
	if p := away.progress(); p.State != runEnded || p.Outcome != outcomeFailed || p.To != "" || !strings.HasPrefix(p.Error, "The check for a new nestbox failed: ") {
		t.Errorf("an unreachable site: %+v", p)
	}

	old := convertEnv(t, setup{}, info("1.9.0", "1.9.0", "1.5.0"))
	old.updateNow()
	if p := old.progress(); p.Outcome != outcomeFailed || p.Code != dataTooOld ||
		p.Error != "nestbox 1.9.0 does not convert the data of 1.0.0. Update to 1.5.0 first." || old.waits() != "1.9.0" {
		t.Errorf("no way: %+v, waits %q", p, old.waits())
	}
}

func TestAnUpdateThatCannotBeFetchedEndsWithTheReason(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.m.readExe = func(context.Context, clock.Clock, string) (exeSays, error) {
		return exeSays{}, errors.New("it does not start")
	}
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Outcome != outcomeFailed || p.Error != "nestbox 1.1.0 could not be fetched: it does not start." || e.standing() != nothingStands {
		t.Errorf("%+v", p)
	}
	e.m.readExe = runTarget
	e.site.SetAsset("1.1.0", fakerelease.Named("1.1.0"), []byte("other"))
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Code != releases.RefusedHashMismatch || p.Error != "nestbox 1.1.0 was refused (hash_mismatch)." || len(e.EventsOf("nestbox_update_refused")) != 1 {
		t.Errorf("%+v, %+v", p, e.EventsOf("nestbox_update_refused"))
	}
}

// The next warden hears of the failed trial only after the keeper's hello, at
// which it takes the update up again.
func TestAKeeperTrialThatFailedBeforeTheWardensStartEndsTheUpdateTakenUpAgain(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t, info("0.4.2", "0.4.0", "0.4.1"))
	e.updateRun(coredecl.UpdateArgs{})
	if !e.progress().Begun {
		t.Fatalf("%+v", e.progress())
	}
	n := len(e.upgrades(ipc.TypeUpgradeKeeper))
	e.Keeper.Records(ipc.Record{At: e.Clock.Now(), Kind: ipc.RecordRolledBack, Version: "0.4.1", Detail: "keeper 0.4.1 -> 0.4.0: no health"})
	e.Restart()
	if p := e.progress(); p.Outcome != outcomeFailed || p.Code != switching.CodeStartFailed || !strings.Contains(p.Error, "no health") {
		t.Errorf("%+v", p)
	}
	if m := len(e.upgrades(ipc.TypeUpgradeKeeper)); m != n || e.standing() != nothingStands || e.journal() != nil || len(e.tried()) != 0 {
		t.Errorf("asked %d times, then %d; standing %q, tried %v", n, m, e.standing(), e.tried())
	}
	e.Advance(time.Hour) // later checks are carried out again
	e.updateNow()
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != n+1 {
		t.Errorf("a new update run does nothing: %+v", e.progress())
	}
}

// follow asks for what comes after the state seen, without waiting for the
// answer here.
func (e *env) follow(after int) *[]Progress {
	e.T.Helper()
	req, err := api.NewRequest(OpUpdateFollow, "", FollowArgs{After: after})
	if err != nil {
		e.T.Fatal(err)
	}
	req.TTY = true
	got := &[]Progress{}
	e.W.Request(coretest.Terminal(), req, func(r api.Response) {
		var p Progress
		if err := r.DecodeData(&p); err != nil {
			e.T.Error(err)
		}
		*got = append(*got, p)
	})
	e.Settle()
	return got
}

func TestAFollowerIsAnsweredWhenThereIsSomethingNewOrAfterAWait(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.w.c.Publish(facts.SetRestartBlock("login", true))
	e.updateRun(coredecl.UpdateArgs{})
	seq := e.progress().Seq
	got := e.follow(seq)
	if len(*got) != 0 {
		t.Fatalf("answered with nothing new: %+v", *got)
	}
	e.Advance(followWait)
	if len(*got) != 1 || (*got)[0].Seq != seq {
		t.Fatalf("after the wait: %+v", *got)
	}
	got = e.follow(seq)
	e.w.c.Publish(facts.SetRestartBlock("login", false))
	e.Settle()
	if len(*got) != 1 || (*got)[0].Seq <= seq {
		t.Fatalf("something new: %+v", *got)
	}
	e.Advance(followWait)
	if len(*got) != 1 {
		t.Errorf("answered %d times", len(*got))
	}
}

func TestASecondUpdateRunJoinsTheOneUnderWay(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{})
	if !strings.Contains(string(r.Data), "nestbox is already being updated to 1.1.0.") {
		t.Errorf("%s", r.Data)
	}
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if n := len(e.upgrades(ipc.TypeSwitch)); n != 1 {
		t.Errorf("%d switches", n)
	}
}

func TestTheToolNamesTheFoldersAtWorkWhereAConversionIsKnownToWait(t *testing.T) {
	t.Parallel()
	ask := func(e *env) string {
		r := e.Tool("a", "cse_1", coredecl.ToolCheckUpdate, struct{}{})
		if !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		return string(r.Data)
	}
	e := convertEnv(t, setup{update: hourly}, toOne())
	e.busy("a", true)
	if got := ask(e); !strings.Contains(got, "Working now and interrupted by the update: a.") {
		t.Errorf("%s", got)
	}
	n := newEnv(t, setup{})
	n.busy("a", true)
	if got := ask(n); strings.Contains(got, "interrupted") {
		t.Errorf("with none known: %s", got)
	}
}

// The keeper ends the warden as soon as it has the switch, and the data that
// a failed switch puts back is as it was then: nothing in it may begin the
// update once more.
func TestNothingStandsInTheDatabaseWhenTheSwitchIsSent(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	e.Keeper.Silent = true
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if len(e.upgrades(ipc.TypeSwitch)) != 1 || e.journal() == nil || e.progress().State != runGoing {
		t.Fatalf("%+v", e.progress())
	}
	if s := e.standing(); s != nothingStands {
		t.Errorf("%q stands", s)
	}
	if e.cancel() {
		t.Error("cancelled after the switch was sent")
	}
}

func TestAnotherSwitchUnderWayIsNotOverwritten(t *testing.T) {
	t.Parallel()
	runs, gone := &switching.Driver{PID: 812, Run: "a"}, &switching.Driver{PID: 813, Run: "a"}
	const undriven = ", and nothing drives it: run 'nestbox install' to settle it"
	for name, c := range map[string]struct {
		stage  string
		driver *switching.Driver
		want   string // how the refusal ends; "" where the update goes on
	}{
		"converting":                     {switching.StageConvert, runs, "(convert)."},
		"converting, its driver gone":    {switching.StageConvert, gone, "(convert)" + undriven + "."},
		"handed on":                      {switching.StageBackup, nil, "(backup)" + undriven + "."},
		"at its check":                   {switching.StageCheck, runs, "(check)."},
		"fetching":                       {switching.StageFetch, runs, "(fetch)."},
		"at its check, its driver gone":  {switching.StageCheck, gone, ""},
		"at its check, without a driver": {switching.StageCheck, nil, ""},
		"fetching, its driver gone":      {switching.StageFetch, gone, ""},
	} {
		e := convertEnv(t, setup{}, toOne())
		procs := coretest.NewFakeProc()
		procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
		e.m.procs = procs
		other := &switching.Journal{ID: "sw-other", Caller: switching.CallerInstall, Kind: switching.KindConversion, From: "1.0.0", To: "1.5.0",
			Stage: c.stage, Driver: c.driver}
		if err := switching.Write(e.Layout.SwitchJournal(), other); err != nil {
			t.Fatal(err)
		}
		e.updateRun(coredecl.UpdateArgs{})
		p, j, sent := e.progress(), e.journal(), len(e.upgrades(ipc.TypeSwitch))
		if c.want == "" {
			if p.Outcome != outcomeStarted || j.ID == "sw-other" || j.To != "1.1.0" || j.Stage != switching.StageBackup || j.Driver != nil || sent != 1 {
				t.Errorf("%s: %+v, journal %+v", name, p, j)
			}
			continue
		}
		if p.Code != switching.CodeSwitchRunning || p.Error != "Another switch, to nestbox 1.5.0, is under way "+c.want || p.Begun {
			t.Errorf("%s: %+v", name, p)
		}
		if j.ID != "sw-other" || j.Result != nil || sent != 0 {
			t.Errorf("%s: journal %+v", name, j)
		}
	}
}

// lateBackup is a host on which a backup begins while the free disk is looked
// at the last time.
type lateBackup struct {
	sysinfo.Sysinfo
	looks int
	begin func()
}

func (l *lateBackup) Disk(path string) (sysinfo.Disk, error) {
	if l.looks++; l.looks == 2 {
		l.begin()
	}
	return l.Sysinfo.Disk(path)
}

func TestABackupThatBeginsAtTheLastMomentIsWaitedFor(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	e.m.sys = &lateBackup{Sysinfo: e.disk, begin: func() { e.w.c.Publish(facts.SetRestartBlock("backup", true)) }}
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); !slices.Equal(p.Lines, []string{"Waiting for the backup to end."}) || p.Begun || e.journal() != nil {
		t.Fatalf("%+v", p)
	}
	e.w.c.Publish(facts.SetRestartBlock("backup", false))
	e.Settle()
	if e.progress().Outcome != outcomeStarted {
		t.Errorf("%+v", e.progress())
	}
}

func TestTheSweepLeavesTheVersionsOfASwitchWithoutAResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	place := func() {
		for _, v := range []string{"1.4.0", "1.9.0", "1.5.0"} {
			if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A program that another test starts at this moment holds a copy of the
	// lock's file until it runs, and nothing is swept then.
	left := func() (out []string) {
		for range 20 {
			e.w.c.Notify(core.NotifySweep, nil)
			e.Settle()
			out = nil
			for _, v := range []string{"1.4.0", "1.5.0", "1.9.0"} {
				if _, err := os.Stat(e.Layout.NestboxDir(v)); err == nil {
					out = append(out, v)
				}
			}
			if len(out) < 3 {
				break
			}
			_ = clock.Sleep(t.Context(), clock.Real(), time.Millisecond)
		}
		return out
	}
	j := &switching.Journal{ID: "sw", Caller: switching.CallerInstall, Kind: switching.KindConversion, From: "1.0.0", To: "1.9.0", ByWay: []string{"1.4.0"}, Stage: switching.StageBackup}
	if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	place()
	if got := left(); !slices.Equal(got, []string{"1.4.0", "1.9.0"}) {
		t.Errorf("under way: %v", got)
	}
	j.End(switching.OutcomeFailed, "", "", e.Clock.Now())
	if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) != 0 {
		t.Errorf("ended: %v", got)
	}
	place()
	e.m.st.Forced = "1.9.0" // an update that a warden started again is to go on with
	if got := left(); !slices.Equal(got, []string{"1.9.0"}) {
		t.Errorf("asked for: %v", got)
	}
	e.m.st.Forced = ""
	place()
	e.m.run = &run{w: &conversion{}, p: Progress{State: runGoing}} // its versions are being placed
	if got := left(); len(got) != 3 {
		t.Errorf("being prepared: %v", got)
	}
}

// A keeper's own unfinished update goes on, in either mode, when the update
// run finds that a conversion waits.
func TestInOffModeUpdateRunFinishesThisVersionsUpdateOnTheWayToAConversion(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t)
	if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 0 {
		t.Fatalf("asked %d times in off mode", n)
	}
	e.updateNow()
	if up := e.upgrades(ipc.TypeUpgradeKeeper); len(up) != 1 || up[0].Version != "0.4.1" {
		t.Errorf("upgrade_keeper %+v", up)
	}
}
