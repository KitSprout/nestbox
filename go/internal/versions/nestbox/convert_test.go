package nestbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/download"
	"nestbox/internal/extension"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/choice"
	"nestbox/internal/versions/items"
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

// readTarget and checkTarget answer for a stand-in without running it: only
// one test runs it, since the system looks at each new file at its first start.
func readTarget(_ context.Context, _ clock.Clock, exe string) (exeSays, error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return exeSays{}, err
	}
	m := regexp.MustCompile(`"version --json"\) echo '(.*)' ;;`).FindSubmatch(b)
	if m == nil {
		return exeSays{}, fmt.Errorf("%s is no stand-in", exe)
	}
	var says exeSays
	return says, json.Unmarshal(m[1], &says)
}

func checkTarget(_ context.Context, _ clock.Clock, _, dir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "extension.json"))
	if strings.Contains(string(b), `"interface": 1,`) {
		return []string{"interface 1 is not served by this version"}, err
	}
	return nil, err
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
	if s.plugin == "" {
		s.plugin = s.version
	}
	e := newEnv(t, s)
	e.m.readExe, e.m.checked = readTarget, checkTarget
	e.health(s.version, s.version, nil)
	return e
}

// needsClaude is a release that every host converts to and that starts
// services with Claude Code 2.1.400 or newer.
func needsClaude(version string) releases.Info {
	i := info(version, version, "1.0.0")
	i.ClaudeMinimum = "2.1.400"
	return i
}

