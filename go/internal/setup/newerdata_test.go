package setup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// newer is a host on which 1.0.0 is in place and runs over data that 1.2.0 wrote, which it
// does not read; the program that is asked is that one.
func newer(t *testing.T) *publishedHost {
	t.Helper()
	p := newerAlone(t)
	p.publishes("1.2.0", "1.1.0", 2) // it does not convert the data of 1.0.0
	p.publishes("1.3.0", "1.2.0", 2)
	return p
}

// newerAlone is newer without a release on the site.
func newerAlone(t *testing.T) *publishedHost {
	t.Helper()
	p := withSite(t)
	p.converted()
	p.cfg.Forms = func(context.Context) (DataForms, error) {
		if linked(p.host) != "1.0.0" {
			return DataForms{}, nil
		}
		return DataForms{State: DataTooNew, By: "1.2.0", Forms: []DataForm{{Name: "database", Have: 2, Reads: 1}}}, nil
	}
	return p
}

// The version that wrote the data, or a later one, takes the host over with the data as it
// is: that of the version in place is not there, so nothing converts it.
func TestTheVersionThatWroteTheDataTakesItOver(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"1.2.0", "1.3.0"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			p := newer(t)
			p.cfg.Warden = &unanswering{p.warden, "1.0.0"} // it manages nothing
			_, err := p.installs(version)
			if !errors.As(err, new(*outcome.Own)) || linked(p.host) != version {
				t.Fatalf("%v, the link names %s", err, linked(p.host))
			}
			if j := p.journal(); j.Kind != switchlog.KindRolling || len(j.ByWay) != 0 || len(p.stages()) != 0 {
				t.Errorf("the journal is %+v, ran %q", j, p.stages())
			}
			p.wantData(dataConverted)
		})
	}
}

// An install that does not read the data names every way out, that back to the saved copy
// only where one is there that it reads, and fetches nothing.
func TestAnInstallThatDoesNotReadTheDataNamesTheWaysOut(t *testing.T) {
	t.Parallel()
	const (
		first = "Run '~/.local/share/nestbox/bin/nestbox update' to bring the newest nestbox, or '~/.local/share/nestbox/bin/nestbox install --version 1.2.0' to bring the version that wrote it"
		back  = "; '~/.local/share/nestbox/bin/nestbox install --version 1.1.0' after that goes back to this one, with the data as it was saved before the update"
		moves = ". Or move ~/.local/share/nestbox/state/nestbox.db away"
	)
	for name, kept := range map[string]bool{"a copy": true, "none": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newer(t)
			p.publishes("1.1.0", "1.0.0", 1)
			p.cfg.FormsFor = func(context.Context, map[string]int) (DataForms, error) {
				return DataForms{State: DataTooNew, By: "1.2.0", Forms: []DataForm{{Name: "the database", Have: 2, Reads: 1}}}, nil
			}
			want := first + moves
			if kept {
				p.copies("1.0.0")
				want = first + back + moves
			}
			r, err := p.installs("1.1.0")
			if err == nil || r.Code != codeDataTooNew || !strings.Contains(err.Error(), want) || fileExists(p.lay.NestboxExe("1.1.0")) {
				t.Errorf("%v; the report is %+v", err, r)
			}
		})
	}
}

// An uninstall that cannot open the records names the ways out too, and removes nothing.
func TestAnUninstallOverDataOfALaterVersionNamesTheWaysOut(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	db := m.openDB()
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE schema SET min_reader = 9, written_by = '1.2.0'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err := m.uninstall(UninstallOptions{}, "y")
	if err == nil || !strings.Contains(err.Error(), "Run 'nestbox update' to bring the newest nestbox, or 'nestbox install --version 1.2.0' to bring the version that wrote it. Or move ") || !m.sh.loaded || !fileExists(m.lay.Bin()) {
		t.Errorf("%v", err)
	}
}

// A conversion that was cut off has data of the later version in place as well, but that
// goes back when the switch is settled: the way by other releases is that of the version in
// place, and one that reads its data is not refused.
func TestTheDataOfASwitchThatWasCutOffIsNoNewerData(t *testing.T) {
	t.Parallel()
	for version, want := range map[string][]string{"1.3.0": {"1.3.0:backup", "1.2.0:convert", "1.3.0:convert"}, "1.1.0": nil} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			p := newer(t)
			p.publishes("1.1.0", "1.0.0", 1)
			p.publishes("1.2.0", "1.0.0", 2)
			p.cfg.Warden = &unanswering{p.warden, "1.0.0"}
			j := p.goesTo(switchlog.StageConvert, &switchlog.Driver{PID: 1 << 30})
			j.From, j.To, j.Caller = "1.0.0", "1.2.0", switchlog.CallerInstall
			p.saved(j, true)
			p.putJournal(j)
			forms := p.cfg.FormsFor
			p.cfg.FormsFor = func(ctx context.Context, reads map[string]int) (DataForms, error) {
				f, err := forms(ctx, reads)
				if f.State == DataTooNew {
					f.By = "1.2.0"
				}
				return f, err
			}
			var err error
			p.goesOnWhile(func() { _, err = p.installs(version) })
			if !errors.As(err, new(*outcome.Own)) || linked(p.host) != version || !slices.Equal(p.stages(), want) {
				t.Errorf("%v, the link names %s, ran %q, want %q\n%s", err, linked(p.host), p.stages(), want, p.warn)
			}
		})
	}
}

