package integration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// selfUpdateScale is the keeper's timer scale in these scenarios: the warden's
// hello wait of 60 s becomes 18 s, since a slow machine takes some of it. The
// new executable's first start, which the system may hold a moment, is the version
// check before the trial, so the hello wait does not carry it. A keeper that has
// just started waits 27 s for the warden's state, longer than the 6 s for which
// the warden may keep it waiting for launch specs, as in the program.
const selfUpdateScale = "0.3"

// shortTrial is update.trial, at its least, where an update by itself sits its trial out:
// at the keeper's scale a new warden is known-good and a new keeper healthy after 18 s.
const shortTrial = "1m"

// selfUpdateWardenScale is the warden's: its first health request comes at
// 6 s, well inside the new keeper's own 90 s watch on it, and a service that
// starts slowly on a loaded host (a freshly written executable is checked
// by the system on its first run) is not yet judged by the 36 s the online
// wait has become.
const selfUpdateWardenScale = "0.2"

// installed is a host where version oldVersion is installed as install
// places it (versions/nestbox/<version>/nestbox, bin/nestbox naming it) and
// runs, the stand-in Claude Code service of the entry online, with the
// stand-in release site serving release.
func installed(t *testing.T, release func(site *fakerelease.NestboxSite)) (*host, string) {
	t.Helper()
	return installedWith(t, release, nil)
}

