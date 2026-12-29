package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/download"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
	"nestbox/internal/switchlog"
)

const usedClaude = "2.1.340" // in use on the hosts of these tests

// usesClaude makes used the Claude Code in use, and lowest the one that the version to be
// installed needs.
func (m *host) usesClaude(used, lowest string) {
	m.t.Helper()
	m.claudeThere(usedClaude)
	m.cfg.Back = func(context.Context) (goback.In, error) {
		return goback.In{InUse: switchlog.Versions{ClaudeCode: used}}, nil
	}
	m.cfg.Declares = func() releases.Info { return releases.Info{Version: m.cfg.Version, ClaudeMinimum: lowest} }
}

func (m *host) claudeThere(version string) {
	m.t.Helper()
	if err := fsx.EnsureDir(filepath.Dir(m.lay.ClaudeExe(version))); err != nil {
		m.t.Fatal(err)
	}
	m.write(m.lay.ClaudeExe(version), "claude")
}

// Where the Claude Code in use is too old for the version that is installed, a newer one
// is there and named in the journal before anything stops, whoever drives the switch.
func TestAnInstallBringsANewerClaudeCodeAlongWhereItNeedsOne(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ byItself, converts bool }{
		"by the keeper": {}, "by install itself": {byItself: true}, "with a conversion": {converts: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.usesClaude(usedClaude, "2.1.345")
			if c.converts {
				m.converts(targetOK)
			}
			var handed *switchlog.Journal
			begin := m.warden.begin
			m.warden.begin = func() *api.Error { handed = m.journal(); return begin() }
			if c.byItself {
				m.cfg.Warden = &unanswering{m.warden, "1.0.0"}
				m.sh.onLoad = func() { handed = m.journal(); _ = m.keeperTakes() }
			}
			if _, err := m.change(); err != nil {
				t.Fatalf("%v\n%s", err, m.warn)
			}
			if handed == nil || handed.Claude == nil || handed.Claude.From != usedClaude || handed.Claude.To != claudeVersion {
				t.Errorf("handed on was %+v", handed)
			}
			if j := m.journal(); j.Claude == nil || j.Claude.To != claudeVersion || !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) {
				t.Errorf("the journal is %+v", j)
			}
			want := "Checking this host for nestbox 1.1.0...\nDownloading Claude Code 2.1.347...\nPlacing nestbox 1.1.0...\n"
			if !strings.HasPrefix(m.warn.String(), want) {
				t.Errorf("it says\n%s", m.warn)
			}
			m.wantLink("1.1.0")
		})
	}
}

// Nothing comes along, and nothing is asked of the site, where the one in use will do or
// it is not known which that is, for a version that does not say what it needs, and for one
// whose warden would not take it.
func TestNoClaudeCodeComesAlongWhereNoneIsNeeded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ version, used, lowest string }{
		"new enough":     {"1.1.0", usedClaude, usedClaude},
		"not known":      {"1.1.0", "", "2.1.345"},
		"nothing needed": {"1.1.0", usedClaude, ""},
		"an earlier one": {"0.4.9", usedClaude, "2.1.345"},
	} {
		m := placed(t, layout.Linux)
		m.usesClaude(c.used, c.lowest)
		if m.cfg.Version = c.version; c.version < "1.0.0" {
			if err := fsx.EnsureDir(m.lay.NestboxDir("0.4.0")); err != nil {
				t.Fatal(err)
			}
			m.write(m.lay.NestboxExe("0.4.0"), "nestbox program of 0.4.0")
			m.point("0.4.0")
			m.warden.version = "0.4.0"
		}
		if _, err := m.change(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if j := m.journal(); j == nil || j.To != c.version || j.Claude != nil || m.site.AllHits() != 0 {
			t.Errorf("%s: the journal is %+v, the site was asked %d times", name, j, m.site.AllHits())
		}
	}
}

// Without a Claude Code that is new enough the install ends before anything has changed.
func TestAnInstallWithoutAClaudeCodeThatIsNewEnoughChangesNothing(t *testing.T) {
	t.Parallel()
	const needs = "it needs Claude Code 2.1.345 or newer, and 2.1.340 is in use: "
	for name, c := range map[string]struct {
		change             func(*host)
		stage, code, error string
	}{
		"the channel has none": {func(m *host) { m.site.SetChannel("latest", "2.1.344") },
			switchlog.StageCheck, hostswitch.CodeClaudeMinimum, needs + "the newest on the channel latest is 2.1.344"},
		"the site does not answer": {func(m *host) { m.site.SetChannel("latest", "") },
			switchlog.StageCheck, hostswitch.CodeClaudeMinimum, needs + "reading the latest channel: "},
		"its manifest is not signed right": {func(m *host) { m.site.Set("/"+claudeVersion+"/manifest.json", []byte("{}")) },
			switchlog.StageCheck, hostswitch.CodeClaudeMinimum, needs + "the manifest of Claude Code 2.1.347: "},
		"it does not work here": {func(m *host) { m.claude.verify = errors.New("it does not start") },
			switchlog.StageCheck, hostswitch.CodeClaudeMinimum, needs + "Claude Code 2.1.347: "},
		"its executable does not come": {func(m *host) { m.site.Set("/"+claudeVersion+"/linux-x64/claude", nil) },
			switchlog.StageCheck, hostswitch.CodeFetchFailed, needs + "downloading Claude Code 2.1.347: "},
		"no room for it": {func(m *host) { m.cfg.FreeSpace = func(string) (int64, error) { return 1, nil } },
			switchlog.StageCheck, switchlog.CodeNoSpace, "nestbox 1.1.0 needs "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.usesClaude(usedClaude, "2.1.345")
			c.change(m)
			_, err := m.change()
			if e := switchError(t, err); e.Code != c.code || e.Stage != c.stage || !strings.HasPrefix(e.Reason, c.error) || !e.Runs {
				t.Errorf("the error is %+v", e)
			}
			if m.journal() != nil || hostswitch.FileExists(m.lay.NestboxExe("1.1.0")) || m.sh.count("systemctl --user stop") != 0 {
				t.Error("something was placed, written or stopped")
			}
			m.wantLink("1.0.0")
		})
	}
}

