package setup

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// everyFile is what stands below the home of the host: the mode and the content of each
// file, and where each link leads. What a reader of the database leaves beside it does
// not count.
func (m *host) everyFile() map[string]string {
	m.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(m.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || strings.HasSuffix(p, "-shm") || strings.HasSuffix(p, "-wal") {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		what := fi.Mode().String()
		switch {
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			what += " " + string(b)
		case fi.Mode()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			what += " " + to
		}
		out[p] = what
		return nil
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return out
}

func (m *host) sameFiles(before map[string]string) {
	m.t.Helper()
	now := m.everyFile()
	for p, was := range before {
		if now[p] != was {
			m.t.Errorf("%s was changed", p)
		}
	}
	for p := range now {
		if _, was := before[p]; !was {
			m.t.Errorf("%s was made", p)
		}
	}
}

// A record of the system service that no version up to this one writes is of a later
// nestbox, which runs in a way of its own: install changes nothing and names both ways
// out, whichever version is in place and whether nestbox runs or not.
func TestInstallStopsWhereNestboxRunsInAWayItDoesNotKnow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ spec, says string }{
		"a way with a name": {`{"run":"on-demand","env":{"PATH":"/usr/bin","KEY":"s3cret"}}`, `("on-demand")`},
		"a member beside":   {`{"exe":"/x/nestbox","run":"always"}`, `("always")`},
		"another member":    {`{"exe":"/x/nestbox","mode":{"a":"s3cret"}}`, `("mode")`},
		"nothing it starts": {`{"env":{"KEY":"s3cret"}}`, `(it names no program)`},
		"no record of ours": {`KEY=s3cret`, `(its parts cannot be read)`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, version := range []string{"1.0.0", "1.1.0"} {
				m := newHost(t, layout.Linux)
				m.mustRun()
				m.putRow(sysservice.SpecRow, c.spec)
				m.cfg.Version = version
				m.out.Reset()
				m.warn.Reset()
				before, calls := m.everyFile(), len(m.sh.calls)
				r, err := Run(context.Background(), m.cfg)
				if err == nil {
					t.Fatal("install went on")
				}
				want := "nestbox runs here in a way that " + version + " does not know " + c.says + "; nothing was changed. Go back to the system service with " +
					"the nestbox that is installed, or run 'nestbox uninstall', which keeps your data, and install then."
				if err.Error() != want || r.Message != want {
					t.Errorf("it says %q, want %q", err, want)
				}
				if r.Outcome != outcome.Failed || r.Exit != api.ExitError || r.Code != "unknown_run" || r.Stage != "check" || r.From != "1.0.0" ||
					!strings.HasPrefix(r.Detail, "the record of the system service: ") {
					t.Errorf("the report is %+v", r)
				}
				if m.warn.Len()+m.out.Len() > 0 {
					t.Errorf("it printed %q%q", m.out, m.warn)
				}
				m.sameFiles(before)
				for _, line := range m.sh.calls[calls:] {
					t.Errorf("it asked the system service manager: %s", line)
				}
			}
		})
	}
}

// Data that this version does not read is told first, since another version is needed
// whatever nestbox is run by.
func TestDataOfALaterFormIsToldBeforeAWayOfRunning(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(m *host){
		"a way it does not know": func(m *host) { m.putRow(sysservice.SpecRow, `{"run":"on-demand"}`) },
		"systemd out of reach":   func(m *host) { m.systemdAway() },
		"both, and records of a later form": func(m *host) {
			m.putRow(sysservice.SpecRow, `{"run":"on-demand"}`)
			m.systemdAway()
			m.cfg.Reader = 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			m.mustRun()
			prepare(m)
			m.cfg.Version = "1.1.0"
			m.cfg.Forms = func(context.Context) (config.DataForms, error) {
				return config.DataForms{State: config.DataTooNew, By: "1.2.0", Forms: []config.DataForm{{Name: "settings", Have: 3, Reads: 2}}}, nil
			}
			before := m.everyFile()
			r, err := Run(context.Background(), m.cfg)
			if err == nil || r.Code != hostswitch.CodeDataTooNew || r.From != "1.0.0" {
				t.Fatalf("it ended with %v, report %+v", err, r)
			}
			contains(t, err.Error(), "the stored data was written by nestbox 1.2.0 in a later form than nestbox 1.1.0 reads (settings 3, it reads 2). Run 'nestbox update' to bring the newest nestbox, or 'nestbox install --version 1.2.0' to bring the version that wrote it. nestbox 1.0.0 ")
			m.sameFiles(before)
		})
	}
}

const systemdSays = "Failed to connect to bus: No medium found"

// systemdAway makes the host one that systemd started and whose systemd does not answer
// the user.
func (m *host) systemdAway() {
	m.t.Helper()
	if err := os.MkdirAll(m.sh.runDir, 0o755); err != nil {
		m.t.Fatal(err)
	}
	m.sh.fail["systemctl --user show -p Version"] = &sysservice.ExitError{Code: 1, Out: []byte(systemdSays + "\n")}
}

