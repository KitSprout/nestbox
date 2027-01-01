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
	"nestbox/internal/releases"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/hostswitch"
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
func (p *publishedHost) copies(version string) (set string) { return p.copiesWith(version, nil) }

// copiesWith is copies, whose list change can alter.
func (p *publishedHost) copiesWith(version string, change func(dir string, l *switchlog.List)) (set string) {
	p.t.Helper()
	set = switchlog.NewSet(copied, version)
	dir := p.lay.BackupSet(set)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		p.t.Fatal(err)
	}
	p.write(filepath.Join(dir, "host.toml"), dataBefore)
	l := &switchlog.List{ID: set, At: switchlog.At(copied), Versions: switchlog.Versions{Nestbox: version, Extensions: map[string]string{"notes": "1.0.0"}},
		Formats: map[string]int{"settings": 1}, Files: []switchlog.File{{Path: "config/host.toml", Stored: "host.toml", Mode: "0600"}}, Absent: []string{addedFile}}
	if change != nil {
		change(dir, l)
	}
	if err := switchlog.WriteList(dir, l); err != nil {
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
			if len(p.stages()) != 0 || hostswitch.FileExists(p.lay.BackupSet(set)) {
				t.Errorf("a program ran %q; the copy is still there: %v", p.stages(), hostswitch.FileExists(p.lay.BackupSet(set)))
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
			if err != nil || linked(p.host) != "1.0.0" || r.From != "1.1.0" || p.journal().Kind != switchlog.KindRolling || !hostswitch.FileExists(p.lay.BackupSet(set)) {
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
			if linked(p.host) != "1.1.0" || hostswitch.FileExists(p.lay.NestboxExe("1.0.0")) {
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
			p.byHand(market)
			before := p.handState()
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
			if hostswitch.FileExists(p.lay.SwitchJournal() + ".hand") {
				t.Error("the note of what was taken out stays")
			}
			if now := p.handState(); now.Same(before) != (c.other || c.refused) {
				t.Errorf("the settings hold %+v", now)
			}
		})
	}
}

// Once the copy takes the data's place there is no way but on: whatever fails then, the
// version before is not told to run on, the journal gets no result, nestbox is started for
// its keeper to go on, and its tools stay out of the sessions opened by hand. The next
// install brings the host to the version.
func TestAWayBackThatFailsOnceTheDataHasMovedGoesOn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spoil func(p *publishedHost, dir string, l *switchlog.List)
		mend  func(p *publishedHost) error
		stage string
	}{
		"a file cannot be put back": {func(p *publishedHost, dir string, l *switchlog.List) {
			at := filepath.Join(p.lay.Data, "config", "more", "in it")
			if err := os.MkdirAll(at, 0o700); err != nil {
				p.t.Fatal(err)
			}
			p.write(filepath.Join(dir, "more"), "more")
			l.Files = append(l.Files, switchlog.File{Path: "config/more", Stored: "more", Mode: "0600"})
		}, func(p *publishedHost) error { return os.RemoveAll(filepath.Join(p.lay.Data, "config", "more")) }, switchlog.StageConvert},
		"the links cannot be moved": {func(p *publishedHost, _ string, l *switchlog.List) {
			l.Absent = append(l.Absent, "versions/nestbox/0.4.1/nestbox")
		}, func(p *publishedHost) error { p.places("0.4.1"); return nil }, switchlog.StageKeeper},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "0.5.0", "0.4.1")
			p.copiesWith("0.4.1", func(dir string, l *switchlog.List) { c.spoil(p, dir, l) })
			p.byHand(p.lay.PluginMarket())
			p.cfg.Warden = &unanswering{p.warden, "0.5.0"}
			p.sh.onLoad = nil // its keeper cannot go on either
			p.says("y")
			r, err := p.installs("0.4.1")
			j := p.journal()
			if err == nil || !strings.Contains(err.Error(), "The data goes back to the copy already, so nestbox 0.5.0 does not run any more; nestbox tries again by itself") || strings.Contains(err.Error(), "runs on") {
				t.Errorf("%v; the report is %+v", err, r)
			}
			if !j.UnderWay() || j.Driver != nil || j.Stage != c.stage || !p.sh.loaded || p.handState().Any() {
				t.Errorf("the journal is %+v, started %v, the settings hold %+v", j, p.sh.loaded, p.handState())
			}
			if err := c.mend(p); err != nil {
				t.Fatal(err)
			}
			p.sh.onLoad = func() { _ = p.keeperTakes() }
			p.warden.version = "0.5.0"
			p.goesOnWhile(func() { _, err = p.installs("0.4.1") })
			if err != nil && !errors.As(err, new(*outcome.Own)) || linked(p.host) != "0.4.1" || p.handState().Any() || hostswitch.FileExists(p.lay.SwitchJournal()+".hand") {
				t.Errorf("the next install: %v, the link names %s, the settings hold %+v\n%s", err, linked(p.host), p.handState(), p.warn)
			}
			p.wantData(dataBefore)
		})
	}
}

