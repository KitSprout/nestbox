package setup

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
)

// published is a host on which 1.0.0 runs, and a release site of nestbox that its
// installs fetch from.
type publishedHost struct {
	*host
	site  *fakerelease.NestboxSite
	order string // each stage of a switch that a fetched program ran
}

// releasedProgram is the program of version: a script that says who it is to the check of
// a fetched one, and does the stages of a switch.
func (p *publishedHost) releasedProgram(version string) []byte {
	s := strings.Replace(targetScript(targetOK), "\n", "\n# this is "+version+"\necho \""+version+" $2\" >>'"+p.order+"'\n", 1)
	return []byte(s)
}

// publishes puts version on the site, which reads the settings up to the form reads and
// converts the data of from and later.
func (p *publishedHost) publishes(version, from string, reads int) {
	p.site.PublishInfo(releases.Info{Version: version, MinimumCompatible: from, ConvertsFrom: from,
		Reads: map[string]int{"settings": reads}}, p.releasedProgram(version))
}

func withSite(t *testing.T) *publishedHost {
	t.Helper()
	p := &publishedHost{host: placed(t, layout.Linux), site: fakerelease.NewNestbox(t), order: filepath.Join(t.TempDir(), "order")}
	m := p.host
	m.cfg.Version = "1.0.0" // the installed program itself is asked
	m.setSelf("nestbox program of 1.0.0")
	m.cfg.Releases = func() (*releases.Source, error) {
		return releases.New(releases.Config{Repo: fakerelease.NestboxRepo, APIBase: p.site.URL, DownloadBase: p.site.URL,
			Keys: []ed25519.PublicKey{p.site.Pub}, Client: p.site.Downloads(t, m.clk)})
	}
	m.cfg.FormsFor = func(_ context.Context, reads map[string]int) (DataForms, error) {
		have := 1
		if b, _ := os.ReadFile(m.lay.HostSettings()); string(b) == dataConverted {
			have = 2
		}
		switch up := reads["settings"]; {
		case have < up:
			return DataForms{State: DataOlder}, nil
		case have > up:
			return DataForms{State: DataTooNew, By: "1.0.0", Forms: []DataForm{{"settings", have, up}}}, nil
		}
		return DataForms{}, nil
	}
	m.cfg.ReadExe = func(_ context.Context, _ clock.Clock, exe string) (placing.Says, error) {
		b, err := os.ReadFile(exe)
		_, after, ok := strings.Cut(string(b), "# this is ")
		if err != nil || !ok {
			return placing.Says{}, fmt.Errorf("%s says nothing of itself: %w", exe, err)
		}
		v, _, _ := strings.Cut(after, "\n")
		return placing.Says{Version: v}, nil
	}
	m.cfg.WritePlugin = func(_, _, version string) error {
		t.Errorf("the plugin of %s was written by another version", version)
		return nil
	}
	return p
}

func (p *publishedHost) installs(version string) (outcome.Report, error) {
	p.t.Helper()
	p.out.Reset()
	p.warn.Reset()
	p.cfg.Target = version
	return Run(context.Background(), p.cfg)
}

// stages are the stages that fetched programs ran, as "version stage".
func (p *publishedHost) stages() []string {
	b, _ := os.ReadFile(p.order)
	return strings.Fields(strings.ReplaceAll(string(b), " ", ":"))
}