// begunEnv is a host on which an update to 1.1.0 has begun to stop services:
// the first one is about to be switched to the Claude Code it needs.
func begunEnv(t *testing.T, also ...releases.Info) *env {
	t.Helper()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"), also...)
	e.updateRun(coredecl.UpdateArgs{})
	if e.w.wanted == nil {
		t.Fatalf("no Claude Code is wanted: %+v", e.progress())
	}
	e.w.wanted.Begin()
	e.Settle()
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

func (e *env) journal() *switchlog.Journal {
	e.T.Helper()
	j, err := switchlog.Read(e.Layout.SwitchJournal())
	if err != nil {
		e.T.Fatal(err)
	}
	return j
}

// standing is what the database keeps of an update asked for.
func (e *env) standing() string {
	s, by := e.m.st, ""
	if s.Standing {
		b, _ := json.Marshal(s.By)
		by = string(b)
	}
	return strings.TrimSpace(s.Forced + " " + fmt.Sprint(s.Opts.Now) + " " + by)
}

const nothingStands = "false"

// installExtension puts an extension of the interface n from a folder of its
// author's.
func (e *env) installExtension(name, version string, n int) string {
	e.T.Helper()
	dir := e.T.TempDir()
	m := fmt.Sprintf(`{"name":"%s","version":"%s","interface": %d,"description":"x"}`, name, version, n)
	if err := os.WriteFile(filepath.Join(dir, "extension.json"), []byte(m), 0o600); err != nil {
		e.T.Fatal(err)
	}
	r := extension.Record{Version: version, Source: extension.Source{Kind: extension.FromFolder, Address: dir}}
	if err := e.install(name, r); err != nil {
		e.T.Fatal(err)
	}
	return dir
}

// install writes the row of an extension, which the warden then reads.
func (e *env) install(name string, r extension.Record) error {
	err := coretest.SaveExtension(e.Layout, name, r)
	core.Extensions(e.m.c).Changed(name)
	return err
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
	r := extension.Record{Version: version, Source: extension.Source{Kind: extension.FromGit, Address: "https://git.example/" + name}}
	if err := e.install(name, r); err != nil {
		e.T.Fatal(err)
	}
}

// The stand-ins really run here, and nowhere else in these tests.
//
//gate:slow the system looks at each new file at its first start
func TestUpdateRunHandsAConversionToTheKeeper(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, info("1.9.0", "1.9.0", "1.4.0"), info("1.4.0", "1.4.0", "1.0.0"))
	// On the real clock: the system may refuse the start of
	// a file just written for a moment, which no test's clock lets pass.
	e.m.readExe = func(ctx context.Context, _ clock.Clock, exe string) (exeSays, error) {
		return readExe(ctx, clock.Real(), exe)
	}
	e.m.checked = func(ctx context.Context, _ clock.Clock, exe, dir string) ([]string, error) {
		return checkedBy(ctx, clock.Real(), exe, dir)
	}
	e.fetched("notes", "1.2.0", 1)
	e.fetched("jobs", "2.0.0", 2)
	e.updateRun(coredecl.UpdateArgs{})

	p := e.progress()
	line := "notes 1.2.0 rests until it is updated: interface 1 is not served by this version. " +
		"Then run 'nestbox extensions update notes'."
	want := []string{line, "nestbox updates to 1.9.0 now and goes on without this command. Run 'nestbox version' to see which version runs."}
	if p.State != runEnded || p.Outcome != outcomeStarted || p.To != "1.9.0" || !slices.Equal(p.Lines, want) || len(p.Interrupts) != 0 {
		t.Errorf("progress %+v", p)
	}
	j := e.journal()
	if j == nil {
		t.Fatal("no journal")
	}
	at := e.Clock.Now()
	if j.ID != switchlog.NewID(at, "1.9.0") || j.Caller != switchlog.CallerUpdate || j.Kind != switchlog.KindConversion || j.From != "1.0.0" ||
		j.To != "1.9.0" || !slices.Equal(j.ByWay, []string{"1.4.0"}) || j.Stage != switchlog.StageBackup || j.OnFailure != switchlog.OnFailureReturn ||
		j.Set != switchlog.NewSet(at, "1.0.0") || j.Driver != nil || j.Result != nil || !j.Since[switchlog.StageBackup].Equal(at.Truncate(time.Second)) {
		t.Errorf("journal %+v", j)
	}
	if j.AskedBy == nil || j.AskedBy.Type != switchlog.AskedByTerminal || j.AskedBy.Session != "" {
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
	if e.open("nestbox_update_waiting") != 1 { // for the conversion alone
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
		e.install("homely", extension.Record{Version: "0.4.0", Source: extension.Source{Kind: extension.FromFolder, Address: home}})); err != nil {
		t.Fatal(err)
	}
	e.fetched("jobs", "2.0.0", 2)
	e.installExtension("runs", "2.1.0", 1) // both: a change in the folder leaves the name
	e.fetched("known", "1.0.0", 2)         // only the target's own check names the clash
	check := e.m.checked
	e.m.checked = func(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error) {
		if dir == e.Layout.ExtensionVersion("known", "1.0.0") {
			return []string{"nestbox has a command of this name"}, nil
		}
		return check(ctx, clk, exe, dir)
	}
	e.updateRun(coredecl.UpdateArgs{})

	const old, taken = "interface 1 is not served by this version", "nestbox has a command of this name"
	renamed := func(x, name string) string {
		return x + " rests: nestbox 1.1.0 has a command of this name. Run 'nestbox extensions remove " + name + "', then add it again with --as <another name>."
	}
	want := []string{
		"homely 0.4.0 rests until it is changed: " + old + ". It runs in place from ~/ext/homely; change it there.",
		renamed("jobs 2.0.0", "jobs"),
		renamed("known 1.0.0", "known"),
		"mine 0.3.0 rests until it is changed: " + old + ". It runs in place from " + mine + "; change it there.",
		"notes 1.2.0 rests until it is updated: " + old + ". Then run 'nestbox extensions update notes'.",
		renamed("runs 2.1.0", "runs"),
	}
	p := e.progress()
	if len(p.Lines) != len(want)+1 || !slices.Equal(p.Lines[:len(want)], want) {
		t.Errorf("told\n%s\nwant\n%s", strings.Join(p.Lines, "\n"), strings.Join(want, "\n"))
	}
	rests := []switchlog.Extension{{Name: "homely", Version: "0.4.0", Problems: []string{old}}, {Name: "jobs", Version: "2.0.0", Problems: []string{taken}},
		{Name: "known", Version: "1.0.0", Problems: []string{taken}}, {Name: "mine", Version: "0.3.0", Problems: []string{old}}, {Name: "notes", Version: "1.2.0", Problems: []string{old}},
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
		e.busy(true, "a")
		e.busy(true, "c")
		return e
	}

	e := busyEnv(toOne())
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); len(p.Lines) != 2 || p.Lines[0] != named || !slices.Equal(p.Interrupts, []string{"a", "c"}) || p.Outcome != outcomeStarted {
		t.Errorf("handed on: %+v", p)
	}

	i := needsClaude("1.1.0")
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
}