// installedWith is installed with a run before the release site is named, in
// which prepare changes the host. From then on a system service that ends by
// itself is started again, as on a real host: on a disk that stands still for
// longer than the scaled time between two health requests, the warden takes the
// keeper for hung and ends it. The scenario stops and starts it by m.manager.
func installedWith(t *testing.T, release func(site *fakerelease.NestboxSite), prepare func(m *host, records string)) (*host, string) {
	t.Helper()
	if versioned[oldVersion] == "" {
		t.Skip("the self-update scenarios need the numbered versions of this repository's build")
	}
	site := fakerelease.NewNestbox(t)
	release(site)
	// The release site is named only for the second start: the first one only
	// makes the database, and a warden that found the new release as it is
	// being stopped would be refused its trial and not look again for a day.
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}},
		"NESTBOX_TEST_KEEPER_TIMER_SCALE="+selfUpdateScale, "NESTBOX_TEST_WARDEN_TIMER_SCALE="+selfUpdateWardenScale)
	withSite := append(slices.Clone(m.extraEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL,
		"NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo, "NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	placed := m.data("versions", "nestbox", oldVersion, "nestbox")
	b, err := os.ReadFile(versioned[oldVersion])
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Dir(placed), m.data("bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(placed, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(placed, m.data("bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	m.p = program{exe: m.data("bin", "nestbox")}
	m.startSystemService()
	m.waitStatus()
	m.confirmAtTerminal("settings", "set", "update.trial", shortTrial)
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	if prepare != nil {
		m.startSystemService()
		m.waitEntry("online", isOnline)
		prepare(m, records)
		m.stopSystemService()
	}
	m.extraEnv = withSite
	m.termTime = 2 * patience // nestbox update stays until its end, beside one by itself for a trial too
	m.manager = newSysManager(t, m)
	m.manager.clean = true
	m.manager.up()
	m.waitEntry("online", isOnline)
	return m, records
}

// runsVersion says whether the process runs the nestbox placed as version v.
// macOS names a program by the path it was started by, which may be the link
// bin/nestbox.
func runsVersion(info proc.Info, v string) bool {
	exe := info.Exe
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return strings.HasSuffix(exe, filepath.Join(v, "nestbox"))
}

func (m *host) nestboxVersion() string {
	doc, _, ok := m.statusJSON()
	if !ok {
		return ""
	}
	v, _ := path(doc, "nestbox", "version").(string)
	return v
}

// A new version is released while a service runs: the warden moves to it
// with the service untouched, then, every folder idle, the keeper replaces
// itself in the same process while bin/nestbox stays until it is healthy.
func TestNestboxUpdatesItselfWithServicesRunning(t *testing.T) {
	scenario(t)
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		t.Fatal(err)
	}
	m, records := installed(t, func(s *fakerelease.NestboxSite) { s.Publish(newVersion, b) })
	first := m.services(records)
	// On a slow host the update may already be under way at this first
	// look, with the service's idle restart onto the new plugin done.
	if len(first) == 0 {
		doc, _, _ := m.statusJSON()
		t.Fatalf("no service run; the entry %v\n%s\n%s", entry(doc), m.logLines("online", "launch", "keeper."), m.systemServiceOutput())
	}
	if !eventually(func() bool { return m.nestboxVersion() == newVersion }) {
		t.Fatalf("the warden never ran %s; it runs %q\n%s", newVersion, m.nestboxVersion(), m.systemServiceOutput())
	}
	// The warden trial touches no service: the one running before the new
	// warden started is the same process (its idle restart onto the new
	// plugin may follow).
	if runs := m.services(records); runs[0].PID != first[0].PID {
		t.Fatalf("the service was replaced by the warden trial: %+v", runs)
	}
	// Every folder idle and the new warden known-good, the keeper replaces
	// itself in the same process: the system service process runs the new version.
	// bin/nestbox moves only once the new keeper has answered the warden's
	// health for the scaled trial.
	keeper := m.systemServicePID()
	if !eventually(func() bool {
		info, err := proc.System().Get(keeper)
		return err == nil && runsVersion(info, newVersion)
	}) {
		info, _ := proc.System().Get(keeper)
		t.Fatalf("the system service process %d runs %q\n%s\n%s", keeper, info.Exe, m.systemServiceOutput(),
			m.logLines("nestbox.", "trial", "upgrade"))
	}
	// Stopped once the new keeper runs its loop (the replaced process takes
	// a moment to set up its signal handling).
	if !eventually(func() bool { return strings.Contains(m.logLines("keeper.start"), `"version":"`+newVersion+`"`) }) {
		t.Fatalf("the new keeper never ran\n%s", m.logLines("keeper."))
	}
	oldLink, newLink := m.data("versions", "nestbox", oldVersion, "nestbox"), m.data("versions", "nestbox", newVersion, "nestbox")
	if l, _ := os.Readlink(m.data("bin", "nestbox")); l != oldLink {
		t.Fatalf("bin/nestbox moved before the new keeper was healthy: %q", l)
	}
	// Healthy for the scaled time: bin/nestbox now names the new version, and
	// the system service still runs it.
	if !eventually(func() bool { l, _ := os.Readlink(m.data("bin", "nestbox")); return l == newLink }) {
		l, _ := os.Readlink(m.data("bin", "nestbox"))
		t.Fatalf("bin/nestbox never moved to the new version: %q\n%s", l, m.logLines("keeper.", "nestbox."))
	}
	if info, err := proc.System().Get(m.systemServicePID()); err != nil || !runsVersion(info, newVersion) {
		t.Fatalf("the system service no longer runs the new version after the move: %v %q", err, info.Exe)
	}
	if !eventually(func() bool {
		return strings.Contains(m.command("version").stdout, "last update: "+oldVersion+" to "+newVersion)
	}) {
		t.Errorf("the update is not told as the last switch:\n%s\n%s", m.command("version").stdout, m.logLines("switch.", "nestbox."))
	}
	m.manager.down()
}

// pluginOf is the nestbox version whose plugin a run of the stand-in was
// started with.
func pluginOf(r fakeclaude.Record) string {
	for _, kv := range r.Env {
		if dir, ok := strings.CutPrefix(kv, "CLAUDE_CODE_PLUGIN_DIRS="); ok {
			return filepath.Base(filepath.Dir(dir))
		}
	}
	return ""
}

// everyServiceOn waits until bin/nestbox names version v, the services of the
// entry and of the folder web run with its plugin, and nestbox version says
// nothing else: no command is needed after the update. An update takes two
// trials and two health requests.
func (m *host) everyServiceOn(v, records string) {
	m.t.Helper()
	var running []string
	said := ""
	if !within(3*patience, func() bool {
		running = nil
		on := 0
		for _, r := range m.services(records) {
			if alive(r.PID) {
				running = append(running, filepath.Base(r.Cwd)+" "+pluginOf(r))
				if pluginOf(r) == v {
					on++
				}
			}
		}
		l, _ := os.Readlink(m.data("bin", "nestbox"))
		if l != m.data("versions", "nestbox", v, "nestbox") || on != 2 || len(running) != 2 {
			return false
		}
		said = m.command("version").stdout
		return strings.HasPrefix(said, "nestbox "+v+"\n") && !strings.Contains(said, "still runs")
	}) {
		m.t.Fatalf("not every service came onto %s: running %q, version says %q\n%s", v, running, said,
			m.logLines("nestbox.", "keeper.", "core.keeper", "core.wait", "service.start"))
	}
}

// startedSince are the versions the services started since before were
// started with.
func (m *host) startedSince(before []fakeclaude.Record, records string) []string {
	var out []string
	for _, r := range m.services(records) {
		if !slices.ContainsFunc(before, func(b fakeclaude.Record) bool { return b.PID == r.PID }) {
			out = append(out, pluginOf(r))
		}
	}
	return out
}

// After an update every service runs the new version, the entry and the one
// the keeper starts first included, whatever the options it was given and
// also when it came by itself, and no service is started with the version
// before meanwhile.
func TestAfterAnUpdateEveryServiceRunsTheNewVersion(t *testing.T) {
	scenario(t)
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		t.Fatal(err)
	}
	const rebooted, slow, joined = "cut off by a reboot", "the services slow to come online", "asked for while it is made by itself"
	for name, run := range map[string][]string{
		"by itself": nil,
		"asked for": {"update"},
		rebooted:    {"update"},
		slow:        {"update"},
		joined:      nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var before []fakeclaude.Record
			goOn := func() {}
			m, records := installedWith(t, func(s *fakerelease.NestboxSite) {
				if s.Publish(newVersion, b); name == joined { // the update begins once the folder is online, so that the command comes at its beginning
					goOn = s.Hold(newVersion, fakerelease.Asset())
					t.Cleanup(goOn)
				}
			}, func(m *host, records string) {
				folderServices(t, m, records, "web")
				if run != nil {
					m.confirmAtTerminal("settings", "set", "update.nestbox", "off")
				}
				before = m.services(records)
			})
			m.waitFolderOnline("web")
			goOn()
			if run != nil {
				before = m.services(records)
				if name == slow {
					// The keeper replaces itself before the entry, the last,
					// had its restart.
					m.setService(fakeclaude.Service{Register: true, StartDelayMS: 8000}, records)
				}
				if name != rebooted {
					m.confirmAtTerminal(run...)
				}
			}
			if name == joined {
				if !eventually(func() bool { // the new warden is on trial, or none answers yet
					j, err := switchlog.Read(m.p.layout(m.home).SwitchJournal())
					return err == nil && j != nil && j.Changed()
				}) {
					t.Fatalf("no update began\n%s", m.logLines("nestbox.", "keeper."))
				}
				if out, code := m.onTerminal("update"); code != 0 || !strings.Contains(out, "nestbox is updated from "+oldVersion+" to "+newVersion+".") {
					t.Errorf("nestbox update beside it: exit %d\n%s", code, out)
				}
			}
			if name == rebooted {
				ended := make(chan struct{})
				go func() { // it stays with the update, by its journal alone while nothing runs
					defer close(ended)
					if out, code := m.onTerminal(run...); code != 0 || !strings.Contains(out, "nestbox is updated from ") {
						t.Errorf("nestbox update: exit %d\n%s", code, out)
					}
				}()
				defer func() { <-ended }()
				if !eventually(func() bool { // the keeper has it; the new warden has only just been started, or not yet
					j, err := switchlog.Read(m.p.layout(m.home).SwitchJournal())
					return err == nil && j != nil && taken(j)
				}) {
					t.Fatalf("the switch to %s never began\n%s", newVersion, m.logLines("nestbox.", "keeper."))
				}
				m.manager.down()
				m.manager.up()
			}
			m.everyServiceOn(newVersion, records)
			if started := m.startedSince(before, records); run != nil && slices.Contains(started, oldVersion) {
				t.Errorf("started during the update with %q\n%s", started, m.logLines("nestbox.", "keeper.", "service.start"))
			}
			m.manager.down()
		})
	}
}

