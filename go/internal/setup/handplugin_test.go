package setup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/ccsettings"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/records"
)

// withPlugin is an installed host whose sessions opened by hand have nestbox's plugin.
func withPlugin(t *testing.T) *host {
	t.Helper()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.claude.settings = m.lay.UserSettings()
	writeJSON(t, m.lay.UserSettings(), map[string]any{"model": "opus",
		"extraKnownMarketplaces": map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": m.lay.PluginMarket()}}},
		"enabledPlugins":         map[string]any{"nestbox@nestbox-local": true, "other@market": true}})
	return m
}

func (m *host) handState() ccsettings.HandPlugin {
	m.t.Helper()
	s, err := ccsettings.ReadHandPlugin(m.lay.UserSettings(), m.lay.PluginMarket())
	if err != nil {
		m.t.Fatal(err)
	}
	return s
}

var takenOut = []string{"uninstall nestbox@nestbox-local", "marketplace remove nestbox-local"}

const askedByHand = `Without nestbox its tools answer with an error in sessions opened by hand, until it is installed again.
Also remove nestbox's tools from sessions opened by hand? [y/N] `

// Uninstall asks before it takes the plugin out of sessions opened by hand, and does it
// before anything of nestbox goes. A purge deletes what the plugin runs: it takes it out
// without a question, and says so before the first one. Nothing else in the user's
// settings is touched.
//
//gate:slow installs in the test, recording and fsyncing their steps
func TestUninstallAsksWhetherNestboxsToolsGoFromSessionsOpenedByHand(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		purge   bool
		answers []string
		off     bool // turned off by the user before
		asks    bool
		ran     []string
	}{
		{"answered no", false, []string{"y", "n"}, false, true, nil},
		{"answered yes", false, []string{"y", "y"}, false, true, takenOut},
		{"not answered", false, []string{"y"}, false, true, nil},
		{"turned off", false, []string{"y"}, true, false, nil},
		{"the marketplace alone is left", false, []string{"y"}, false, false, takenOut[1:]},
		{"the marketplace alone, answered no", false, []string{"n"}, false, false, nil},
		{"a purge", true, []string{"y"}, false, false, takenOut},
		{"a purge, turned off", true, []string{"y"}, true, false, takenOut},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := withPlugin(t)
			if c.off {
				if err := m.claude.Plugin(context.Background(), "disable", "nestbox@nestbox-local"); err != nil {
					t.Fatal(err)
				}
				m.claude.plugins = nil
			}
			alone := strings.HasPrefix(c.name, "the marketplace alone")
			if alone {
				if err := m.claude.Plugin(context.Background(), "uninstall", "nestbox@nestbox-local"); err != nil {
					t.Fatal(err)
				}
				m.claude.plugins = nil
			}
			was := m.handState()
			m.claude.onPlugin = func(...string) {
				if !hostswitch.FileExists(m.lay.Bin()) || !m.sh.loaded {
					t.Error("nestbox was gone before the plugin")
				}
			}
			out, err := m.uninstall(config.UninstallOptions{Purge: c.purge}, c.answers...)
			if err != nil || strings.Contains(out, askedByHand) != c.asks {
				t.Fatalf("%v\n%s", err, out)
			}
			if says := strings.Contains(out, "and its system service, removes nestbox's tools from sessions opened by hand, and deletes "); says != c.purge {
				t.Errorf("the statement says it: %v\n%s", says, out)
			}
			if says := strings.Contains(out, ", and removes nestbox's marketplace from your Claude Code settings.\n"); says != alone {
				t.Errorf("the statement says the marketplace: %v\n%s", says, out)
			}
			if !slices.Equal(m.claude.plugins, c.ran) {
				t.Errorf("ran %q", m.claude.plugins)
			}
			if s := m.handState(); c.ran != nil && s.Any() || c.ran == nil && !s.Same(was) {
				t.Errorf("the settings say %+v", s)
			}
			if b, _ := os.ReadFile(m.lay.UserSettings()); !strings.Contains(string(b), `"other@market": true`) && !strings.Contains(string(b), `"other@market":true`) || !strings.Contains(string(b), "opus") {
				t.Errorf("the settings are\n%s", b)
			}
		})
	}
}

// Ctrl+C between the two commands does not leave half of the plugin in the settings.
func TestAnUninstallCutOffTakesThePluginOutWhole(t *testing.T) {
	t.Parallel()
	m := withPlugin(t)
	ctx, cancel := context.WithCancel(context.Background())
	m.claude.onPlugin = func(...string) { cancel() }
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Removal: &config.UninstallOptions{}}, rec: records.Table{Clk: m.cfg.Clock}}
	done, err := st.openRecords(false)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err := st.removeHandPlugin(ctx); err != nil || m.handState().Any() || !slices.Equal(m.claude.plugins, takenOut) {
		t.Errorf("%v, ran %q, left %+v", err, m.claude.plugins, m.handState())
	}
}

// What a removal leaves of the plugin in the user's settings can no longer be taken away
// by nestbox: the command that does it is named, and the rest is done.
func TestAnUninstallThatCannotTakeThePluginOutNamesTheCommand(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		m := withPlugin(t)
		m.claude.pluginErr = errors.New("refused")
		out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y", "y")
		if err == nil || !strings.HasSuffix(err.Error(), "; the rest was done; run 'claude plugin marketplace remove nestbox-local' to finish it") || purge && hostswitch.FileExists(m.lay.Data) || m.sh.loaded {
			t.Errorf("purge %v: %v\n%s", purge, err, out)
		}
	}
}

