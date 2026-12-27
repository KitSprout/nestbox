package setup

import (
	"bytes"
	"context"
	"errors"
	"nestbox/internal/ccsettings"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

// handPlugin runs nestbox plugin full or off with the lines as the user's
// input, in a terminal unless noTTY.
func (m *host) handPlugin(on, noTTY bool, lines ...string) (string, error) {
	m.t.Helper()
	cfg := m.cfg
	cfg.Terminal = !noTTY
	cfg.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var out, warn bytes.Buffer
	cfg.Out, cfg.Err = &out, &warn
	err := HandPlugin(context.Background(), cfg, on)
	return out.String() + warn.String(), err
}

// Turning the plugin on runs Claude Code's own commands after a yes, with
// the marketplace's fixed path, and its state is read back from Claude Code's
// user settings; off removes the marketplace. Nothing is written without the
// yes or without a terminal.
//
//gate:slow an install in the test, recording and fsyncing its steps
func TestThePluginInSessionsOpenedByHandIsTurnedOnAndOffByClaudeCodesOwnCommands(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.claude.settings = m.lay.UserSettings()
	var marketAt []string
	m.cfg.WriteMarket = func(_ layout.Layout, v string) error { marketAt = append(marketAt, v); return nil }
	if out, err := m.handPlugin(true, true); !errors.Is(err, ErrNoTerminal) || len(m.claude.plugins) != 0 {
		t.Fatalf("without a terminal: %v\n%s", err, out)
	}
	if out, err := m.handPlugin(true, false, "n"); err != nil || !strings.Contains(out, "Not changed.") || len(m.claude.plugins) != 0 {
		t.Fatalf("answered no: %v %v\n%s", err, m.claude.plugins, out)
	}
	out, err := m.handPlugin(true, false, "y")
	want := []string{"marketplace add " + m.lay.PluginMarket(), "install nestbox@nestbox-local"}
	if err != nil || strings.Join(m.claude.plugins, "; ") != strings.Join(want, "; ") || !strings.Contains(out, "claude plugin install nestbox@nestbox-local") {
		t.Fatalf("on: %v %v\n%s", err, m.claude.plugins, out)
	}
	if strings.Join(marketAt, ",") != "1.0.0" {
		t.Fatalf("the marketplace was written for %v", marketAt)
	}
	if s, _ := ccsettings.ReadHandPlugin(m.lay.UserSettings()); s.Value() != "full" || !s.Registered {
		t.Fatalf("read back: %+v", s)
	}
	m.claude.plugins = nil
	if out, err := m.handPlugin(true, false); err != nil || len(m.claude.plugins) != 0 || !strings.Contains(out, "already") {
		t.Fatalf("on again: %v\n%s", err, out)
	}
	if _, err := m.handPlugin(false, false, "y"); err != nil || strings.Join(m.claude.plugins, "; ") != "marketplace remove nestbox-local" {
		t.Fatalf("off: %v %v", err, m.claude.plugins)
	}
	if s, _ := ccsettings.ReadHandPlugin(m.lay.UserSettings()); s.Value() != "off" || s.Registered {
		t.Fatalf("read back after off: %+v", s)
	}
}

// Uninstall asks before it takes the plugin out of sessions opened by hand,
// and does it before anything of nestbox goes. A purge deletes what the plugin
// runs: it takes it out without a question, and says so before the first one.
//
//gate:slow installs in the test, recording and fsyncing their steps
func TestUninstallAsksWhetherSessionsOpenedByHandStopLoadingThePlugin(t *testing.T) {
	t.Parallel()
	for _, yes := range []bool{false, true} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		m.claude.settings = m.lay.UserSettings()
		if _, err := m.handPlugin(true, false, "y"); err != nil {
			t.Fatal(err)
		}
		m.claude.plugins = nil
		answer := map[bool]string{false: "n", true: "y"}[yes]
		out, err := m.uninstall(UninstallOptions{}, "y", answer)
		if err != nil || !strings.Contains(out, "its tools and hooks then fail in every such session") {
			t.Fatalf("%v: %v\n%s", yes, err, out)
		}
		if s, _ := ccsettings.ReadHandPlugin(m.lay.UserSettings()); s.On == yes || (len(m.claude.plugins) == 1) != yes {
			t.Fatalf("answered %v: %+v %v", yes, s, m.claude.plugins)
		}
	}
	for _, on := range []bool{true, false} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		m.claude.settings = m.lay.UserSettings()
		if on {
			if _, err := m.handPlugin(true, false, "y"); err != nil {
				t.Fatal(err)
			}
		}
		m.claude.plugins = nil
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		says := strings.Contains(out, "removes the nestbox command and its system service, turns nestbox's plugin off in the sessions you open yourself, and deletes ")
		if err != nil || strings.Count(out, "[y/N]") != 1 || says != on {
			t.Errorf("--purge, on %v: %v\n%s", on, err, out)
		}
		if s, _ := ccsettings.ReadHandPlugin(m.lay.UserSettings()); s.On || (len(m.claude.plugins) == 1) != on {
			t.Errorf("--purge, on %v: %+v %v", on, s, m.claude.plugins)
		}
	}
}