// With a conversion the disk needs room for the saved copy, the Claude Code that it keeps
// and the new one.
func TestTheDiskNeedsRoomForTheClaudeCodeThatComesAlongToo(t *testing.T) {
	t.Parallel()
	const saved = 1 << 20
	size := int64(len(readSite(t)))
	for free, fits := range map[int64]bool{2*saved + 6 + size: true, 2*saved + 6 + size - 1: false} {
		m := placed(t, layout.Linux)
		m.usesClaude(usedClaude, "2.1.345")
		m.converts(targetOK)
		m.cfg.SetSize = func(context.Context) (int64, error) { return saved, nil }
		m.cfg.FreeSpace = func(string) (int64, error) { return free, nil }
		_, err := m.change()
		if e := (*outcome.SwitchError)(nil); (err == nil) != fits || !fits && (!errors.As(err, &e) || e.Code != switchlog.CodeNoSpace) {
			t.Errorf("with %d bytes free: %v", free, err)
		}
	}
}

// readSite is the executable of claudeVersion as the site of newHost has it.
func readSite(t *testing.T) []byte {
	return newHost(t, layout.Linux).site.Get("/" + claudeVersion + "/linux-x64/claude")
}

// A sweep of the running warden may take the new Claude Code before the journal names it:
// it is fetched once more.
func TestAClaudeCodeThatWasSweptIsFetchedAgain(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.usesClaude(usedClaude, "2.1.345")
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: m.warn, Report: outcome.Report{Version: "1.1.0"}}}
	if err := st.BringClaude(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(m.lay.ClaudeExe(claudeVersion))); err != nil {
		t.Fatal(err)
	}
	release, err := st.LockTarget(context.Background())
	if err != nil || !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) || st.Along == nil || st.Along.To != claudeVersion {
		t.Fatalf("%v, along comes %+v", err, st.Along)
	}
	release()
	if _, err := download.Lock(m.lay); !errors.Is(err, download.ErrBusy) {
		t.Errorf("a sweep of Claude Code could begin: %v", err)
	}
	st.FreeClaude()
	if n := m.site.Hits("/" + claudeVersion + "/linux-x64/claude"); n != 2 {
		t.Errorf("it was fetched %d times", n)
	}
}

// While install waits for a job no sweep takes the new Claude Code, whatever the warden
// before knows of the journal; afterwards the sweep has its way again.
func TestNoSweepTakesTheNewClaudeCodeWhileInstallWaits(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.usesClaude(usedClaude, "2.1.345")
	w := &jobWarden{fakeWarden: m.warden, jobs: []string{"backup"}}
	m.cfg.Warden = w
	w.look = func() {
		m.untilWaiting()
		if release, err := download.Lock(m.lay); err == nil {
			release()
			t.Error("a sweep could begin")
		}
		m.clk.Advance(reach.PollInterval)
	}
	if _, err := m.change(); err != nil || !hostswitch.FileExists(m.lay.ClaudeExe(claudeVersion)) {
		t.Fatal(err)
	}
	release, err := download.Lock(m.lay)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

// The other steps of an install go by the Claude Code in use, not by one that an install
// before had recorded and that is too old for this version.
func TestTheStepsAfterItUseTheClaudeCodeThatCameAlong(t *testing.T) {
	t.Parallel()
	const later = "2.1.350"
	for lowest, want := range map[string]string{later: later, claudeVersion: claudeVersion} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		m.inUse(later)
		m.cfg.Declares = func() releases.Info { return releases.Info{Version: m.cfg.Version, ClaudeMinimum: lowest} }
		if err := m.run(); err != nil || m.claude.exe != m.lay.ClaudeExe(want) {
			t.Errorf("where %s is the lowest: %v, the login was read with %s", lowest, err, m.claude.exe)
		}
	}
}

// Another download of Claude Code is waited for, which is said after a while, and in the
// end what to do.
func TestAnotherDownloadOfClaudeCodeIsWaitedForAndTold(t *testing.T) {
	t.Parallel()
	for name, ends := range map[string]bool{"it ends": true, "it goes on": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.usesClaude(usedClaude, "2.1.345")
			release, err := download.Lock(m.lay)
			if err != nil {
				t.Fatal(err)
			}
			free := sync.OnceFunc(release)
			defer free()
			waited := m.goesOn(func() { _, err = m.change() }, func(waited time.Duration) {
				if ends && waited >= hostswitch.ClaudeBusyTold {
					free()
				}
			})
			if !ends && waited < hostswitch.ClaudeBusyLimit {
				t.Errorf("it waited %s", waited)
			}
			if n := strings.Count(m.warn.String(), "Waiting for another download of Claude Code to end.\n"); n != 1 {
				t.Errorf("it is said %d times:\n%s", n, m.warn)
			}
			if ends && err != nil || !ends && (err == nil || !strings.Contains(err.Error(), "another Claude Code install is under way; try again in a minute.")) {
				t.Errorf("it ended with %v", err)
			}
		})
	}
}
