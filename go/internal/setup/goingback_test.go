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
	"time"

	"nestbox/internal/api"
	"nestbox/internal/placing"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

var copied = time.Date(2026, 12, 9, 14, 10, 0, 0, time.UTC)

// later is a host with a release site on which inPlace is in place and runs, whose data
// is of form 2; the program that is asked is that one. The release before reads form 1.
func later(t *testing.T, inPlace, before string) *publishedHost {
	t.Helper()
	p := withSite(t)
	p.places(inPlace)
	p.point(inPlace)
	p.warden.version, p.cfg.Version = inPlace, inPlace
	p.setSelf(string(p.releasedProgram(inPlace)))
	p.converted()
	if err := os.RemoveAll(p.lay.NestboxDir("1.0.0")); err != nil {
		t.Fatal(err)
	}
	p.publishes(before, before, 1)
	return p
}

// copies saves the data of version as it was before the conversion.
func (p *publishedHost) copies(version string) (set string) {
	p.t.Helper()
	set = switchlog.NewSet(copied, version)
	dir := p.lay.BackupSet(set)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		p.t.Fatal(err)
	}
	p.write(filepath.Join(dir, "host.toml"), dataBefore)
	if err := switchlog.WriteList(dir, &switchlog.List{ID: set, At: switchlog.At(copied), Versions: switchlog.Versions{Nestbox: version, Extensions: map[string]string{"notes": "1.0.0"}},
		Formats: map[string]int{"settings": 1}, Files: []switchlog.File{{Path: "config/host.toml", Stored: "host.toml", Mode: "0600"}}, Absent: []string{addedFile}}); err != nil {
		p.t.Fatal(err)
	}
	return set
}

// says answers the questions of an install at a terminal.
func (p *publishedHost) says(lines ...string) {
	p.cfg.Terminal = true
	p.cfg.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if len(lines) == 0 {
		p.cfg.In = io.MultiReader()
	}
}

const askedBack = `nestbox 1.1.0 → 1.0.0

The data goes back to the copy of 2026-12-09 14:10. Written since then and lost:
  settings, messages, events and usage records of 3 days.
Extensions that do not run on 1.0.0 (kept, with their settings and data):
  notes 1.0.0: needs interface 2
Removed since then and listed again, without its files: notes 1.0.0.
`

// Going back to a version that does not read the data puts the saved copy in its place,
// once the user has said yes to what is lost, whoever drives the switch.
func TestGoingBackPutsTheSavedCopyBackOnceItIsConfirmed(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]bool{"by the keeper": true, "by install itself": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "1.1.0", "1.0.0")
			set := p.copies("1.0.0")
			var handed *switchlog.Journal
			begin := p.warden.begin
			p.warden.begin = func() *api.Error { handed = p.journal(); return begin() }
			if !answers {
				p.cfg.Warden = &unanswering{p.warden, "1.1.0"}
			}
			asked := 0
			p.cfg.CheckExtensions = func(_ context.Context, exe string, versions map[string]string) ([]placing.Resting, error) {
				if asked++; exe != p.lay.NestboxExe("1.0.0") {
					t.Errorf("asked was %s for %v", exe, versions)
				}
				return []placing.Resting{{Extension: switchlog.Extension{Name: "notes", Version: "1.0.0", Problems: []string{"needs interface 2"}}}}, nil
			}
			p.says("y")
			_, err := p.installs("1.0.0")
			var own *outcome.Own
			if !errors.As(err, &own) {
				t.Fatalf("%v\n%s%s", err, p.out, p.warn)
			}
			if !strings.HasPrefix(p.out.String(), askedBack+"\nGo back to 1.0.0? [y/N] ") || asked != 1 {
				t.Errorf("it asked\n%s", p.out)
			}
			j := p.journal()
			if linked(p.host) != "1.0.0" || j.Kind != switchlog.KindRestore || j.Set != set || j.From != "1.1.0" || len(j.Extensions) != 1 {
				t.Errorf("the link names %s, the journal is %+v", linked(p.host), j)
			}
			if answers {
				if handed == nil || handed.Stage != switchlog.StageBackup || handed.Kind != switchlog.KindRestore {
					t.Errorf("handed on was %+v", handed)
				}
				return
			}
			p.wantData(dataBefore)
			if len(p.stages()) != 0 || fileExists(p.lay.BackupSet(set)) {
				t.Errorf("a program ran %q; the copy is still there: %v", p.stages(), fileExists(p.lay.BackupSet(set)))
			}
			if want := "Putting the saved copy of the data back for nestbox 1.0.0...\n"; !strings.Contains(p.warn.String(), want) || strings.Contains(p.warn.String(), "Copying") {
				t.Errorf("it says\n%s", p.warn)
			}
		})
	}
}