// A marketplace Claude Code knows already is not added again; a plugin
// installed and turned off is turned on; a command that fails says so and the
// rest is not run.
//
//gate:slow an install in the test, recording and fsyncing its steps
func TestPluginFullTakesClaudeCodesStateAsItIs(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.claude.settings = m.lay.UserSettings()
	market := map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": m.lay.PluginMarket()}}}
	for _, c := range []struct {
		enabled map[string]any
		want    string
	}{
		{nil, "install nestbox@nestbox-local"},
		{map[string]any{"nestbox@nestbox-local": false}, "enable nestbox@nestbox-local"},
	} {
		doc := map[string]any{"extraKnownMarketplaces": market}
		if c.enabled != nil {
			doc["enabledPlugins"] = c.enabled
		}
		writeJSON(t, m.lay.UserSettings(), doc)
		m.claude.plugins = nil
		if out, err := m.handPlugin(true, false, "y"); err != nil || strings.Join(m.claude.plugins, "; ") != c.want {
			t.Fatalf("%s: %v %v\n%s", c.want, err, m.claude.plugins, out)
		}
		if s, _ := ccsettings.ReadHandPlugin(m.lay.UserSettings()); !s.On {
			t.Fatalf("%s: not on: %+v", c.want, s)
		}
	}
	writeJSON(t, m.lay.UserSettings(), map[string]any{})
	m.claude.plugins, m.claude.pluginErr = nil, errors.New("claude plugin marketplace add exited 1: refused")
	if _, err := m.handPlugin(true, false, "y"); err == nil || !strings.Contains(err.Error(), "refused") || len(m.claude.plugins) != 1 {
		t.Fatalf("a failing command: %v %v", err, m.claude.plugins)
	}
}

// What a purge leaves of the plugin in the user's settings can no longer be
// taken away by nestbox: the command that does it is named.
func TestAPurgeThatCannotTurnThePluginOffNamesTheCommand(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.claude.settings = m.lay.UserSettings()
	if _, err := m.handPlugin(true, false, "y"); err != nil {
		t.Fatal(err)
	}
	m.claude.pluginErr = errors.New("refused")
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err == nil || !strings.HasSuffix(err.Error(), "; the rest was done; run 'claude plugin marketplace remove nestbox-local' to finish it") || fileExists(m.lay.Data) {
		t.Errorf("%v\n%s", err, out)
	}
}

// User settings that cannot be read do not say whether the plugin is on: a purge
// names the command that turns it off.
func TestAPurgeBesideUserSettingsThatCannotBeReadNamesTheCommand(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	if err := os.MkdirAll(filepath.Dir(m.lay.UserSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.UserSettings(), "{not json")
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || fileExists(m.lay.Data) || !strings.Contains(out, "cannot be read") ||
		!strings.Contains(out, "so nestbox's plugin may stay on in the sessions you open yourself; run 'claude plugin marketplace remove nestbox-local' to turn it off\n") {
		t.Errorf("%v\n%s", err, out)
	}
}
