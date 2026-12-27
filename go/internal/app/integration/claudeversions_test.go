package integration

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudedist"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
)

// versionScale is the timer scale of the warden and the keeper in these
// scenarios: the 3 minutes a switched service has to come online become 18 s
// and the 30 s between judgements 3 s.
const versionScale = "0.1"

const (
	activeClaude = "2.1.330" // the version planted as verified and in use
	nextClaude   = "2.1.340"
)

// claudeSiteHost is an installed host, the system service not started, whose
// Claude Code release site is a stand-in. The stand-in executable is what the
// site serves for nextClaude, and what is planted as the version in use;
// next shapes a service of nextClaude (every other service is the stand-in's
// registering one). Once the system service runs, the site names nextClaude as the
// latest version, but its download waits until the returned release is
// called, so the scenario has a service running on the old version first.
func claudeSiteHost(t *testing.T, next fakeclaude.Service) (m *host, records string, release func()) {
	t.Helper()
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true},
		Versions: map[string]fakeclaude.Service{nextClaude: next}},
		"NESTBOX_TEST_KEEPER_TIMER_SCALE="+versionScale, "NESTBOX_TEST_WARDEN_TIMER_SCALE="+versionScale)
	site, plat := claudeSite(t, m)
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	site.SetChannel("latest", nextClaude)
	return m, records, site.Hold("/" + nextClaude + "/" + plat + "/claude")
}

// claudeSite gives the host, whose system service was not started yet, a
// stand-in Claude Code release site that has the stand-in executable as
// nextClaude, which no channel names yet. plat is the platform it is for.
func claudeSite(t *testing.T, m *host) (site *fakerelease.ClaudeSite, plat string) {
	t.Helper()
	site = fakerelease.NewClaude(t)
	plat, err := claudedist.Platform()
	switch {
	case err == nil:
	case !slices.Contains([]string{"darwin", "linux"}, runtime.GOOS) || !slices.Contains([]string{"arm64", "amd64"}, runtime.GOARCH):
		t.Skipf("no Claude Code release for %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	default:
		t.Fatal(err)
	}
	exeBytes, err := os.ReadFile(fakeClaude)
	if err != nil {
		t.Fatal(err)
	}
	site.AddVersion(t, nextClaude, plat, exeBytes)
	keyFile := filepath.Join(t.TempDir(), "claude-key.asc")
	if err := os.WriteFile(keyFile, fakerelease.ArmoredPublicKey(t, site.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	m.extraEnv = append(m.extraEnv, "NESTBOX_TEST_CLAUDE_SITE="+site.URL, "NESTBOX_TEST_CLAUDE_KEY_FILE="+keyFile,
		"NESTBOX_TEST_CLAUDE_FINGERPRINT="+fakerelease.Fingerprint(site.Key))
	// The warden runs the downloaded copy to verify it with its own
	// environment; the services get the login shell's, here a profile in the
	// temporary home.
	ctlPath := filepath.Join(m.home, "claude", "control.json")
	m.extraEnv = append(m.extraEnv, fakeclaude.EnvControlPassed+"="+ctlPath, "SHELL=/bin/sh")
	profile := "export " + fakeclaude.EnvControl + "='" + ctlPath + "'\n"
	if err := os.WriteFile(filepath.Join(m.home, ".profile"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	return site, plat
}

// entryVersion is the Claude Code version the entry's service runs, as the
// status document shows it.
func entryVersion(doc map[string]any) string {
	v, _ := entry(doc)["version"].(string)
	return v
}

func (m *host) waitEntryVersion(want string) {
	m.t.Helper()
	var last string
	if !eventually(func() bool {
		doc, _, ok := m.statusJSON()
		last = entryVersion(doc)
		return ok && last == want
	}) {
		m.t.Fatalf("the entry never ran %s; it runs %q\n%s", want, last, m.logLines("claudever"))
	}
}

// A new Claude Code version is released while a service runs: it is
// downloaded and verified, the idle service switches to it, and it comes
// online and stays there.
func TestAVersionSwitchWithAServiceRunning(t *testing.T) {
	scenario(t)
	m, records, release := claudeSiteHost(t, fakeclaude.Service{Register: true})
	m.startSystemService()
	m.waitEntry("online", isOnline)
	first := m.services(records)
	release()
	m.waitEntryVersion(nextClaude)
	m.waitEntry("online on the new version", isOnline)
	runs := m.services(records)
	if len(first) != 1 || len(runs) != 2 || runs[0].PID != first[0].PID {
		t.Fatalf("the switch made no new service run: %+v", runs)
	}
	if ev := m.command("events", "--all", "--json"); strings.Contains(ev.stdout, "version_rolled_back") {
		t.Fatalf("a rollback event after a good switch\n%s", ev.stdout)
	}
	m.stopSystemService()
}

// The new version's service never comes online: the entry goes back to the
// version before, comes online there, and an event says so.
func TestASwitchToAVersionThatNeverComesOnlineIsRolledBack(t *testing.T) {
	scenario(t)
	m, records, release := claudeSiteHost(t, fakeclaude.Service{Unregistered: true})
	m.startSystemService()
	m.waitEntry("online", isOnline)
	release()
	if !eventually(func() bool {
		r := m.command("events", "--all", "--json")
		return r.code == 0 && strings.Contains(r.stdout, "version_rolled_back")
	}) {
		t.Fatalf("no rollback event\n%s", m.logLines("claudever"))
	}
	m.waitEntryVersion(activeClaude)
	m.waitEntry("online again", isOnline)
	if runs := m.services(records); len(runs) < 3 {
		t.Fatalf("expected the old, the new and the old service again: %+v", runs)
	}
	m.stopSystemService()
}

// A first install downloads Claude Code after it started the system
// service, so the warden's first sweep of the versions folder runs while the
// download writes there: the sweep leaves that folder, and the install puts
// its version in place.
func TestAFirstInstallsDownloadOutlastsTheWardensFirstSweep(t *testing.T) {
	scenario(t)
	b := under
	m := newHost(t, under)
	site := fakerelease.NewClaude(t)
	plat, err := claudedist.Platform()
	if err != nil {
		t.Skipf("no Claude Code release for %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}
	site.AddVersion(t, nextClaude, plat, []byte("#!/bin/sh\necho "+nextClaude+"\n"))
	// The installer's download, as install's step makes it in its own
	// process, waits until it is released.
	src, err := claudedist.New(site.Config(t, b.layout(m.home), plat, realClock, nil))
	if err != nil {
		t.Fatal(err)
	}
	man, err := src.Manifest(context.Background(), nextClaude)
	if err != nil {
		t.Fatal(err)
	}
	release := site.Hold("/" + nextClaude + "/" + plat + "/claude")
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() {
		_, err := src.Install(context.Background(), man)
		done <- err
	}()
	if !eventually(func() bool {
		_, err := os.Stat(m.data("versions", "claude", nextClaude+".partial"))
		return err == nil
	}) {
		t.Fatal("the download never began")
	}
	m.startSystemService()
	if !eventually(func() bool { return strings.Contains(m.logLines("resources.sweep"), "the sweep ran") }) {
		t.Fatalf("the warden never swept\n%s", m.logLines("sweep"))
	}
	m.waitStatus()
	release()
	if err := <-done; err != nil {
		t.Fatalf("the install: %v\n%s", err, m.logLines("claudever"))
	}
	if _, err := os.Stat(m.data("versions", "claude", nextClaude, "claude")); err != nil {
		t.Fatal(err)
	}
	m.stopSystemService()
}