// A no, no answer and nobody there to ask all leave every file as it was.
func TestNothingIsChangedWithoutAYesToGoingBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		terminal bool
		lines    []string
		outcome  string
		code     string
		exit     int
	}{
		"no":          {true, []string{"n"}, outcome.Failed, switchlog.CodeCancelled, api.ExitError},
		"an enter":    {true, []string{""}, outcome.Failed, switchlog.CodeCancelled, api.ExitError},
		"no answer":   {true, nil, outcome.Failed, switchlog.CodeCancelled, api.ExitError},
		"no terminal": {false, []string{"y"}, outcome.NeedsConfirmation, "", api.ExitNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "1.1.0", "1.0.0")
			p.copies("1.0.0")
			before := p.everyFile()
			p.says(c.lines...)
			p.cfg.Terminal = c.terminal
			r, err := p.installs("1.0.0")
			if err == nil || r.Outcome != c.outcome || r.Code != c.code || r.Exit != c.exit || !r.CopyAt.Equal(copied) || r.From != "1.1.0" {
				t.Errorf("%v; the report is %+v", err, r)
			}
			if !strings.HasPrefix(p.out.String(), "nestbox 1.1.0 → 1.0.0\n") || strings.Contains(p.out.String(), "[y/N]") != c.terminal {
				t.Errorf("it says\n%s", p.out)
			}
			now := p.everyFile()
			for f, was := range before {
				if now[f] != was {
					t.Errorf("%s was changed", f)
				}
			}
			if linked(p.host) != "1.1.0" || !p.sh.loaded || p.sh.count("systemctl --user stop") > 0 {
				t.Errorf("the link names %s", linked(p.host))
			}
		})
	}
}

// A version that reads the data as it is, with every extension running on it, is gone
// back to without a question and without a loss. An extension that rests alone is asked
// about.
func TestGoingBackAsksOnlyWhereSomethingIsLost(t *testing.T) {
	t.Parallel()
	for name, rests := range map[string]bool{"nothing": false, "an extension rests": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "1.1.0", "1.0.0")
			p.publishes("1.0.0", "1.0.0", 2)
			set := p.copies("1.0.0")
			p.cfg.CheckExtensions = func(context.Context, string, map[string]string) ([]placing.Resting, error) {
				if !rests {
					return nil, nil
				}
				return []placing.Resting{{Extension: switchlog.Extension{Name: "jobs", Version: "2.0.0", Problems: []string{"needs interface 2"}}}}, nil
			}
			p.says("y")
			r, err := p.brings("1.0.0")
			if err != nil || linked(p.host) != "1.0.0" || r.From != "1.1.0" || p.journal().Kind != switchlog.KindRolling || !fileExists(p.lay.BackupSet(set)) {
				t.Errorf("%v, the link names %s, the journal %+v", err, linked(p.host), p.journal())
			}
			p.wantData(dataConverted)
		})
	}
}

// Where there is no way back the release is not even fetched, and the refusal names the
// versions that read the data.
func TestAWayBackThatIsNotThereIsRefusedBeforeTheDownload(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		prepare    func(p *publishedHost)
		code, says string
	}{
		"no copy": {func(p *publishedHost) { p.publishes("1.0.5", "1.0.0", 2) }, "data_too_new", "nestbox 1.0.5 to 1.1.0 read it"},
		"a list that cannot be read": {func(p *publishedHost) {
			p.write(filepath.Join(p.lay.BackupSet(p.copies("1.0.0")), "manifest.json"), "{")
		}, "check_failed", "the list of one cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "1.1.0", "1.0.0")
			c.prepare(p)
			p.says("y")
			r, err := p.installs("1.0.0")
			if err == nil || r.Code != c.code || r.Stage != switchlog.StageCheck || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v; the report is %+v", err, r)
			}
			if linked(p.host) != "1.1.0" || fileExists(p.lay.NestboxExe("1.0.0")) {
				t.Errorf("the link names %s; it says\n%s", linked(p.host), p.warn)
			}
		})
	}
}

// Nestbox's tools go from the sessions opened by hand with the yes to a version that has
// no setting for them. They are back as they were where the switch does not come about,
// and those of another install are never touched.
func TestGoingBackTakesTheToolsFromTheSessionsOpenedByHand(t *testing.T) {
	t.Parallel()
	const line = "Nestbox's tools go from sessions opened by hand; turn them on again after the next update.\n"
	for name, c := range map[string]struct {
		other, refused bool
		ran            []string
	}{
		"this install's":            {false, false, takenOut},
		"another install's":         {true, false, nil},
		"the keeper refuses it all": {false, true, append(slices.Clone(takenOut), "marketplace add", "install nestbox@nestbox-local")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "0.5.0", "0.4.1")
			p.publishes("0.4.1", "0.4.0", 2)
			market := p.lay.PluginMarket()
			if c.other {
				market = t.TempDir()
			}
			p.claude.settings = p.lay.UserSettings()
			writeJSON(t, p.lay.UserSettings(), map[string]any{"model": "opus",
				"extraKnownMarketplaces": map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": market}}},
				"enabledPlugins":         map[string]any{"nestbox@nestbox-local": true, "other@market": true}})
			before := p.handState()
			exe := p.lay.ClaudeExe("2.1.300")
			if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
				t.Fatal(err)
			}
			p.write(exe, "Claude Code")
			if c.refused {
				p.warden.begin = func() *api.Error { return &api.Error{Code: switchlog.CodeFileRefused, Message: "no"} }
			}
			p.says("y")
			_, err := p.installs("0.4.1")
			if (err != nil) != c.refused || strings.Contains(p.out.String(), line) == c.other {
				t.Errorf("%v; it says\n%s%s", err, p.out, p.warn)
			}
			if len(p.claude.plugins) != len(c.ran) {
				t.Errorf("ran %q", p.claude.plugins)
			}
			for i, cmd := range p.claude.plugins {
				if i < len(c.ran) && !strings.HasPrefix(cmd, c.ran[i]) {
					t.Errorf("ran %q", p.claude.plugins)
				}
			}
			if now := p.handState(); now.Same(before) != (c.other || c.refused) {
				t.Errorf("the settings hold %+v", now)
			}
		})
	}
}