// The version in place that is installed again, and an earlier one, name the ways out as
// well; neither says that the version in place reads the data.
func TestWhateverDoesNotReadTheDataNamesTheVersionThatWroteIt(t *testing.T) {
	t.Parallel()
	const brings = "nestbox install --version 1.2.0' to bring the version that wrote it"
	for name, version := range map[string]string{"the running program": "", "the version in place": "1.0.0", "an earlier one": "0.9.0"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newer(t)
			p.publishes("0.9.0", "0.9.0", 1)
			p.publishes("1.0.0", "0.9.0", 1)
			r, err := p.installs(version)
			if err == nil || r.Code != codeDataTooNew || !strings.Contains(err.Error(), brings) || strings.Contains(err.Error(), "nestbox 1.0.0 reads it") || linked(p.host) != "1.0.0" {
				t.Errorf("%v; the report is %+v", err, r)
			}
		})
	}
}

// Where a platform brings nestbox's versions no install of one is named.
func TestOnAPlatformThatUpdatesNestboxTheUpdateIsTheWayOut(t *testing.T) {
	t.Parallel()
	p := newer(t)
	p.cfg.Platform = supervised{p.cfg.Platform}
	_, err := p.installs("")
	if err == nil || !strings.Contains(err.Error(), "Update the app to nestbox 1.2.0, which wrote it, or later") || strings.Contains(err.Error(), "--version") {
		t.Errorf("%v", err)
	}
}

// The program of the version in place is mended over data that it does not read too: its
// warden keeps the services up.
func TestADamagedProgramInPlaceIsMendedOverNewerData(t *testing.T) {
	t.Parallel()
	p := newer(t)
	p.publishes("1.0.0", "1.0.0", 1)
	p.cfg.Version = "1.2.0" // the program that is asked is another one
	p.cfg.FormsFor = func(context.Context, map[string]int) (DataForms, error) {
		return DataForms{State: DataTooNew, By: "1.2.0"}, nil
	}
	exe := p.lay.NestboxExe("1.0.0")
	p.write(exe, "half a pro")
	_, err := p.installs("1.0.0")
	if !errors.As(err, new(*outcome.Own)) || readText(t, exe) != string(p.releasedProgram("1.0.0")) {
		t.Errorf("%v", err)
	}
}

// updates is `nestbox update` on the host, as the command has it done.
func (p *publishedHost) updates() (outcome.Report, error) {
	p.t.Helper()
	p.cfg.Update = true
	return p.installs("")
}

// An update over data that the version in place does not read installs the newest release
// and is then over: what is told is an update, and nothing of an install follows.
func TestAnUpdateOverDataOfALaterVersionInstallsTheNewestRelease(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]bool{"by the keeper": true, "without an answer": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newer(t)
			if !answers {
				p.cfg.Warden = &unanswering{p.warden, "1.0.0"}
			}
			r, err := p.updates()
			if err != nil || linked(p.host) != "1.3.0" || r.Outcome != outcome.Installed || r.From != "1.0.0" || r.Version != "1.3.0" {
				t.Fatalf("%v, the link names %s, the report is %+v\n%s", err, linked(p.host), r, p.warn)
			}
			if out := p.out.String(); out != "nestbox is updated from 1.0.0 to 1.3.0. "+saysEntryOnline+"\n" {
				t.Errorf("it says %q", out)
			}
			p.wantData(dataConverted)
		})
	}
}

// Without a newer release that reads the data the update says so with the ways that are
// left, and itself is none of them.
func TestAnUpdateThatFindsNoReleaseForTheDataChangesNothing(t *testing.T) {
	t.Parallel()
	const left = "Run '~/.local/share/nestbox/bin/nestbox install --version 1.2.0' to bring the version that wrote it"
	for name, c := range map[string]struct {
		change      func(*publishedHost)
		code, error string
	}{
		"none is newer": {func(*publishedHost) {}, codeDataTooNew, "There is no newer nestbox, and the stored data was written by nestbox 1.2.0 in a later form than nestbox 1.0.0 reads (database 2, it reads 1). " + left},
		"it does not read it": {func(p *publishedHost) {
			p.publishes("1.1.0", "1.0.0", 1)
			p.cfg.FormsFor = func(context.Context, map[string]int) (DataForms, error) {
				return DataForms{State: DataTooNew, By: "1.2.0", Forms: []DataForm{{Name: "the database", Have: 2, Reads: 1}}}, nil
			}
		}, codeDataTooNew, left},
		"no release can be used": {func(p *publishedHost) {
			p.cfg.Releases = func() (*releases.Source, error) { return nil, logx.Code(errors.New("no key"), "no_release_key") }
		}, "no_release_key", "nestbox was not updated: no key"},
		"the platform updates it": {func(p *publishedHost) { p.cfg.Platform = supervised{p.svc} }, codeDataTooNew, "Update the app to nestbox 1.2.0, which wrote it, or later."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newerAlone(t)
			c.change(p)
			before := p.versionsThere()
			r, err := p.updates()
			if err == nil || r.Outcome != outcome.Failed || r.Code != c.code || !strings.Contains(err.Error(), c.error) || strings.Contains(err.Error(), "nestbox update' to") {
				t.Errorf("%v; the report is %+v", err, r)
			}
			if linked(p.host) != "1.0.0" || p.journal() != nil || !slices.Equal(p.versionsThere(), before) {
				t.Error("something was changed")
			}
		})
	}
}

// Data that this version reads is for the running nestbox to update: install does nothing.
func TestAnUpdateOverDataThatIsReadIsNotTheInstalls(t *testing.T) {
	t.Parallel()
	p := withSite(t)
	p.publishes("1.1.0", "1.0.0", 1)
	p.cfg.Forms = func(context.Context) (DataForms, error) { return DataForms{}, nil }
	r, err := p.updates()
	if !errors.Is(err, outcome.ErrNoNewerData) || r.Outcome != "" || linked(p.host) != "1.0.0" || p.out.Len()+p.warn.Len() != 0 {
		t.Errorf("%v, the report is %+v, it says %s%s", err, r, p.out, p.warn)
	}
}
