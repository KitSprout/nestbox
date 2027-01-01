package bootfile_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/bootfile"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// installTable stands in for install's part of the database: the table of
// recorded steps, and a way to write rows into it.
type installTable struct {
	c          core.Core
	restoreOff bool // system_service.restore is off at each start
}

func (*installTable) Name() string { return "install" }
func (*installTable) Declare(d *decl.Decl) {
	d.Table("setup_steps")
	d.Migration(decl.Migration{Version: 1, SQL: `CREATE TABLE setup_steps (name TEXT PRIMARY KEY, value TEXT NOT NULL, at INTEGER NOT NULL)`})
}
func (i *installTable) Start(c core.Core) error {
	i.c = c
	if i.restoreOff {
		c.SettingsFiles().Replace(restoreSettings(false))
	}
	return nil
}

func (i *installTable) put(t testing.TB, name, value string) {
	t.Helper()
	err := i.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps (name, value, at) VALUES (?, ?, 0)`, name, value)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fakeChecker answers the check from a map of states and records what is
// put back.
type fakeChecker struct {
	mu       sync.Mutex
	files    []sysservice.File
	states   map[string]sysservice.State
	restored []string
	failWith error
	checks   int
	other    *sysservice.OtherInstall // the system service of this name is another install's
	disabled bool                     // the system service manager does not start it
	enabled  error                    // it cannot say
	boot     bool                     // a separate boot system service exists (macOS)
	todo     string                   // what starts nestbox with the host, when it does not
}

func (f *fakeChecker) StartsAtBoot() (string, bool) { return "the system service", true }

func (f *fakeChecker) Withdraw(context.Context, sysservice.Spec, sysservice.Recorded) (removed, left []string, err error) {
	return nil, nil, errors.New("the files are nestbox's own")
}

func (f *fakeChecker) BootTodo() string { return f.todo }

func (f *fakeChecker) HasBootService() bool { return f.boot }

func (f *fakeChecker) Enabled(context.Context) (bool, error) { return !f.disabled, f.enabled }

func (f *fakeChecker) Definition() (string, string) { return "nestbox.service", unit }

func (f *fakeChecker) OtherInstall(context.Context) (*sysservice.OtherInstall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.other, nil
}

func (f *fakeChecker) Check(_ sysservice.Spec, rec sysservice.Recorded) ([]sysservice.Finding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks++
	var out []sysservice.Finding
	for _, file := range f.files {
		if _, ok := rec[file.Path]; ok {
			out = append(out, sysservice.Finding{File: file, State: f.states[file.Path]})
		}
	}
	return out, nil
}

func (f *fakeChecker) Restore(_ context.Context, fi sysservice.Finding) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.restored = append(f.restored, fi.File.Path)
	f.states[fi.File.Path] = sysservice.Match
	return nil
}

type rig struct {
	h   *coretest.Harness
	in  *installTable
	chk *fakeChecker
}

const unit = "/u/nestbox.service"

func newRig(t *testing.T, record bool, files ...sysservice.File) *rig {
	t.Helper()
	chk := &fakeChecker{files: files, states: map[string]sysservice.State{}}
	in := &installTable{}
	h := coretest.New(t, coretest.Options{}, in, bootfile.New(bootfile.WithChecker(chk)))
	r := &rig{h: h, in: in, chk: chk}
	if record {
		r.record(files...)
	}
	return r
}

// record writes the rows install writes, then lets the next check see them.
func (r *rig) record(files ...sysservice.File) {
	spec, _ := sysservice.EncodeSpec(sysservice.Spec{Exe: "/x/nestbox", Env: map[string]string{"PATH": "/bin"}, User: "u"})
	r.in.put(r.h.T, sysservice.SpecRow, spec)
	for _, f := range files {
		r.in.put(r.h.T, sysservice.BootFileRow(f.Path), sysservice.Hash(f.Content))
	}
}

func (r *rig) open() []events.Event {
	var out []events.Event
	for _, e := range r.h.EventsOf("boot_file_changed") {
		if e.State == events.Open {
			out = append(out, e)
		}
	}
	return out
}

func (r *rig) all() []events.Event { return r.h.EventsOf("boot_file_changed") }

// restoreSettings is the settings as a host file with system_service.restore set.
func restoreSettings(on bool) *settings.Set {
	var keys []decl.Key
	for _, d := range core.Decls(bootfile.New()) {
		keys = append(keys, d.Keys()...)
	}
	reg, err := settings.NewRegistry(keys...)
	if err != nil {
		panic(err)
	}
	text := string(settings.NewFile(settings.HostFile)) + "[system_service]\nrestore = " + map[bool]string{true: "true", false: "false"}[on] + "\n"
	set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(text)})
	if set == nil {
		panic(rep.Problems)
	}
	return set
}

// checkNow runs a check by starting the warden again, which checks at start.
func (r *rig) checkNow() { r.h.Restart() }

var unitFile = sysservice.File{Path: unit, Content: []byte("unit"), Restorable: true}
var bootFile = sysservice.File{Path: "/s/nestbox.boot.plist", Content: []byte("boot"), Restorable: false}

func TestAMissingFileIsPutBackAndTheEventClosesAtOnce(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.chk.states[unit] = sysservice.Missing
	r.checkNow()
	if len(r.chk.restored) != 1 || r.chk.restored[0] != unit {
		t.Fatalf("restored %v, want the unit put back", r.chk.restored)
	}
	evs := r.all()
	if len(evs) != 1 || !strings.Contains(evs[0].What, "put it back") || len(r.open()) != 0 {
		t.Fatalf("events %+v, want one told and closed event", evs)
	}
}

func TestAChangedFileIsPutBackAgainAtALaterCheck(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.chk.states[unit] = sysservice.Changed
	r.checkNow()
	r.chk.states[unit] = sysservice.Changed
	r.checkNow()
	if len(r.chk.restored) != 2 || len(r.all()) != 2 {
		t.Fatalf("restored %v events %d, want a put back and an event each time", r.chk.restored, len(r.all()))
	}
}

func TestWithRestoreOffAChangedFileIsLeftAndTheEventStaysOpenUntilItMatches(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.in.restoreOff = true
	r.chk.states[unit] = sysservice.Changed
	r.checkNow()
	evs := r.open()
	if len(r.chk.restored) != 0 || len(evs) != 1 || !strings.Contains(evs[0].ToDo, "system_service.restore") ||
		!strings.Contains(evs[0].What, "system_service.restore") {
		t.Fatalf("restored %v events %+v, want the file left and one open event", r.chk.restored, evs)
	}
	r.chk.states[unit] = sysservice.Match
	r.checkNow()
	if len(r.open()) != 0 {
		t.Fatal("the event stays open after the file matches again")
	}
}

// After an update the definition an earlier version wrote is written anew, once
// and without an event: nobody changed it.
func TestAnOutdatedDefinitionIsWrittenAnewAndRecorded(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.in.put(t, sysservice.BootFileRow(unit), "the digest of before")
	r.chk.states[unit] = sysservice.Outdated
	r.checkNow()
	if len(r.chk.restored) != 1 || len(r.all()) != 0 {
		t.Fatalf("restored %v, events %+v", r.chk.restored, r.all())
	}
	var got string
	if err := r.in.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, sysservice.BootFileRow(unit)).Scan(&got)
	}); err != nil || got != sysservice.Hash(unitFile.Content) {
		t.Fatalf("recorded %q, %v", got, err)
	}
}

func TestAnOutdatedDefinitionIsLeftWithRestoreOffAndWhenItCannotBeWritten(t *testing.T) {
	for _, off := range []bool{true, false} {
		r := newRig(t, true, unitFile)
		r.in.restoreOff = off
		if !off {
			r.chk.failWith = errors.New("no systemctl")
		}
		r.in.put(t, sysservice.BootFileRow(unit), "the digest of before")
		r.chk.states[unit] = sysservice.Outdated
		r.checkNow()
		v, _ := r.in.c.Status().Host["install.start_at_boot"].Value.(map[string]any)
		if len(r.chk.restored) != 0 || len(r.all()) != 0 || v["state"] != "ok" {
			t.Errorf("restore off %v: restored %v, events %+v, status %v", off, r.chk.restored, r.all(), v)
		}
	}
}

func TestTheStatusSaysWhatStartsNestboxWithTheHost(t *testing.T) {
	for todo, when := range map[string]string{"": "boot", "sudo loginctl enable-linger bob": "none"} {
		r := newRig(t, true, unitFile)
		r.chk.todo = todo
		r.checkNow()
		v, _ := r.in.c.Status().Host["install.start_at_boot"].Value.(map[string]any)
		if v["when"] != when || v["todo"] != todo {
			t.Errorf("%q: %v", todo, v)
		}
	}
	r := newRig(t, true, unitFile)
	r.chk.boot = true
	r.checkNow()
	if v, _ := r.in.c.Status().Host["install.start_at_boot"].Value.(map[string]any); v["when"] != "none" || v["todo"] != "nestbox autostart on" {
		t.Errorf("macOS without its boot system service: %v", v)
	}
}

func TestAFileThatNeedsAdministratorRightsAsksForAutostartOnAndIsNeverPutBack(t *testing.T) {
	r := newRig(t, true, bootFile)
	r.chk.states[bootFile.Path] = sysservice.Missing
	r.checkNow()
	evs := r.open()
	if len(r.chk.restored) != 0 || len(evs) != 1 || !strings.Contains(evs[0].ToDo, "nestbox autostart on") {
		t.Fatalf("restored %v events %+v, want one open event that asks for nestbox autostart on", r.chk.restored, evs)
	}
}

func TestAPutBackThatFailsAsksForInstall(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.chk.failWith = errors.New("no systemctl")
	r.chk.states[unit] = sysservice.Missing
	r.checkNow()
	evs := r.open()
	if len(evs) != 1 || evs[0].Fields["error"] != "no systemctl" || !strings.Contains(evs[0].What, "could not be put back") || !strings.Contains(evs[0].ToDo, "nestbox install") {
		t.Fatalf("events %+v, want an open event naming the failure", evs)
	}
}

func TestTheFilesAreCheckedAtWardenStart(t *testing.T) {
	r := newRig(t, false, unitFile)
	r.chk.states[unit] = sysservice.Missing
	r.record(unitFile)
	r.h.Restart()
	if len(r.chk.restored) != 1 {
		t.Fatalf("restored %v, want the check at warden start to put the file back", r.chk.restored)
	}
}

//gate:slow the fake clock passes an hour of the core's own timers, each settled
func TestTheFilesAreCheckedAgainEveryHour(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.h.Advance(time.Hour - time.Minute)
	if r.chk.restored != nil {
		t.Fatal("a check ran before the hour passed")
	}
	r.chk.states[unit] = sysservice.Missing
	r.h.Advance(2 * time.Minute)
	if len(r.chk.restored) != 1 {
		t.Fatalf("restored %v, want the hourly check to put the file back", r.chk.restored)
	}
}

func TestNothingIsCheckedBeforeInstallRecordedAnything(t *testing.T) {
	r := newRig(t, false, unitFile)
	r.checkNow()
	if r.chk.checks != 0 {
		t.Fatalf("%d checks, want none without the install records", r.chk.checks)
	}
}

func TestAMatchingFileRaisesNothing(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.checkNow()
	if r.chk.checks == 0 || len(r.all()) != 0 {
		t.Fatalf("checks %d events %d, want a check and no event", r.chk.checks, len(r.all()))
	}
}

func TestTheStatusHasTheLinkAndTheBootFileState(t *testing.T) {
	r := newRig(t, true, unitFile)
	field := func(name string) map[string]any {
		v, _ := r.in.c.Status().Host[name].Value.(map[string]any)
		return v
	}
	if sc := field("install.link"); sc["state"] != "missing" || sc["path"] != r.h.Layout.Shortcut() {
		t.Fatalf("shortcut %v, want the missing state of %s", sc, r.h.Layout.Shortcut())
	}
	if boot := field("install.start_at_boot"); boot["state"] != "not_checked" {
		t.Fatalf("start_at_boot %v, want not_checked before any check", boot)
	}
	r.checkNow()
	if boot := field("install.start_at_boot"); boot["state"] != "ok" {
		t.Fatalf("start_at_boot %v, want ok after a check that found a match", boot)
	}
	if err := os.MkdirAll(filepath.Dir(r.h.Layout.Shortcut()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.h.Layout.Bin(), r.h.Layout.Shortcut()); err != nil {
		t.Fatal(err)
	}
	r.chk.states[unit] = sysservice.Missing
	r.checkNow()
	if sc, boot := field("install.link"), field("install.start_at_boot"); sc["state"] != "ours" || boot["state"] != "put_back" {
		t.Fatalf("shortcut %v boot %v, want ours and put_back", sc, boot)
	}
}

func TestASystemServiceOfAnotherInstallIsReportedAndNothingIsPutBack(t *testing.T) {
	r := newRig(t, true, unitFile)
	r.chk.states[unit] = sysservice.Missing
	r.chk.other = &sysservice.OtherInstall{Name: "nestbox.service", Definition: "/o/nestbox.service"}
	r.checkNow()
	evs := r.open()
	if len(r.chk.restored) != 0 || len(evs) != 1 {
		t.Fatalf("restored %v events %+v, want nothing put back and one open event", r.chk.restored, evs)
	}
	e := evs[0]
	if e.Fields["outcome"] != "other_install" || e.Fields["other"] != "/o/nestbox.service" ||
		e.Text() != "nestbox.service belongs to another nestbox install (/o/nestbox.service); nothing was put back." {
		t.Fatalf("event %+v: %s", e.Fields, e.Text())
	}
	boot, _ := r.in.c.Status().Host["install.start_at_boot"].Value.(map[string]any)
	if boot["state"] != "other_install" {
		t.Fatalf("start_at_boot %v, want other_install", boot)
	}
	r.chk.other = nil
	r.chk.states[unit] = sysservice.Match
	r.checkNow()
	if len(r.open()) != 0 {
		t.Fatal("the event stays open once the system service is this install's again")
	}
}

func TestTheStatusSaysWhetherTheSystemServiceStartsAtBoot(t *testing.T) {
	when := func(r *rig) any {
		v, _ := r.in.c.Status().Host["install.start_at_boot"].Value.(map[string]any)
		return v["when"]
	}
	// Where start at boot comes with the system service.
	r := newRig(t, true, unitFile)
	r.checkNow()
	if w := when(r); w != "boot" {
		t.Fatalf("when %v, want boot where the system service starts at boot", w)
	}
	// A Mac without the boot system service: nothing starts it after a reboot.
	r = newRig(t, false, unitFile, bootFile)
	r.chk.boot = true
	r.record(unitFile)
	r.checkNow()
	if w := when(r); w != "none" {
		t.Fatalf("when %v, want none without the boot system service", w)
	}
	// After autostart on recorded and placed it: at boot.
	r.record(bootFile)
	r.checkNow()
	if w := when(r); w != "boot" {
		t.Fatalf("when %v, want boot with the boot system service in place", w)
	}
	// Its file gone: none again.
	r.chk.states[bootFile.Path] = sysservice.Missing
	r.checkNow()
	if w := when(r); w != "none" {
		t.Fatalf("when %v, want none once the boot system service's file is gone", w)
	}
}

func TestTheStatusNamesTheSystemServiceAndItsDefinition(t *testing.T) {
	r := newRig(t, true, unitFile)
	v, _ := r.in.c.Status().Host["install.system_service"].Value.(map[string]any)
	if v["name"] != "nestbox.service" || v["definition"] != unit {
		t.Fatalf("system_service %v", v)
	}
}

func TestTheBootLimitsAreDeclaredForMacOnly(t *testing.T) {
	d := decl.New(bootfile.Name)
	bootfile.New().Declare(d)
	ls := d.Limits()
	if len(ls) != 2 || !strings.Contains(ls[0].Text, "unlock") || !strings.Contains(ls[1].Text, "autostart on") {
		t.Fatalf("limits %+v", ls)
	}
	for _, l := range ls {
		if len(l.Environments) != 1 || l.Environments[0] != "macos" {
			t.Errorf("%s holds in %v", l.Name, l.Environments)
		}
	}
}

// standIn starts nestbox with the host in the place of nestbox's own files.
type standIn struct{ asked []string }

func (*standIn) Name() string { return "Claude Code" }
func (s *standIn) Running(context.Context) (bool, error) {
	s.asked = append(s.asked, "running")
	return true, nil
}
func (s *standIn) Start(context.Context) error   { s.asked = append(s.asked, "start"); return nil }
func (s *standIn) Stop(context.Context) error    { s.asked = append(s.asked, "stop"); return nil }
func (s *standIn) Restart(context.Context) error { s.asked = append(s.asked, "restart"); return nil }

// switched is the host's checker, which another one takes the place of.
type switched struct{ bootfile.Checker }

func TestWhereAnotherStartsNestboxWithTheHostItsOwnFileGoesAndIsCheckedNoLonger(t *testing.T) {
	home := t.TempDir()
	lay, err := layout.New(layout.Linux, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	config := sysservice.Config{Layout: lay, Env: layout.Linux, AccountHome: home, User: "sam", LingerDir: home,
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, strings.Join(append([]string{name}, args...), " "))
			return nil, nil
		}}
	own, err := sysservice.New(config)
	if err != nil {
		t.Fatal(err)
	}
	by := &standIn{}
	config.Starter = by
	other, err := sysservice.New(config)
	if err != nil {
		t.Fatal(err)
	}
	chk, in := &switched{own}, &installTable{}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Env: layout.Linux}, in, bootfile.New(bootfile.WithChecker(chk)))
	spec := sysservice.Spec{Exe: "/x/nestbox", User: "sam"}
	if err := own.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	file := own.Files(spec)[0]
	text, _ := sysservice.EncodeSpec(spec)
	in.put(t, sysservice.SpecRow, text)
	in.put(t, sysservice.BootFileRow(file.Path), sysservice.Hash(file.Content))
	status := func() map[string]any {
		v, _ := in.c.Status().Host["install.start_at_boot"].Value.(map[string]any)
		return v
	}
	there := func() bool { _, err := os.Stat(file.Path); return err == nil }

	h.Advance(time.Hour)
	if v := status(); !there() || v["state"] != "ok" || v["by"] != nil {
		t.Fatalf("nestbox's own: %v, the file is there: %v", v, there())
	}
	in.c.Emit(eventCode(t), events.Occurrence{Key: file.Path, Form: "left", Fields: map[string]string{"path": file.Path, "how": "missing"}})
	h.Settle()
	ran, chk.Checker = nil, other
	for range 2 { // the second look finds nothing left to do
		h.Advance(time.Hour)
		if v := status(); there() || v["state"] != "ok" || v["when"] != "boot" || v["by"] != "Claude Code" {
			t.Fatalf("the other's: %v, the file is there: %v", v, there())
		}
	}
	for _, c := range ran {
		if !strings.Contains(c, " show ") && c != "systemctl --user disable "+filepath.Base(file.Path) {
			t.Errorf("run: %q", c)
		}
	}
	if len(by.asked) != 0 {
		t.Errorf("asked of the other: %q", by.asked)
	}
	if n := len(h.EventsOf("boot_file_changed")); n != 1 { // that of before
		t.Errorf("%d events", n)
	}
	for _, e := range h.EventsOf("boot_file_changed") {
		if e.State == events.Open {
			t.Errorf("open: %+v", e)
		}
	}
	for _, typ := range []string{ipc.TypeStop, ipc.TypeRestart} {
		if sent := h.Keeper.Sent(typ); len(sent) != 0 {
			t.Errorf("the keeper was asked: %+v", sent)
		}
	}
	if err := os.WriteFile(file.Path, []byte("the user's"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Hour)
	if v := status(); !there() || v["state"] != "left" || v["by"] != "Claude Code" {
		t.Errorf("a changed file: %v, it is there: %v", v, there())
	}
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	chk.Checker = own
	h.Advance(time.Hour)
	if got, _ := os.ReadFile(file.Path); string(got) != string(file.Content) || status()["by"] != nil {
		t.Errorf("nestbox's own again, and its file is %q", got)
	}
}

// eventCode is the module's event.
func eventCode(t *testing.T) *events.Code {
	t.Helper()
	for _, d := range core.Decls(bootfile.New()) {
		for _, c := range d.Codes() {
			if c.Name() == "boot_file_changed" {
				return c.(*events.Code)
			}
		}
	}
	t.Fatal("no event")
	return nil
}

// Whether nestbox starts with the host is looked at when it is asked: what was turned on
// or off since the last check counts, and nothing is put back for it.
func TestTheStartAtBootIsReadWhenItIsAsked(t *testing.T) {
	agent := sysservice.File{Path: unit, Content: []byte("u"), Restorable: true}
	daemon := sysservice.File{Path: "/d/nestbox.boot.plist", Content: []byte("d")}
	for name, c := range map[string]struct {
		record bool
		set    func(*fakeChecker)
		want   string
	}{
		"with the system service":        {true, func(*fakeChecker) {}, "on"},
		"an administrator has to act":    {true, func(f *fakeChecker) { f.todo = "sudo loginctl enable-linger u" }, "off"},
		"its file is gone":               {true, func(f *fakeChecker) { f.states[unit] = sysservice.Missing }, "off"},
		"it is disabled":                 {true, func(f *fakeChecker) { f.disabled = true }, "off"},
		"nobody can say":                 {true, func(f *fakeChecker) { f.enabled = errors.New("no bus") }, "unknown"},
		"its own service is there":       {true, func(f *fakeChecker) { f.boot = true }, "on"},
		"of an earlier version":          {true, func(f *fakeChecker) { f.boot, f.states[daemon.Path] = true, sysservice.Outdated }, "on"},
		"its own service is gone":        {true, func(f *fakeChecker) { f.boot, f.states[daemon.Path] = true, sysservice.Missing }, "off"},
		"the name is another install's":  {true, func(f *fakeChecker) { f.other = &sysservice.OtherInstall{Name: "nestbox.service"} }, "unknown"},
		"install recorded nothing of it": {false, func(*fakeChecker) {}, "unknown"},
	} {
		r := newRig(t, c.record, agent, daemon)
		r.h.Settle()
		r.chk.mu.Lock()
		c.set(r.chk)
		r.chk.restored = nil
		r.chk.mu.Unlock()
		got, n := "", 0
		records.WithBoot(r.in.c, func(s string) { got = s; n++ })
		r.h.Settle()
		if got != c.want || n != 1 || len(r.chk.restored) != 0 || len(r.open()) != 0 {
			t.Errorf("%s: %q, %d answers, put back %q", name, got, n, r.chk.restored)
		}
	}
}
