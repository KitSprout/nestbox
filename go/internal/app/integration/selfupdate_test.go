package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
)

// selfUpdateScale is the keeper's timer scale in these scenarios: the warden's
// hello wait of 60 s becomes 3 s and the 10 minutes that make a new warden
// known-good and a new keeper healthy become 30 s. The new executable's
// first start, which the system may hold a moment, is the version check
// before the trial, so the hello wait does not carry it.
const selfUpdateScale = "0.05"

// selfUpdateWardenScale is the warden's: its first health request comes at
// 6 s, well inside the new keeper's own 15 s watchdog, and a service that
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
	if versioned[oldVersion] == "" {
		t.Skip("the self-update scenarios need the numbered versions of this repository's build")
	}
	return installedAs(t, oldVersion, versioned[oldVersion], "", release)
}

// installedAs is installed with the executable exe as version, and with these
// settings in host.toml.
func installedAs(t *testing.T, version, exe, settings string, release func(site *fakerelease.NestboxSite)) (*host, string) {
	t.Helper()
	site := fakerelease.NewNestbox(t)
	release(site)
	// The release site is named only for the second start: the first one only
	// makes the database, and a warden that found the new release as it is
	// being stopped would be refused its trial and not look again for a day.
	m, records, claude := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}},
		"NESTBOX_TEST_KEEPER_TIMER_SCALE="+selfUpdateScale, "NESTBOX_TEST_WARDEN_TIMER_SCALE="+selfUpdateWardenScale)
	withSite := append(slices.Clone(m.extraEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL,
		"NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo, "NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	placed := m.placeVersion(version, exe)
	if err := os.MkdirAll(m.data("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(placed, m.data("bin", "nestbox")); err != nil {
		t.Fatal(err)
	}
	m.p = program{exe: m.data("bin", "nestbox")}
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, claude)
	if settings != "" {
		if err := os.WriteFile(m.data("config", "host.toml"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.extraEnv = withSite
	m.startSystemService()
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
	v, _ := path(doc, "host", "nestbox_version").(string)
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
	// health for the scaled 10 minutes.
	keeper := m.systemServicePID()
	if !eventually(func() bool {
		info, err := proc.System().Get(keeper)
		return err == nil && runsVersion(info, newVersion)
	}) {
		info, _ := proc.System().Get(keeper)
		t.Fatalf("the system service process %d runs %q\n%s\n%s", keeper, info.Exe, m.systemServiceOutput(),
			m.logLines("selfupdate", "trial", "upgrade"))
	}
	// Stopped once the new keeper runs its loop (the replaced process takes
	// a moment to set up its signal handling).
	if !eventually(func() bool { return strings.Contains(m.logLines("keeper.trial"), "is the new keeper on trial") }) {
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
		t.Fatalf("bin/nestbox never moved to the new version: %q\n%s", l, m.logLines("keeper.", "selfupdate"))
	}
	if info, err := proc.System().Get(m.systemServicePID()); err != nil || !runsVersion(info, newVersion) {
		t.Fatalf("the system service no longer runs the new version after the move: %v %q", err, info.Exe)
	}
	m.stopSystemService()
}

// The program of the release before takes this one by itself, from a release
// that has a release.json, which it passes over: on trial as the warden, then
// as the keeper in the same process, after which bin/nestbox names it. Each
// service restarts once for the new plugin and once with the keeper, and
// nothing is told of it.
func TestTheReleaseBeforeUpdatesItselfToThisOne(t *testing.T) {
	scenario(t)
	needTagged(t)
	b, err := os.ReadFile(versioned[oldVersion])
	if err != nil {
		t.Fatal(err)
	}
	m, records := installedAs(t, taggedVersion, tagged, "update.trial = \"1m\"\nlimits.disk_free_pct = \"off\"\n", func(s *fakerelease.NestboxSite) {
		s.PublishInfo(releases.Info{Version: oldVersion, MinimumCompatible: taggedVersion, ConvertsFrom: oldVersion, Reads: map[string]int{"database": 1},
			Files: map[string]string{runtime.GOOS + "-" + runtime.GOARCH: fakerelease.Asset()}}, b)
	})
	keeper := m.systemServicePID()
	if !eventually(func() bool {
		l, _ := os.Readlink(m.data("bin", "nestbox"))
		return l == m.data("versions", "nestbox", oldVersion, "nestbox")
	}) {
		t.Fatalf("bin/nestbox never moved\n%s\n%s", m.logLines("keeper.", "selfupdate", "warden."), m.systemServiceOutput())
	}
	if info, err := proc.System().Get(keeper); err != nil || m.systemServicePID() != keeper || !runsVersion(info, oldVersion) {
		t.Errorf("the keeper %d runs %q (%v)", keeper, info.Exe, err)
	}
	if v := m.nestboxVersion(); v != oldVersion {
		t.Errorf("the warden is of %s", v)
	}
	m.waitEntry("online", isOnline)
	var started []string
	for _, r := range m.services(records) {
		started = append(started, servicePlugin(r))
	}
	// On a slow host the update can come before the first service starts,
	// which then starts with the new plugin at once.
	if want := []string{taggedVersion, oldVersion, oldVersion}; !slices.Equal(started, want) && !slices.Equal(started, want[1:]) {
		t.Errorf("the services started with the plugins of %q", started)
	}
	// The setting on the free disk space takes effect a moment after the
	// start, so a computer with little of it has that one event.
	r := m.command("events", "--all", "--json")
	var l struct {
		Events []struct {
			Code string `json:"code"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &l); r.code != 0 || err != nil {
		t.Fatalf("events: %s (%v)", r, err)
	}
	for _, e := range l.Events {
		if e.Code != "disk_low" {
			t.Errorf("an event of the update: %s", r)
		}
	}
	m.stopSystemService()
}

// The released version cannot work as the warden (it never says hello):
// after its failed trial the previous version runs again, the service never
// stopped, and an event says so.
func TestAFailedUpdateRollsBackWithAnEventAndServicesOnline(t *testing.T) {
	scenario(t)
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
		t.Fatalf("no rollback event\n%s\n%s", m.systemServiceOutput(), m.logLines("keeper.", "selfupdate", "warden.", "launch", "online"))
	}
	if v := m.nestboxVersion(); v != oldVersion {
		t.Fatalf("version %q after the rollback", v)
	}
	if !alive(first[0].PID) || len(m.services(records)) != 1 {
		t.Fatalf("the service stopped: runs %+v", m.services(records))
	}
	m.waitEntry("online", isOnline)
	m.stopSystemService()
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