// versionsThere are the versions whose folders lie in the data location, unfinished ones too.
func (p *publishedHost) versionsThere() []string {
	entries, _ := os.ReadDir(p.lay.NestboxVersions())
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// A release is fetched, verified and switched to like the running program would be; its own
// start writes its plugin.
func TestInstallBringsAPublishedVersion(t *testing.T) {
	t.Parallel()
	p := withSite(t)
	p.publishes("1.1.0", "1.0.0", 1)
	p.publishes("1.2.0", "1.0.0", 1)
	r, err := p.installs("1.1.0") // not the highest one
	if err != nil {
		t.Fatalf("%v\n%s", err, p.warn)
	}
	j := p.journal()
	if linked(p.host) != "1.1.0" || r.Outcome != outcome.Installed || r.Version != "1.1.0" || r.From != "1.0.0" || j.To != "1.1.0" || j.From != "1.0.0" ||
		j.Kind != switchlog.KindRolling || len(j.ByWay) != 0 || j.Caller != switchlog.CallerInstall {
		t.Errorf("the report is %+v, the journal %+v, the link names %s", r, j, linked(p.host))
	}
	if got := readText(t, p.lay.NestboxExe("1.1.0")); got != string(p.releasedProgram("1.1.0")) {
		t.Errorf("placed is %q", got)
	}
	want := "Downloading nestbox 1.1.0...\nChecking this host for nestbox 1.1.0...\nPlacing nestbox 1.1.0...\nChanging to nestbox 1.1.0; all services restart...\n" +
		"Starting nestbox 1.1.0...\n"
	if p.warn.String() != want || p.out.String() != "nestbox is installed. "+saysEntryOnline+"\n" {
		t.Errorf("it says\n%s%s", p.warn, p.out)
	}
	// Again: it is in place, and that program's own install goes on.
	hits := p.site.Hits("1.1.0", fakerelease.Named("1.1.0"))
	_, err = p.installs("1.1.0")
	var own *outcome.Own
	if !errors.As(err, &own) || own.Exe != p.lay.NestboxExe("1.1.0") || p.site.Hits("1.1.0", fakerelease.Named("1.1.0")) != hits {
		t.Errorf("once more: %v", err)
	}
}

// The data goes by way of the releases that convert it, each fetched, whoever drives the
// switch; the version is switched to once.
func TestAPublishedVersionIsComeToByWayOfOthers(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]bool{"by the keeper": true, "by install itself": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := withSite(t)
			p.publishes("1.1.0", "1.0.0", 2)
			p.publishes("1.2.0", "1.0.5", 2)
			p.publishes("1.3.0", "1.1.0", 2)
			if !answers {
				p.cfg.Warden = &unanswering{p.warden, true}
			}
			var handed *switchlog.Journal
			begin := p.warden.begin
			p.warden.begin = func() *api.Error { handed = p.journal(); return begin() }
			if _, err := p.installs("1.3.0"); err != nil {
				t.Fatalf("%v\n%s", err, p.warn)
			}
			j := p.journal()
			if linked(p.host) != "1.3.0" || j.Kind != switchlog.KindConversion || !slices.Equal(j.ByWay, []string{"1.1.0"}) || j.Set == "" {
				t.Errorf("the link names %s, the journal is %+v", linked(p.host), j)
			}
			if !slices.Equal(p.versionsThere(), []string{"1.0.0", "1.1.0", "1.3.0"}) {
				t.Errorf("placed are %q", p.versionsThere())
			}
			if answers {
				if handed == nil || handed.Stage != switchlog.StageBackup || !slices.Equal(handed.ByWay, []string{"1.1.0"}) {
					t.Errorf("handed on was %+v", handed)
				}
				return
			}
			if want := []string{"1.3.0:backup", "1.1.0:convert", "1.3.0:convert"}; !slices.Equal(p.stages(), want) {
				t.Errorf("ran %q, want %q", p.stages(), want)
			}
			p.wantData(dataConverted)
		})
	}
}

// unanswering is a warden that answers nothing until the switch is over.
type unanswering struct {
	Warden
	off bool
}

func (w *unanswering) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if w.off && w.Warden.(*fakeWarden).version == "1.0.0" {
		return api.Response{}, errors.New("no answer")
	}
	return w.Warden.Call(ctx, req)
}

