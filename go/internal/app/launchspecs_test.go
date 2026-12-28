package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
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
	*coretest.Harness
	t      *testing.T
	c      core.Core
	claude string // "" for none
	env    []string
	reads  int
	shell  time.Duration // how long the login shell takes
}

func (s *starts) Name() string       { return "starts" }
func (s *starts) Declare(*decl.Decl) {}
func (s *starts) Start(c core.Core) error {
	s.c = c
	keeps := true
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd, d.KeepsEnvironment = s.claude, "/p/"+folder, &keeps
	}))
	return nil
}

func newStarts(t *testing.T, s *starts, folders ...string) *starts {
	t.Helper()
	s.t = t
	s.env = append([]string{"PATH=/bin", "HOME=/home/you", "EDITOR=vi"}, s.env...)
	s.Harness = coretest.New(t, coretest.Options{Folders: folders,
		WorkerTakes: func(name string) time.Duration {
			if strings.HasSuffix(name, "launch.login_shell") {
				return s.shell
			}
			return 0
		},
		Before: func(lay layout.Layout) {
			dir := filepath.Join(lay.Home, "pinger")
			writeText(t, filepath.Join(dir, manifest.File), `{"interface": 1, "name": "pinger", "version": "1.0.0", "brief": "b", "service": {"run": ["sh", "./run.sh"]}}`)
			writeText(t, filepath.Join(dir, "run.sh"), "sleep 1000\n")
			if err := extension.Save(lay, "pinger", extension.Record{ServiceAsked: true, Source: extension.Source{Kind: extension.FromFolder, Address: dir}}); err != nil {
				t.Fatal(err)
			}
		}}, s,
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
	for _, e := range extension.ListAll(s.Layout, manifest.ThisHost("1.0.0")).Extensions {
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
