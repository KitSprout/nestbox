package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/extensions"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/online"
)

// starts is the program's own way to a service's start: the modules that build the
// launch specs, with a login shell and a Claude Code of the test's.
type starts struct {
	more []core.Module // more modules that run

	*coretest.Harness
	t      *testing.T
	c      core.Core
	claude string // "" for none
	env    []string
	reads  int
	shell  time.Duration // how long the login shell takes
	// unknown: what the Claude Code version can do is being found out.
	unknown bool
	none    bool // no Claude Code is there
}

func (s *starts) Name() string       { return "starts" }
func (s *starts) Declare(*decl.Decl) {}
func (s *starts) Start(c core.Core) error {
	s.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = s.claude, "/p/"+folder
	}))
	c.Contribute(core.CapabilityReader(func(_, name string) (claudecheck.Finding, bool) {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, !s.unknown
	}))
	return nil
}

// takes is how long the login shell takes.
func (s *starts) takes(name string) time.Duration {
	if strings.HasSuffix(name, "launch.login_shell") {
		return s.shell
	}
	return 0
}

// pinger installs an extension with a service.
func (s *starts) pinger(lay layout.Layout) {
	dir := filepath.Join(lay.Home, "pinger")
	writeText(s.t, filepath.Join(dir, manifest.File), extdir.Head("pinger", "1.0.0", "b")+`, "service": {"run": ["sh", "./run.sh"]}}`)
	writeText(s.t, filepath.Join(dir, "run.sh"), "sleep 1000\n")
	if err := coretest.SaveExtension(lay, "pinger", extension.Record{ServiceAsked: true, Source: extension.Source{Kind: extension.FromFolder, Address: dir}}); err != nil {
		s.t.Fatal(err)
	}
}

func newStarts(t *testing.T, s *starts, folders ...string) *starts {
	t.Helper()
	s.t = t
	s.env = append([]string{"PATH=/bin", "HOME=/home/you", "EDITOR=vi"}, s.env...)
	s.Harness = coretest.New(t, coretest.Options{Folders: folders,
		WorkerTakes: s.takes, Before: s.pinger}, s,
		launch.New(launch.WithLoginShell(func(context.Context, string) ([]string, error) { s.reads++; return s.env, nil })),
		online.New(online.WithProbe(func(context.Context, string) error { return nil })), extensions.New())
	return s
}

// shows is what is shown of each service: a folder's state with its reason, the
// extension's in nestbox extensions.
func (s *starts) shows() map[string]string {
	out := map[string]string{}
	for _, f := range s.c.Facts().Folders() {
		v := s.c.Facts().Online(ipc.Folder(f))
		out[f] = v.State + " " + v.Reason
	}
	var l extension.Listing
	s.Decode(s.Call(coretest.Terminal(), true, extension.OpList, extension.ListArgs{}), &l)
	for _, e := range l.Rows {
		out["ext "+e.Name] = e.Service.State + " " + e.Service.Reason
	}
	return out
}

// variables are those of the login shell that the service has.
func (s *starts) variables(of ipc.Service) []string {
	specs, _, _ := s.Keeper.State()
	return slices.DeleteFunc(slices.Clone(specs[of].Env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "PATH" || !slices.ContainsFunc(s.env, func(x string) bool { return strings.HasPrefix(x, name+"=") })
	})
}

var pinger = ipc.Extension("pinger")

// Every kind of service waits for the one read of the login shell, says so, and
// starts with what it gave.
func TestEveryServiceWaitsForTheOneReadOfTheLoginShellAndSaysSo(t *testing.T) {
	s := newStarts(t, &starts{claude: "/c/claude", shell: 9 * time.Second}, "docs", "web")
	s.Advance(8 * time.Second)
	want := map[string]string{"entry": "starting waiting_environment", "docs": "starting waiting_environment", "web": "starting waiting_environment",
		"ext pinger": "starting waiting_environment"}
	for name, got := range s.shows() {
		if got != want[name] {
			t.Errorf("%s shows %q while the login shell is read", name, got)
		}
		delete(want, name)
	}
	if len(want) != 0 || len(s.Keeper.Services()) != 0 {
		t.Fatalf("not shown: %v; running %+v", want, s.Keeper.Services())
	}
	s.Advance(2 * time.Second)
	services := []ipc.Service{ipc.Folder("entry"), ipc.Folder("docs"), ipc.Folder("web"), pinger}
	pids := map[ipc.Service]int{}
	for _, of := range services {
		pids[of] = s.Keeper.PIDOf(of)
		if got := s.variables(of); pids[of] == 0 || !slices.Equal(got, []string{"EDITOR=vi", "HOME=/home/you"}) {
			t.Errorf("%+v runs as %d with %v", of, pids[of], got)
		}
		if why := s.c.Facts().WaitsFor(of); why != "" {
			t.Errorf("%+v still waits: %s", of, why)
		}
	}
	if got := s.shows()["ext pinger"]; got != "running " {
		t.Errorf("the extension shows %q", got)
	}
	if s.reads != 1 {
		t.Errorf("the login shell was read %d times", s.reads)
	}
	// A variable more, and a folder that starts with it: nothing else is restarted.
	s.env = append(s.env, "NEW=1")
	s.Advance(5 * time.Minute)
	s.SetEnabled("docs", false)
	s.Settle()
	s.SetEnabled("docs", true)
	s.Advance(time.Minute)
	if got := s.variables(ipc.Folder("docs")); !slices.Contains(got, "NEW=1") || s.Keeper.PIDOf(ipc.Folder("docs")) == 0 {
		t.Errorf("the folder started with %v", got)
	}
	for _, of := range services {
		if got := s.Keeper.PIDOf(of); of.Name != "docs" && got != pids[of] {
			t.Errorf("%+v was restarted: %d, was %d", of, got, pids[of])
		}
	}
}