// On a host without nestbox, or where it was uninstalled and its data kept, the fetched
// program's own install does everything; asked for the version of the program that runs,
// that installs itself and nothing is fetched.
func TestAPublishedVersionInstallsItselfWhereNestboxIsNotSetUp(t *testing.T) {
	t.Parallel()
	for name, kept := range map[string]bool{"a new host": false, "after an uninstall": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := withSite(t)
			p.publishes("1.1.0", "1.0.0", 1)
			if err := p.svc.Remove(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !kept {
				_ = os.RemoveAll(p.lay.Data)
			}
			_, err := p.installs("1.1.0")
			var own *outcome.Own
			if !errors.As(err, &own) || own.Exe != p.lay.NestboxExe("1.1.0") || !fileExists(own.Exe) {
				t.Fatalf("it ended with %v", err)
			}
			if fileExists(p.lay.SwitchJournal()) || kept && linked(p.host) != "1.0.0" || !kept && fileThere(p.lay.Bin()) || p.sh.loaded {
				t.Error("this program went on itself")
			}
		})
	}
	m := newHost(t, layout.Linux)
	m.cfg.Target = "1.0.0"
	m.cfg.Releases = func() (*releases.Source, error) { t.Error("a release was looked for"); return nil, errors.New("none") }
	m.mustRun()
}

// Whatever is wrong with a release, or with fetching it, is told by its code before anything
// has changed: every file but the downloads' own folder is as before, and nestbox runs on.
func TestAPublishedVersionThatCannotBeInstalledChangesNothing(t *testing.T) {
	t.Parallel()
	exe := fakerelease.Named("1.1.0")
	for name, c := range map[string]struct {
		version     string
		prepare     func(p *publishedHost)
		stage, code string
		says        string
		fetched     bool // its executable was asked for
	}{
		"not published":            {"1.5.0", nil, "fetch", "no_such_version", "there is no such release that can be installed; the oldest is 1.1.0", false},
		"without a release.json":   {"0.9.0", nil, "check", "", "it is older than the version in place, 1.0.0", false},
		"later, without one":       {"1.0.9", nil, "fetch", "no_such_version", "the oldest is 1.1.0", false},
		"nothing is published":     {"1.1.0", func(p *publishedHost) { p.site.Withdraw("1.1.0"); p.site.Withdraw("1.0.9"); p.site.Withdraw("0.9.0") }, "fetch", "no_such_version", "there is no such release", false},
		"not signed":               {"1.1.0", func(p *publishedHost) { p.site.SetAsset("1.1.0", "SHA256SUMS.sig", []byte("")) }, "fetch", "unsigned", "refused", false},
		"another file than signed": {"1.1.0", func(p *publishedHost) { p.site.SetAsset("1.1.0", exe, []byte("something else")) }, "fetch", "hash_mismatch", "refused", true},
		"it says another version": {"1.1.0", func(p *publishedHost) {
			p.site.PublishInfo(releases.Info{Version: "1.1.0", MinimumCompatible: "1.0.0", ConvertsFrom: "1.0.0", Reads: map[string]int{"settings": 1}}, p.releasedProgram("1.1.1"))
		}, "fetch", "unreadable", "refused", true},
		"the site is away": {"1.1.0", func(p *publishedHost) { p.site.Close() }, "fetch", "fetch_failed", "the releases could not be read", false},
		"too little free":  {"1.1.0", func(p *publishedHost) { p.cfg.FreeSpace = func(string) (int64, error) { return 10, nil } }, "check", "no_space", "free to install", false},
		"too little to convert": {"1.1.0", func(p *publishedHost) {
			p.publishes("1.1.0", "1.0.0", 2)
			p.cfg.SetSize = func(context.Context) (int64, error) { return 1000, nil }
			p.cfg.FreeSpace = func(string) (int64, error) { return 1900, nil }
		}, "check", "no_space", "free to install", false},
		"it converts later data only": {"1.1.0", func(p *publishedHost) { p.publishes("1.1.0", "1.0.5", 2) }, "check", "data_too_old", "it does not convert the data of nestbox 1.0.0; install nestbox 1.0.5 first", false},
		"no key": {"1.1.0", func(p *publishedHost) {
			p.cfg.Releases = func() (*releases.Source, error) { return nil, logx.Code(errors.New("no key"), "no_release_key") }
		}, "fetch", "no_release_key", "no key", false},
		"the platform updates": {"1.1.0", func(p *publishedHost) { p.cfg.Platform = supervised{p.cfg.Platform} }, "check", "platform", "The platform updates nestbox on this host", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := withSite(t)
			p.site.PublishSigned("0.9.0", map[string][]byte{fakerelease.Asset(): []byte("old")})
			p.site.PublishSigned("1.0.9", map[string][]byte{fakerelease.Asset(): []byte("old")})
			p.publishes("1.1.0", "1.0.0", 1)
			if c.prepare != nil {
				c.prepare(p)
			}
			before := p.everyFile()
			r, err := p.installs(c.version)
			if err == nil || r.Code != c.code || r.Stage != c.stage || r.Outcome != outcome.Failed || r.Exit != api.ExitError || r.From != "1.0.0" || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v; the report is %+v", err, r)
			}
			if hits := p.site.Hits("1.1.0", exe); (hits > 0) != c.fetched {
				t.Errorf("the executable was fetched %d times", hits)
			}
			now := p.everyFile()
			for f, was := range before {
				if now[f] != was {
					t.Errorf("%s was changed", f)
				}
			}
			if linked(p.host) != "1.0.0" || !p.sh.loaded || !slices.Equal(p.versionsThere(), []string{"1.0.0"}) || p.sh.count("systemctl --user stop") > 0 {
				t.Errorf("the link names %s, versions %q", linked(p.host), p.versionsThere())
			}
		})
	}
}