// An update asked for while a login renewal waits for its code: the exchange
// of the warden, which would end the renewal, waits until the code is typed, and the
// command says so; then the update goes on.
func TestAnUpdateDuringALoginRenewalWaitsForItsEnd(t *testing.T) {
	scenario(t)
	b, err := os.ReadFile(versioned[newVersion])
	if err != nil {
		t.Fatal(err)
	}
	m, records := installedWith(t, func(s *fakerelease.NestboxSite) { s.Publish(newVersion, b) }, func(m *host, records string) {
		folderServices(t, m, records, "web")
		m.confirmAtTerminal("settings", "set", "update.nestbox", "off")
	})
	m.waitFolderOnline("web")
	m.termAnswer = "good" // the stand-in's login code
	paste, renewed := make(chan struct{}), make(chan string, 1)
	go func() {
		defer close(renewed)
		out, _ := m.onTerminalHeld(paste, "login", "renew")
		renewed <- out
	}()
	if !eventually(func() bool { return strings.Contains(m.logLines("login.renew"), "waiting for the code") }) {
		close(paste)
		t.Fatalf("the renewal did not begin: %s\n%s", <-renewed, m.logLines("login"))
	}
	warden := m.wardenPID()
	updated := make(chan string, 1)
	go func() { // it stays until the switch begins
		defer close(updated)
		out, _ := m.onTerminal("update")
		updated <- out
	}()
	waits := eventually(func() bool {
		return strings.Contains(m.logLines("nestbox.upgrade"), `"job":"login_renewal"`)
	})
	if pid := m.wardenPID(); !waits || pid != warden {
		t.Errorf("the renewal's warden %d; now %d, the update waits %v\n%s", warden, pid, waits, m.logLines("nestbox.", "keeper."))
	}
	close(paste)
	if out := <-renewed; !strings.Contains(out, "Renewal done") {
		t.Errorf("the renewal ended with:\n%s\n%s", out, m.logLines("login"))
	}
	if out := <-updated; !strings.Contains(out, "Waiting for the login renewal to end.") || !strings.Contains(out, "nestbox is updated from "+oldVersion+" to "+newVersion+".") {
		t.Errorf("nestbox update said:\n%s", out)
	}
	m.everyServiceOn(newVersion, records)
	m.manager.down()
}