// User settings that cannot be read do not say whether the plugin is on: the command
// that takes it out is named.
func TestAnUninstallBesideUserSettingsThatCannotBeReadNamesTheCommand(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		if err := os.MkdirAll(filepath.Dir(m.lay.UserSettings()), 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(m.lay.UserSettings(), "{not json")
		out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y")
		if err != nil || purge && hostswitch.FileExists(m.lay.Data) || !strings.Contains(out, "cannot be read") || strings.Contains(out, "Also remove") ||
			!strings.Contains(out, "so nestbox's tools may stay in sessions opened by hand; run 'claude plugin marketplace remove nestbox-local' to remove them\n") {
			t.Errorf("purge %v: %v\n%s", purge, err, out)
		}
	}
}

// Updates of Claude Code take the one that install recorded off the disk: the plugin is
// taken out with the newest that is there.
func TestAnUninstallAfterUpdatesOfClaudeCodeTakesThePluginOut(t *testing.T) {
	t.Parallel()
	m := withPlugin(t)
	entries, err := os.ReadDir(m.lay.ClaudeVersions())
	if err != nil || len(entries) == 0 {
		t.Fatalf("%v %v", entries, err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(m.lay.ClaudeVersions(), e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"9.9.8", "9.10.1"} {
		if err := os.MkdirAll(filepath.Dir(m.lay.ClaudeExe(v)), 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(m.lay.ClaudeExe(v), "claude")
	}
	out, err := m.uninstall(config.UninstallOptions{}, "y", "y")
	if err != nil || m.handState().Any() || m.claude.exe != m.lay.ClaudeExe("9.10.1") {
		t.Errorf("%v, with %s\n%s", err, m.claude.exe, out)
	}
}

// A marketplace that leads to another nestbox is that one's, its plugin too: an uninstall
// asks nothing about it and leaves both as they are, a purge as well, and says so.
//
//gate:slow installs in every case, each recording its steps
func TestAnUninstallLeavesThePluginOfAnotherInstall(t *testing.T) {
	t.Parallel()
	for name, plugins := range map[string]map[string]any{"on": {"nestbox@nestbox-local": true}, "off": {"nestbox@nestbox-local": false}, "the marketplace alone": {}} {
		for _, purge := range []bool{false, true} {
			m := withPlugin(t)
			theirs := filepath.Join(m.home, "trial", "nestbox", "plugin-market")
			writeJSON(t, m.lay.UserSettings(), map[string]any{"enabledPlugins": plugins,
				"extraKnownMarketplaces": map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": theirs}}}})
			was := readText(t, m.lay.UserSettings())
			out, err := m.uninstall(config.UninstallOptions{Purge: purge}, "y")
			if err != nil || strings.Contains(out, askedByHand) || strings.Contains(out, "sessions opened by hand") || strings.Contains(out, "removes nestbox's marketplace") {
				t.Errorf("%s, purge %v: %v\n%s", name, purge, err, out)
			}
			if want := "Claude Code settings.\nKept: the marketplace nestbox-local in Claude Code's settings leads to another nestbox (~/trial/nestbox/plugin-market).\nContinue? [y/N] "; !strings.Contains(out, want) {
				t.Errorf("%s, purge %v: it is not said:\n%s", name, purge, out)
			}
			if len(m.claude.plugins) != 0 || readText(t, m.lay.UserSettings()) != was {
				t.Errorf("%s, purge %v: ran %q, the settings are\n%s", name, purge, m.claude.plugins, readText(t, m.lay.UserSettings()))
			}
		}
	}
}

// Another install that turns its plugin on while the question stands keeps it.
//
//gate:slow installs twice, each recording its steps
func TestAPluginThatBecomesAnotherInstallsMeanwhileStays(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		m := withPlugin(t)
		theirs := map[string]any{"enabledPlugins": map[string]any{"nestbox@nestbox-local": true},
			"extraKnownMarketplaces": map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": "/other/plugin-market"}}}}
		cfg := m.cfg
		cfg.Terminal, cfg.In = true, &answersThen{lines: []string{"y\n", "y\n"}, last: func() { writeJSON(t, m.lay.UserSettings(), theirs) }}
		if err := Uninstall(context.Background(), cfg, config.UninstallOptions{Purge: purge}); err != nil {
			t.Errorf("purge %v: %v", purge, err)
		}
		if s := m.handState(); s.Other != "/other/plugin-market" || !s.Enabled() || len(m.claude.plugins) != 0 {
			t.Errorf("purge %v: ran %q, left %+v", purge, m.claude.plugins, s)
		}
	}
}

// answersThen gives a line at each read, and does last before each of them.
type answersThen struct {
	lines []string
	last  func()
}

func (a *answersThen) Read(b []byte) (int, error) {
	if len(a.lines) == 0 {
		return 0, io.EOF
	}
	a.last()
	n := copy(b, a.lines[0])
	a.lines = a.lines[1:]
	return n, nil
}