func TestAClaudeCodeThatCannotBeHadEndsTheUpdate(t *testing.T) {
	t.Parallel()
	i := needsClaude("1.1.0")
	e := convertEnv(t, setup{}, i)
	e.updateRun(coredecl.UpdateArgs{})
	if e.w.wanted == nil || e.w.wanted.Minimum != "2.1.400" || e.w.wanted.By == nil || e.w.wanted.By.Type != switchlog.AskedByTerminal {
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
	e.w.c.Notify(core.NotifyUsageRead, true)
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
	look("Waiting for the backup to end.")
	block("backup", false)
	look("Waiting for the login renewal to end.")
	block("login", false)
	look("Waiting for the usage reading to end.")
	e.w.c.Notify(core.NotifyUsageRead, false)
	e.Settle()
	look("Waiting for the update on trial to end.")
	e.health("1.0.0", "1.0.0", nil)
	if p := e.progress(); p.Outcome != outcomeStarted || e.journal() == nil {
		t.Errorf("%+v", p)
	}
}

func TestAnUpdateWithoutEnoughDiskIsRefusedWithBothFigures(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	const mb = 1 << 20
	e.m.setSize = func(layout.Layout) (int64, error) { return 11 * mb, nil } // twice: the set, and the data beside it
	exe := e.Layout.ClaudeExe("2.1.300")                                     // once: it stays beside a later one
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, make([]byte, 30*mb), 0o600); err != nil {
		t.Fatal(err)
	}

	e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: 40 * mb})
	e.updateRun(coredecl.UpdateArgs{})
	p := e.progress()
	if p.Outcome != outcomeFailed || p.Code != switchlog.CodeNoSpace ||
		!regexp.MustCompile(`^nestbox 1\.1\.0 needs 52\.\d MB free to update, and 40\.0 MB are free\.$`).MatchString(p.Error) {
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
	if p := e.progress(); p.Code != switchlog.CodeNoSpace || e.journal() != nil || len(e.upgrades(ipc.TypeSwitch)) != 0 {
		t.Errorf("full at the end: %+v", p)
	}
}

// fullAt has every download find the disk full, with free left on it then.
func (e *env) fullAt(free uint64) {
	e.T.Helper()
	e.m.reach.Create = func(path string) (download.NewFile, error) {
		e.disk.SetDisk(sysinfo.Disk{Total: 1 << 40, Free: free})
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOSPC}
	}
	e.siteAt(e.site.URL)
}

func TestADiskThatGetsFullDuringTheDownloadIsToldAsThat(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		free uint64
		want string
	}{
		"with both figures": {1, `^nestbox 1\.1\.0 needs \d+\.\d K?B free to update, and 1\.0 B are free\.$`},
		"free again":        {1 << 39, `^nestbox 1\.1\.0 could not be fetched: .*no space left on device\.$`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := convertEnv(t, setup{}, toOne())
			e.fullAt(c.free)
			e.updateRun(coredecl.UpdateArgs{})
			if p := e.progress(); p.Outcome != outcomeFailed || p.Code != switchlog.CodeNoSpace || !regexp.MustCompile(c.want).MatchString(p.Error) {
				t.Errorf("progress %+v", p)
			}
			if e.journal() != nil || e.standing() != nothingStands || len(e.EventsOf("nestbox_update_refused")) != 0 {
				t.Errorf("journal %+v, standing %q", e.journal(), e.standing())
			}
		})
	}

	// An update with the services running says it in the log.
	e := newEnv(t, setup{update: "nestbox = \"off\"\n", before: func(s *fakerelease.NestboxSite) { s.Publish("1.1.0", script("1.1.0")) }})
	e.fullAt(1 << 39)
	e.updateRun(coredecl.UpdateArgs{})
	r := e.Logs.Find(items.Module, "nestbox.check", switchlog.CodeNoSpace, "")
	if len(r) != 1 || !strings.Contains(fmt.Sprintf("%+v", r[0]), "local") || e.nestboxUpdate()["last_outcome"] != coredecl.OutcomeCheckFailed {
		t.Errorf("logged %+v", e.Logs.Find(items.Module, "", "", ""))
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
		return readTarget(ctx, clk, exe)
	}
	fetches.updateRun(coredecl.UpdateArgs{})
	if p := fetches.progress(); p.Outcome != outcomeCancelled || p.Code != switchlog.CodeCancelled || fetches.journal() != nil ||
		fetches.standing() != nothingStands || len(fetches.upgrades(ipc.TypeSwitch)) != 0 {
		t.Errorf("%+v, standing %q", p, fetches.standing())
	}
	if n := len(fetches.w.restarts); n != 0 {
		t.Errorf("%d services restarted", n)
	}

	later := begunEnv(t)
	if later.cancel() || !strings.HasPrefix(later.standing(), "1.1.0 true {") || later.progress().State != runGoing {
		t.Errorf("cancelled once a service is switched: %+v", later.progress())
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
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Error: "its file is writable by others", Code: switchlog.CodeFileRefused}}
	e.updateRun(coredecl.UpdateArgs{})
	p := e.progress()
	if p.Outcome != outcomeFailed || p.Code != switchlog.CodeFileRefused || p.Error != "nestbox 1.1.0 was not switched to: its file is writable by others." {
		t.Errorf("progress %+v", p)
	}
	j := e.journal()
	if j == nil || j.Result == nil || j.Result.Outcome != switchlog.OutcomeFailed || j.Result.Code != switchlog.CodeFileRefused ||
		j.Result.Detail != "its file is writable by others" || j.Result.Stage != switchlog.StageBackup {
		t.Fatalf("journal %+v", j)
	}
	if v := e.m.vers["1.1.0"]; v != nil && v.State == items.Bad || e.waits() != "1.1.0" {
		t.Errorf("the version is %+v, waits %q", v, e.waits())
	}
}