// byHand turns the plugin of the marketplace in the folder market on in the sessions
// opened by hand, and places a Claude Code to change that with.
func (p *publishedHost) byHand(market string) {
	p.t.Helper()
	p.claude.settings = p.lay.UserSettings()
	writeJSON(p.t, p.lay.UserSettings(), map[string]any{"model": "opus",
		"extraKnownMarketplaces": map[string]any{"nestbox-local": map[string]any{"source": map[string]any{"source": "directory", "path": market}}},
		"enabledPlugins":         map[string]any{"nestbox@nestbox-local": true, "other@market": true}})
	exe := p.lay.ClaudeExe("2.1.300")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		p.t.Fatal(err)
	}
	p.write(exe, "Claude Code")
}

// The tools were taken out by an install that is gone, for a switch that did not come
// about: the next install puts them back, whatever it does.
func TestTheNextInstallPutsTheToolsBackOfASwitchThatDidNotComeAbout(t *testing.T) {
	t.Parallel()
	p := later(t, "0.5.0", "0.4.1")
	p.byHand(p.lay.PluginMarket())
	before := p.handState()
	st := &state{Change: hostswitch.Change{Cfg: p.cfg, Warn: p.warn}}
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, From: "0.5.0", To: "0.4.1", Driver: &switchlog.Driver{PID: 1 << 30}}
	j.Begin(switchlog.StageKeeper, p.clk.Now())
	p.putJournal(j)
	st.Hand().TakeOut(context.Background(), j.ID, j.To)
	if st.Hand().Settle(context.Background(), "0.5.0", false); p.handState().Any() {
		t.Fatal("they are back while the switch is under way")
	}
	var err error
	p.goesOnWhile(func() { _, _, err = p.changing(context.Background()) })
	if err != nil {
		t.Fatal(err)
	}
	if now := p.handState(); !now.Same(before) {
		t.Errorf("the settings hold %+v\n%s", now, p.warn)
	}
}

// The yes counts for what was asked alone: where another version came into place while the
// question stood, or another extension would be lost, all is looked at and asked anew.
func TestAYesDoesNotCountForAnotherStateOfTheHost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ again, from string }{
		"another version":                  {"nestbox 1.2.0 → 1.0.0\n", "1.2.0"},
		"another version, by its own file": {"nestbox 1.2.0 → 1.0.0\n", "1.2.0"},
		"an extension":                     {"Installed since then and no longer there: mail 1.1.0.\n", "1.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := later(t, "1.1.0", "1.0.0")
			p.copies("1.0.0")
			back, came := p.cfg.Back, false
			p.cfg.Back = func(ctx context.Context) (goback.In, error) {
				in, err := back(ctx)
				if came && name == "an extension" {
					in.InUse.Extensions = map[string]string{"mail": "1.1.0"}
				}
				return in, err
			}
			lines := strings.NewReader("y\ny\n")
			p.says()
			p.cfg.In = readerFunc(func(b []byte) (int, error) {
				if came = true; name != "an extension" && linked(p.host) == "1.1.0" { // the question stands
					p.places("1.2.0")
					p.point("1.2.0")
					p.warden.version = "1.2.0"
				}
				return lines.Read(b[:min(len(b), 2)]) // one line at a time
			})
			version := "1.0.0"
			if name == "another version, by its own file" {
				p.setSelf(string(p.releasedProgram(version)))
				p.cfg.Version, version, p.cfg.WritePlugin = version, "", nil
				p.cfg.Declares = func() releases.Info { return releases.Info{Version: "1.0.0", Reads: map[string]int{"settings": 1}} }
			}
			_, err := p.installs(version)
			if version == "" && err != nil || version != "" && !errors.As(err, new(*outcome.Own)) {
				t.Fatalf("%v\n%s", err, p.out)
			}
			if n := strings.Count(p.out.String(), "[y/N]"); n != 2 || !strings.Contains(p.out.String(), c.again) {
				t.Errorf("asked %d times:\n%s", n, p.out)
			}
			if j := p.journal(); j.From != c.from || linked(p.host) != "1.0.0" {
				t.Errorf("the journal is %+v", j)
			}
		})
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }

// Without a system service nobody would go on with the switch to a version that does not
// take up what this install did: its own install registers the service.
func TestGoingBackWithoutASystemServiceIsEndedByTheEarlierProgram(t *testing.T) {
	t.Parallel()
	p := later(t, "0.5.0", "0.4.1")
	p.copies("0.4.1")
	if err := p.svc.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.says("y")
	_, err := p.installs("0.4.1")
	var own *outcome.Own
	if !errors.As(err, &own) || own.Exe != p.lay.NestboxExe("0.4.1") || linked(p.host) != "0.4.1" || !p.journal().UnderWay() {
		t.Errorf("%v, the link names %s, the journal is %+v", err, linked(p.host), p.journal())
	}
	p.wantData(dataBefore)
}