// An extension's service needs no Claude Code; its environment has nothing of what
// is for one, nor for a session's tools.
func TestAnExtensionsServiceRunsOnAHostWithoutClaudeCode(t *testing.T) {
	s := newStarts(t, &starts{}, "web")
	if s.Keeper.PIDOf(pinger) == 0 {
		t.Fatalf("it does not run; shown are %v", s.shows())
	}
	if got := s.shows()["web"]; got != "needs_action claude_unavailable" {
		t.Errorf("the folder shows %q", got)
	}
	specs, _, _ := s.Keeper.State()
	for _, kv := range specs[pinger].Env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "NESTBOX_ROLE", "NESTBOX_SERVICE_SETTINGS", "CLAUDE_CODE_PLUGIN_DIRS", "DISABLE_AUTOUPDATER", "DISABLE_UPDATES", "FORCE_AUTOUPDATE_PLUGINS":
			t.Errorf("it has %s", kv)
		}
	}
	// The folder's starts once there is one, though nobody tells of it.
	s.claude = "/c/claude"
	pid := s.Keeper.PIDOf(pinger)
	s.Advance(31 * time.Second)
	if s.Keeper.PIDOf(ipc.Folder("web")) == 0 || s.Keeper.PIDOf(pinger) != pid {
		t.Errorf("the folder runs as %d, the extension as %d, was %d", s.Keeper.PIDOf(ipc.Folder("web")), s.Keeper.PIDOf(pinger), pid)
	}
}

// A settings file that nobody confirmed and that does not read gives no settings:
// the services go on with what the keeper holds, and nothing is built from the
// defaults.
func TestWithNoSettingsInForceTheKeeperKeepsWhatItHolds(t *testing.T) {
	s := newStarts(t, &starts{claude: "/c/claude"}, "web")
	pids := [2]int{s.Keeper.PID("web"), s.Keeper.PIDOf(pinger)}
	if err := os.MkdirAll(filepath.Dir(s.Layout.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	writeText(t, s.Layout.HostSettings(), "schema = [")
	sent := len(s.Keeper.Sent(ipc.TypeSetState))
	s.Restart()
	if _, err := s.c.SettingsFiles().Reload(); err == nil {
		t.Fatal("the file reads")
	}
	s.claude = "/c/other"
	s.c.Services().InvalidateSpecs()
	s.c.Publish(facts.SetEnviron([]string{"PATH=/none"}))
	s.Advance(2 * time.Minute)
	if n := len(s.Keeper.Sent(ipc.TypeSetState)) - sent; n > 1 || s.Keeper.PID("web") != pids[0] || s.Keeper.PIDOf(pinger) != pids[1] {
		t.Fatalf("%d desired states were sent; the services run as %d and %d, were %v", n, s.Keeper.PID("web"), s.Keeper.PIDOf(pinger), pids)
	}
}

// The program comes with another PATH: the login shell is read again for it, less
// and less often, and not at all for a service that nothing can start now.
func TestTheLoginShellIsReadAgainOnlyWhereThatMayHelp(t *testing.T) {
	s := newStarts(t, &starts{}, "web")
	s.Advance(time.Hour)
	if s.reads != 1 {
		t.Errorf("without a Claude Code it was read %d times", s.reads)
	}
	s = newStarts(t, &starts{claude: "/c/claude", env: []string{"PATH=/none"}}, "docs", "web")
	s.SetEnabled("docs", false)
	s.Advance(time.Hour)
	if s.reads < 5 || s.reads > 16 {
		t.Errorf("in an hour that its program was not found it was read %d times", s.reads)
	}
	if s.Keeper.PIDOf(pinger) != 0 || s.shows()["ext pinger"] != "starting waiting_preparation" {
		t.Fatalf("the extension runs as %d and shows %q", s.Keeper.PIDOf(pinger), s.shows()["ext pinger"])
	}
	web := s.Keeper.PID("web")
	s.env = []string{"PATH=/bin"}
	s.Advance(6 * time.Minute)
	if s.Keeper.PIDOf(pinger) == 0 || s.Keeper.PID("web") != web {
		t.Errorf("the extension runs as %d, the folder as %d, was %d", s.Keeper.PIDOf(pinger), s.Keeper.PID("web"), web)
	}
	reads := s.reads
	s.Advance(time.Hour)
	if s.reads != reads {
		t.Errorf("with all running it was read %d times more", s.reads-reads)
	}
}

// Which variables are kept from services is not known without the settings.
func TestWithNoSettingsInForceNoEnvironmentIsGiven(t *testing.T) {
	s := newStarts(t, &starts{claude: "/c/claude"}, "web")
	writeText(t, s.Layout.HostSettings(), "schema = [")
	s.shell = 5 * time.Second
	s.Restart()
	_, _ = s.c.SettingsFiles().Reload()
	s.Advance(time.Minute)
	if env, ok := s.c.Facts().Environ(); ok {
		t.Fatalf("given: %v", env)
	}
	writeText(t, s.Layout.HostSettings(), "schema = 2\n[env]\nexclude = [\"EDITOR\"]\n")
	if _, err := s.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	s.Settle()
	if env, ok := s.c.Facts().Environ(); !ok || slices.Contains(env, "EDITOR=vi") {
		t.Errorf("with settings: %v", env)
	}
}