// A switch that the keeper did not come to judging ends as refused, whatever
// kept it from that.
func TestASwitchThatDoesNotReachTheKeeperIsWrittenAsRefused(t *testing.T) {
	t.Parallel()
	for _, code := range []string{ipc.CodeUnknownMessage, ipc.CodeNoKeeper, ipc.CodeNotSent} {
		e := convertEnv(t, setup{}, toOne())
		e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Error: "no", Code: code}}
		e.updateRun(coredecl.UpdateArgs{})
		if p, j := e.progress(), e.journal(); p.Code != codeKeeperRefused || j == nil || j.Result == nil || j.Result.Code != codeKeeperRefused {
			t.Errorf("%s: progress %+v, journal %+v", code, p, j)
		}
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
	if p := old.progress(); p.Outcome != outcomeFailed || p.Code != choice.DataTooOld ||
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
	e.m.readExe = readTarget
	e.site.SetAsset("1.1.0", fakerelease.Named("1.1.0"), []byte("other"))
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Code != releases.RefusedHashMismatch || p.Error != "nestbox 1.1.0 was refused (hash_mismatch)." || len(e.EventsOf("nestbox_update_refused")) != 1 {
		t.Errorf("%+v, %+v", p, e.EventsOf("nestbox_update_refused"))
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
	e.busy(true, "a")
	if got := ask(e); !strings.Contains(got, "Working now and interrupted by the update: a.") {
		t.Errorf("%s", got)
	}
	n := newEnv(t, setup{})
	n.busy(true, "a")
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

// What still drives a switch, or did, decides: one that is past its check is not
// written over, and where nothing drives it the refusal says what settles it.
// One left at its check had changed nothing.
func TestAnotherSwitchUnderWayIsNotOverwritten(t *testing.T) {
	t.Parallel()
	self := switchlog.Self(proc.System())
	runs, gone := &self, &switchlog.Driver{PID: self.PID, Run: "another start"}
	const undriven = ", and nothing drives it: run 'nestbox install' to settle it"
	for name, c := range map[string]struct {
		stage  string
		driver *switchlog.Driver
		want   string // how the refusal ends; "" where the update goes on
	}{
		"converting":                     {switchlog.StageConvert, runs, "(convert)."},
		"converting, its driver gone":    {switchlog.StageConvert, gone, "(convert)" + undriven + "."},
		"handed on":                      {switchlog.StageBackup, nil, "(backup)" + undriven + "."},
		"at its check":                   {switchlog.StageCheck, runs, "(check)."},
		"fetching":                       {switchlog.StageFetch, runs, "(fetch)."},
		"at its check, its driver gone":  {switchlog.StageCheck, gone, ""},
		"at its check, without a driver": {switchlog.StageCheck, nil, ""},
		"fetching, its driver gone":      {switchlog.StageFetch, gone, ""},
	} {
		e := convertEnv(t, setup{}, toOne())
		coretest.PlantJournal(t, e.Layout, &switchlog.Journal{ID: "sw-other", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion,
			From: "1.0.0", To: "1.5.0", Stage: c.stage, Driver: c.driver})
		e.updateRun(coredecl.UpdateArgs{})
		p, j, sent := e.progress(), e.journal(), len(e.upgrades(ipc.TypeSwitch))
		if c.want == "" {
			if p.Outcome != outcomeStarted || j.ID == "sw-other" || j.To != "1.1.0" || j.Stage != switchlog.StageBackup || j.Driver != nil || sent != 1 {
				t.Errorf("%s: %+v, journal %+v", name, p, j)
			}
			continue
		}
		if p.Code != switchlog.CodeRunning || p.Error != "Another switch, to nestbox 1.5.0, is under way "+c.want || p.Begun {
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
	left := func(gone string) []string {
		e.sweep(gone)
		var out []string
		for _, v := range []string{"1.4.0", "1.5.0", "1.9.0"} {
			if _, err := os.Stat(e.Layout.NestboxDir(v)); err == nil {
				out = append(out, v)
			}
		}
		return out
	}
	j := &switchlog.Journal{ID: "sw", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.9.0", ByWay: []string{"1.4.0"}, Stage: switchlog.StageBackup}
	coretest.PlantJournal(t, e.Layout, j)
	place()
	if got := left("1.5.0"); !slices.Equal(got, []string{"1.4.0", "1.9.0"}) {
		t.Errorf("under way: %v", got)
	}
	j.End(switchlog.OutcomeFailed, "", "", e.Clock.Now())
	coretest.PlantJournal(t, e.Layout, j)
	if got := left("1.9.0"); len(got) != 0 {
		t.Errorf("ended: %v", got)
	}
	place()
	e.m.st.Forced = "1.9.0" // an update that a warden started again is to go on with
	if got := left("1.5.0"); !slices.Equal(got, []string{"1.9.0"}) {
		t.Errorf("asked for: %v", got)
	}
	e.m.st.Forced = ""
	place()
	e.m.run = &run{w: &choice.Conversion{}, p: Progress{State: runGoing}} // its versions are being placed
	if got := left(""); len(got) != 3 {
		t.Errorf("being prepared: %v", got)
	}
}

// The one who asked is kept over a restart of the warden too. A scheduled job,
// a program without a terminal, may stay with the update it may ask for.
func TestTheJournalNamesWhoAsked(t *testing.T) {
	t.Parallel()
	session := switchlog.Asker{Type: switchlog.AskedBySession, Folder: "a", Session: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "box/a/2"}
	check := func(what string, e *env, want switchlog.Asker) {
		t.Helper()
		j := e.journal()
		if j == nil || j.AskedBy == nil {
			t.Fatalf("%s: journal %+v, %+v", what, j, e.progress())
		}
		if a := *j.AskedBy; a.Type != want.Type || a.Folder != want.Folder || a.Session != want.Session || a.Address != want.Address {
			t.Errorf("%s: asked by %+v", what, a)
		}
	}

	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	if r := e.Tool("a", "cse_1", coredecl.ToolCheckUpdate, struct{}{}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	e.w.wanted.Begin()
	e.Settle()
	e.restarted()
	check("a session", e, session)

	job := func(op string, args any) api.Response { return e.Call(coretest.Terminal(), false, op, args) }
	e = convertEnv(t, setup{}, toOne())
	for op, args := range map[string]any{coredecl.OpUpdateNw: struct{}{}, OpUpdateFollow: FollowArgs{After: -1}, OpUpdateCancel: struct{}{}} {
		if r := job(op, args); r.OK || r.Error.Exit != api.ExitNotAllowed {
			t.Errorf("%s with actions.unattended off: %+v", op, r)
		}
	}
	e.AllowUnattended(e.w.c)
	e.job("backup", true)
	if r := job(coredecl.OpUpdateNw, struct{}{}); !r.OK {
		t.Fatalf("a scheduled job: %+v", r.Error)
	}
	var p Progress
	if r := job(OpUpdateFollow, FollowArgs{After: -1}); !r.OK || r.DecodeData(&p) != nil || p.State != runGoing {
		t.Fatalf("a scheduled job that stays: %+v, %+v", r.Error, p)
	}
	if r := job(OpUpdateCancel, struct{}{}); !r.OK || e.progress().Outcome != outcomeCancelled {
		t.Errorf("a scheduled job that is ended: %+v, %+v", r.Error, e.progress())
	}
	e.job("backup", false)
	job(coredecl.OpUpdateNw, struct{}{})
	check("a scheduled job", e, switchlog.Asker{Type: switchlog.AskedByProgram})
}

// A journal that cannot be read for the moment may be of a switch under way; one
// that says nothing readable is kept aside.
func TestAJournalThatCannotBeReadIsNotWrittenOver(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, toOne())
	coretest.PlantUnreadableJournal(t, e.Layout)
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Code != switchlog.CodeNotRecorded || p.Begun || !strings.HasPrefix(p.Error, "nestbox 1.1.0 was not switched to: the journal of the last switch of versions cannot be read for now: ") {
		t.Errorf("%+v", p)
	}
	path := e.Layout.SwitchJournal()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); p.Outcome != outcomeStarted || e.journal().To != "1.1.0" {
		t.Errorf("a damaged one: %+v", p)
	}
	if b, err := os.ReadFile(path + ".unreadable"); err != nil || string(b) != "{" {
		t.Errorf("kept as %q, %v", b, err)
	}
}
