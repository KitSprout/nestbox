package setup

import (
	"context"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/layout"
	"nestbox/internal/sysservice"
)

// A new host is one install and one login: the login is asked once, the
// host entry comes online, and no folder is designated.
func TestANewHostIsOneInstallAndOneLoginWithNoFolderDesignated(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.claude.statuses = []claudecli.Auth{loggedOut, loggedIn}
	m.claude.session = &stubLogin{url: "https://claude.ai/login?x=1"}
	m.in.WriteString("code-1\n")
	m.mustRun()
	if got := m.claude.session.codes; len(got) != 1 {
		t.Fatalf("the login was asked %d times: %q", len(got), got)
	}
	if _, ok := m.rows("")[rowSetupComplete]; !ok {
		t.Fatalf("setup is not complete: %v", m.rows(""))
	}
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, ")
	if b, err := os.ReadFile(m.lay.FolderSettings()); err == nil && strings.Contains(string(b), "[[folder]]") {
		t.Fatalf("install designated a folder:\n%s", b)
	}
	// A second run asks for nothing more.
	m.claude.session.codes = nil
	m.mustRun()
	if len(m.claude.session.codes) != 0 {
		t.Error("a second run asked for the login again")
	}
}

// Install is the same in every supported environment: it reaches the
// environment only through the system service manager, to install the
// start-at-boot definition and start it. Every environment's run records the
// same steps; the system service is installed once in each.
//
//gate:slow three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestInstallRunsTheSameStepsInEveryEnvironmentAndReachesItOnlyThroughTheSystemServiceManager(t *testing.T) {
	t.Parallel()
	var base []string
	for i, env := range []layout.Env{layout.Linux, layout.MacOS, layout.Unraid} {
		m := newHost(t, env)
		fake := &sysservice.Fake{}
		m.cfg.Platform = fakePlatform{fake}
		m.mustRun()
		var names []string
		for k := range m.rows("") {
			if k == sysservice.SpecRow || strings.HasPrefix(k, "answer.") || strings.Contains(k, "boot_service") {
				continue
			}
			names = append(names, k)
		}
		sort.Strings(names)
		if i == 0 {
			base = names
		} else if !slices.Equal(base, names) {
			t.Errorf("%v records other steps than linux:\n%v\n%v", env, names, base)
		}
		if n := count(fake.Calls, "install"); n != 1 {
			t.Errorf("%v: the system service was installed %d times: %v", env, n, fake.Calls)
		}
		if _, ok := m.rows("")[rowSetupComplete]; !ok {
			t.Errorf("%v: setup is not complete", env)
		}
	}
}

// fakePlatform is a system service manager that touches nothing and has no
// administrator-level boot service.
type fakePlatform struct{ *sysservice.Fake }

func (p fakePlatform) Stop(ctx context.Context) error                          { return p.Remove(ctx) }
func (p fakePlatform) Start(ctx context.Context) error                         { return p.Install(ctx, sysservice.Spec{}) }
func (fakePlatform) Reachable(context.Context) error                           { return nil }
func (fakePlatform) Supervised() bool                                          { return false }
func (fakePlatform) Files(sysservice.Spec) []sysservice.File                   { return nil }
func (fakePlatform) HasBootService() bool                                      { return false }
func (fakePlatform) BootTodo() string                                          { return "" }
func (fakePlatform) InstallBootService(context.Context, sysservice.Spec) error { return nil }
func (fakePlatform) RemoveBootService(context.Context) error                   { return nil }
func (p fakePlatform) RestartApart(ctx context.Context) error                  { return p.Restart(ctx) }
func (fakePlatform) OtherInstall(context.Context) (*sysservice.OtherInstall, error) {
	return nil, nil
}

func count(l []string, s string) int {
	n := 0
	for _, x := range l {
		if x == s {
			n++
		}
	}
	return n
}