// A newer version put in place of an older one, as install does it: the
// keeper that starts holds the old version's launch specs and starts every
// service with the new ones, with nestbox's own updates off too.
func TestAfterAnInstallOverAnOlderVersionEveryServiceRunsTheNewOne(t *testing.T) {
	scenario(t)
	var before []fakeclaude.Record
	m, records := installedWith(t, func(*fakerelease.NestboxSite) {}, func(m *host, records string) {
		folderServices(t, m, records, "web")
		m.confirmAtTerminal("settings", "set", "update.nestbox", "off")
	})
	m.waitFolderOnline("web")
	before = m.services(records)
	m.manager.down()
	placed := m.data("versions", "nestbox", newVersion, "nestbox")
	if err := os.MkdirAll(filepath.Dir(placed), 0o755); err != nil {
		t.Fatal(err)
	}
	placeProgram(t, versioned[newVersion], placed)
	if err := os.Remove(m.data("bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(placed, m.data("bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	m.manager.up()
	m.everyServiceOn(newVersion, records)
	if started := m.startedSince(before, records); !slices.Equal(started, []string{newVersion, newVersion}) {
		t.Errorf("started with %q\n%s", started, m.logLines("keeper.", "service.start"))
	}
	m.manager.down()
}

// The released version cannot work as the warden (it never says hello):
// after its failed trial the previous version runs again, the service never
// stopped, and an event says so.
func TestAFailedUpdateRollsBackWithAnEventAndServicesOnline(t *testing.T) {
	scenario(t)
	since := realClock.Now()
	broken := []byte("#!/bin/sh\ncase \"$1\" in version) echo '{\"version\":\"" + newVersion + "\"}' ;; *) exit 1 ;; esac\n")
	m, records := installed(t, func(s *fakerelease.NestboxSite) { s.Publish(newVersion, broken) })
	first := m.services(records)
	if len(first) != 1 {
		doc, _, _ := m.statusJSON()
		t.Fatalf("service runs %d; the entry %v\n%s\n%s", len(first), entry(doc), m.logLines("online", "launch", "keeper."), m.systemServiceOutput())
	}
	if !eventually(func() bool {
		r := m.command("events", "--all", "--json")
		return r.code == 0 && strings.Contains(r.stdout, "nestbox_rolled_back")
	}) {
		t.Fatalf("no rollback event\n%s\n%s", m.systemServiceOutput(), m.logLines("keeper.", "nestbox.", "warden.", "launch", "online"))
	}
	if v := m.nestboxVersion(); v != oldVersion {
		t.Fatalf("version %q after the rollback", v)
	}
	if !alive(first[0].PID) || len(m.services(records)) != 1 {
		t.Fatalf("the service stopped: runs %+v", m.services(records))
	}
	m.waitEntry("online", isOnline)
	j, err := switchlog.Read(m.p.layout(m.home).SwitchJournal())
	if err != nil {
		t.Fatal(err)
	}
	m.toldAs(t, fault{since: since, logged: []string{`"op":"switch.end"`, `"outcome":"returned"`, `"cid":"` + j.ID + `"`}, event: "nestbox_rolled_back",
		says: "The switch to nestbox " + newVersion + " failed while starting its background process (start failed)", state: "online"})
	m.manager.down()
}

// logLines are the lines of the keeper's and the warden's logs that hold
// any of the words, for a failure's message.
func (m *host) logLines(words ...string) string {
	var b strings.Builder
	for _, f := range []string{"keeper.jsonl", "warden.jsonl"} {
		raw, _ := os.ReadFile(m.data("logs", f))
		for _, line := range strings.Split(string(raw), "\n") {
			for _, w := range words {
				if strings.Contains(line, w) {
					b.WriteString(f + ": " + line + "\n")
					break
				}
			}
		}
	}
	return b.String()
}

// taken says whether the keeper has the switch, or it has ended: a cut before that drops it,
// since the warden that wrote it down ends with the keeper. One handed on names no driver.
func taken(j *switchlog.Journal) bool { return j.Changed() && (j.Driver != nil || j.Result != nil) }