// A sweep of the running warden may take a fetched release, which nothing names before the
// journal does: it is fetched once more.
func TestAFetchedReleaseThatWasSweptIsFetchedAgain(t *testing.T) {
	t.Parallel()
	p := withSite(t)
	p.publishes("1.1.0", "1.0.0", 1)
	p.cfg.CheckExtensions = func(context.Context, string) ([]placing.Resting, error) {
		return nil, os.RemoveAll(p.lay.NestboxDir("1.1.0"))
	}
	if _, err := p.installs("1.1.0"); err != nil || linked(p.host) != "1.1.0" || p.site.Hits("1.1.0", fakerelease.Named("1.1.0")) != 2 {
		t.Errorf("%v, the link names %s", err, linked(p.host))
	}
}

// The fetched program judges the extensions, not the one that fetched it.
func TestTheFetchedProgramChecksTheExtensions(t *testing.T) {
	t.Parallel()
	p := withSite(t)
	p.publishes("1.1.0", "1.0.0", 1)
	p.cfg.CheckExtensions = func(_ context.Context, exe string) ([]placing.Resting, error) {
		if exe != p.lay.NestboxExe("1.1.0") {
			t.Errorf("asked was %s", exe)
		}
		return []placing.Resting{{Extension: switchlog.Extension{Name: "notes", Version: "1.2.0", Problems: []string{"nestbox has a command of this name"}}, Taken: true}}, nil
	}
	r, err := p.installs("1.1.0")
	if err != nil || len(r.Extensions) != 1 || len(p.journal().Extensions) != 1 {
		t.Errorf("%v, the report names %v", err, r.Extensions)
	}
	contains(t, p.warn.String(), "notes 1.2.0 rests: nestbox 1.1.0 has a command of this name. Run 'nestbox extensions remove notes', then add it again with --as <another name>.\n")
}

// An update that waits for idle folders gives its place to a published version as well.
func TestAPublishedVersionTakesThePlaceOfAnUpdateThatWaits(t *testing.T) {
	t.Parallel()
	p := withSite(t)
	p.publishes("1.1.0", "1.0.0", 1)
	m, w := waitsIdle(t, "1.0.0")
	m.cfg.Releases, m.cfg.FormsFor, m.cfg.ReadExe = p.cfg.Releases, p.cfg.FormsFor, p.cfg.ReadExe
	m.cfg.Target = "1.1.0"
	_, err := Run(context.Background(), m.cfg)
	if err != nil || linked(m) != "1.1.0" || len(w.asked) != 1 || w.asked[0] != "1.0.0 to 1.1.0, keeper" {
		t.Errorf("%v, the link names %s, the keeper was handed %q", err, linked(m), w.asked)
	}
}