// In a session of a service the keeper that runs takes the switch, whether the session's
// environment leads to systemd or not.
func TestAnInstallInASessionNeedsNoSystemd(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.systemdAway()
	m.cfg.Version, m.cfg.Environ = "1.1.0", append(m.cfg.Environ, "NESTBOX_ROLE=service")
	m.setSelf("nestbox program, build 2")
	m.warden.version = "1.0.0"
	if err := m.run(); err != nil {
		t.Errorf("it ended with %v", err)
	}
	contains(t, m.out.String(), "nestbox 1.1.0 is in place. The services restart now")
}

// Where systemd is there and does not answer the user, as in a shell without a login
// session, install says so before it fetches anything or asks for a login.
func TestInstallStopsWhereSystemdCannotBeReached(t *testing.T) {
	t.Parallel()
	const reason = systemdSays
	for name, c := range map[string]struct {
		env     layout.Env
		systemd bool // the host was started by systemd
		err     error
		stops   bool
	}{
		"no login session":     {layout.Linux, true, &sysservice.ExitError{Code: 1, Out: []byte(reason + "\n")}, true},
		"a host without it":    {layout.Linux, false, &sysservice.ExitError{Code: 1, Out: []byte(reason + "\n")}, false},
		"systemd that answers": {layout.Linux, true, nil, false},
		"macOS":                {layout.MacOS, true, &sysservice.ExitError{Code: 1, Out: []byte(reason + "\n")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, c.env)
			if c.systemd {
				if err := os.MkdirAll(m.sh.runDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if c.err != nil {
				m.sh.fail["systemctl --user show -p Version"] = c.err
			}
			m.claude.statuses = []claudecli.Auth{loggedOut} // it would be asked for
			before := m.everyFile()
			r, err := Run(context.Background(), m.cfg)
			if err == nil {
				t.Fatal("install ended without a login")
			}
			if !c.stops {
				if r.Code != "" || !strings.Contains(err.Error(), "checking the login") {
					t.Errorf("it stopped with %v, code %q", err, r.Code)
				}
				return
			}
			const want = "nestbox runs as a service of your account's systemd, which cannot be reached here (" + reason + "); nothing was changed. " +
				"A shell after su or sudo has no login session of its own: log in to this host as tester and run nestbox install again."
			if err.Error() != want || r.Outcome != outcome.Failed || r.Exit != api.ExitError || r.Code != "no_service_manager" || r.Stage != "check" || r.Detail != reason {
				t.Errorf("it says %q, report %+v", err, r)
			}
			m.sameFiles(before)
			if n := m.site.AllHits(); n > 0 {
				t.Errorf("it fetched %d files", n)
			}
		})
	}
}

// inUse records version as the Claude Code in use and places it, as the running nestbox
// does with an update of it.
func (m *host) inUse(version string) {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS versions_checks (kind TEXT PRIMARY KEY, in_use TEXT NOT NULL DEFAULT '')`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO versions_checks (kind, in_use) VALUES ('nestbox', '1.0.0'), ('claude', ?)`, version)
		return err
	}); err != nil {
		m.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(m.lay.ClaudeExe(version)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.ClaudeExe(version), []byte("a later one"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// The Claude Code that install recorded goes once later ones took its place. The next
// install goes on with the one in use where that is there and has what the settings need,
// and fetches one only where it does not.
func TestAnInstallGoesOnWithTheClaudeCodeInUse(t *testing.T) {
	t.Parallel()
	const later = "2.1.350"
	wild := []claudecheck.Need{{Capability: "permission_mode", Item: "wild", Key: "entry.permission_mode"}}
	for name, c := range map[string]struct {
		change  func(m *host)
		fetches bool
		says    string // the error
	}{
		"in use and there":      {func(*host) {}, false, ""},
		"not there":             {func(m *host) { _ = os.Remove(m.lay.ClaudeExe(later)) }, true, ""},
		"it does not work":      {func(m *host) { m.claude.verifyOnce = claudecli.ErrNoAnswer }, true, ""},
		"it lacks what is need": {func(m *host) { m.cfg.Needs = wild }, true, "lacks the permission mode wild"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			m.mustRun()
			m.inUse(later)
			if err := os.RemoveAll(filepath.Dir(m.lay.ClaudeExe(claudeVersion))); err != nil {
				t.Fatal(err)
			}
			c.change(m)
			asked := m.site.AllHits()
			err := m.run()
			if c.says == "" && err != nil || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
				t.Errorf("it ended with %v", err)
			}
			if fetched := m.site.AllHits() > asked; fetched != c.fetches {
				t.Errorf("fetched: %v", fetched)
			}
			if !c.fetches && m.claude.exe != m.lay.ClaudeExe(later) {
				t.Errorf("the login was read with %s", m.claude.exe)
			}
		})
	}
}
