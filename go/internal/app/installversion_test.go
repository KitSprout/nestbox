package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// Without a stand-in the tests' own build has no key, so that it can install nothing
// from the official site; a release does not look at the stand-in's variables.
func TestInstallFetchesFromTheSiteOfItsBuild(t *testing.T) {
	t.Parallel()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewNestbox(t)
	site.Publish("1.1.0", []byte("a program"))
	named := func(key string) func(string) string {
		return func(name string) string {
			return map[string]string{releaseSiteEnv: site.URL, releaseRepoEnv: fakerelease.NestboxRepo, releaseKeyEnv: key}[name]
		}
	}
	clk := clock.Real()
	src, err := installSite(named(site.KeyBase64()), true, clk)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := src.List(ctx); err != nil || len(list) != 1 || list[0].Version != "1.1.0" {
		t.Errorf("the stand-in lists %v, %v", list, err)
	} else if _, err := src.Read(ctx, list[0]); err != nil {
		t.Errorf("its release is refused: %v", err)
	}
	// The stand-in's release under another key is refused.
	if src, err = installSite(named(base64.StdEncoding.EncodeToString(pub)), true, clk); err != nil {
		t.Fatal(err)
	}
	if list, err := src.List(ctx); err != nil {
		t.Fatal(err)
	} else if _, err := src.Read(ctx, list[0]); err == nil {
		t.Error("a release signed by another key is taken")
	}
	for _, env := range []func(string) string{func(string) string { return "" }, named("no key")} {
		if _, err := installSite(env, true, clk); logx.CodeOf(err) != api.ReasonNoKey {
			t.Errorf("without a stand-in: %v", err)
		}
	}
	if src, err := installSite(named(site.KeyBase64()), false, clk); err != nil && logx.CodeOf(err) != api.ReasonNoKey {
		t.Errorf("a release: %v", err)
	} else if err == nil && src == nil {
		t.Error("a release has no site")
	}
}

// What a published program reads is held against the data that is there.
func TestInstallJudgesTheFormsForAPublishedProgram(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	linkTo(t, lay, "0.4.1")
	for name, c := range map[string]struct {
		reads map[string]int
		want  config.DataState
		forms int
	}{
		"the same":              {map[string]int{"database": 1, "settings": 1}, config.DataFits, 0},
		"later ones":            {map[string]int{"database": 2, "settings": 2}, config.DataOlder, 2},
		"before the database's": {map[string]int{"database": 0, "settings": 1}, config.DataTooNew, 1},
		"some of each":          {map[string]int{"database": 0, "settings": 2}, config.DataTooNew, 1},
		"none that is there":    {map[string]int{"other": 1}, config.DataFits, 0},
	} {
		got, err := installFormsFor(lay)(context.Background(), c.reads)
		if err != nil || got.State != c.want || len(got.Forms) != c.forms || (got.By == "0.4.1") != (c.want == config.DataTooNew) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// The settings do not say who wrote them, and the version in place did not.
	for _, f := range []string{lay.HostSettings(), filepath.Join(lay.Confirmed(), "host.toml")} {
		putFile(t, f, "schema = 9\n")
	}
	if got, err := installFormsFor(lay)(context.Background(), map[string]int{"database": 1, "settings": 2}); err != nil || got.State != config.DataTooNew || got.By != "" {
		t.Errorf("settings of a later form: %+v, %v", got, err)
	}
	if got, err := installFormsFor(layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")})(context.Background(), map[string]int{"database": 2}); err != nil || got.State != config.DataFits {
		t.Errorf("no data: %+v, %v", got, err)
	}
}

// The program that is brought is asked about each installed extension, those of an earlier
// version's records too, by the folder of its code; without one nothing is started.
func TestInstallHasTheProgramCheckEveryExtension(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	asked := filepath.Join(t.TempDir(), "asked")
	exe := filepath.Join(t.TempDir(), "nestbox")
	progtest.Script(t, exe, `case "$1" in
version) echo '{"version": "1.1.0", "words": ["relay"]}' ;;
extensions) echo "$3" >>'`+asked+`'
  case "$3" in
  */mail/*) echo '{"ok": false, "problems": ["it needs nestbox 9"]}'; exit 1 ;;
  *) echo '{"ok": true}' ;;
  esac ;;
esac
`)
	rest, err := checkExtensions(lay, clock.Real())(ctx, exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rest {
		got[r.Name] = r.Line("1.1.0")
	}
	b, _ := os.ReadFile(asked)
	if !strings.Contains(got["mail"], "it needs nestbox 9") || !strings.Contains(got["relay"], "--as") || !strings.Contains(string(b), lay.Extension("mail")) {
		t.Errorf("rests: %q; asked was\n%s", got, b)
	}
	if installed, err := installedExtensions(lay, readerVersion); err != nil || len(installed) < 3 || installed["torn"].Unread == "" || installed["mail"].Source.Address == "" {
		t.Errorf("installed: %+v, %v", installed, err)
	}
	putFile(t, lay.DB(), "no database")
	var unread *config.ExtensionsUnread
	if _, err := checkExtensions(lay, clock.Real())(ctx, exe, nil); !errors.As(err, &unread) {
		t.Errorf("with a database that cannot be read: %v", err)
	}
	none := layout.Layout{Home: t.TempDir(), Data: filepath.Join(t.TempDir(), "nestbox")}
	if rest, err := checkExtensions(none, clock.Real())(ctx, "/no/such/program", nil); err != nil || len(rest) != 0 {
		t.Errorf("without extensions: %v, %v", rest, err)
	}
}

// The program that goes on is given what this one was asked, but for the version: it is it.
func TestAnotherProgramsInstallIsGivenTheSameOptions(t *testing.T) {
	t.Parallel()
	if got := installArgs(cli.SetupOptions{Entry: "/work/entry", JSON: true, Version: "1.1.0"}); !slices.Equal(got, []string{"install", "--entry", "/work/entry", "--json"}) {
		t.Errorf("%q", got)
	}
	if got := installArgs(cli.SetupOptions{Version: "1.1.0"}); !slices.Equal(got, []string{"install"}) {
		t.Errorf("%q", got)
	}
	if err := becomes(filepath.Join(t.TempDir(), "gone"), []string{"install"}); err == nil || !strings.Contains(err.Error(), "could not be started") {
		t.Errorf("a program that is not there: %v", err)
	}
}

// What a switch leaves for the program that goes on is told to it alone, and to no process
// that it starts.
func TestAnInstallIsToldOfTheSwitchBeforeIt(t *testing.T) {
	t.Setenv(installAfterEnv, `{"switch": "sw-1", "online": ["entry", "web"]}`)
	if a := takeAfter(); a == nil || a.Switch != "sw-1" || !slices.Equal(a.Online, []string{"entry", "web"}) {
		t.Errorf("%+v", a)
	}
	if _, set := os.LookupEnv(installAfterEnv); set {
		t.Error("the variable stays")
	}
	for _, text := range []string{"", "nonsense", "{}"} {
		t.Setenv(installAfterEnv, text)
		if a := takeAfter(); a != nil {
			t.Errorf("%q: %+v", text, a)
		}
	}
	exe := filepath.Join(t.TempDir(), "nestbox")
	putFile(t, exe, "#!/bin/sh\n")
	if err := goOnWith(&outcome.Own{Exe: exe, After: &outcome.After{Switch: "sw-1"}}, cli.SetupOptions{}); err == nil {
		t.Error("a file that may not be run is run")
	}
}

// A database that a version before this one kept, whose tables have not every column that
// this one's have, is read as it is: nothing has converted it before the install asks.
func TestInstallReadsTheExtensionsOfTablesBeforeItsOwn(t *testing.T) {
	t.Parallel()
	for n := 1; n <= len(tables.Migrations); n++ {
		lay := layout.Layout{Home: t.TempDir(), Data: filepath.Join(t.TempDir(), "nestbox")}
		db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", OwnTables: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(store.Module{Name: tables.Module, Migrations: tables.Migrations[:n]}); err != nil {
			t.Fatal(err)
		}
		if err := db.Tx(ctx, func(tx *store.Tx) error {
			_, err := tx.Exec(`INSERT INTO extensions_installed (name, revision, source_kind, source, version, choices) VALUES ('notes', 1, 'git', 'https://example.com/notes', '1.2.0', '{}')`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := installedExtensions(lay, readerVersion)
		if r := got["notes"]; err != nil || len(got) != 1 || r.Version != "1.2.0" || r.Source.Address != "https://example.com/notes" || r.Unread != "" {
			t.Errorf("after %d of its migrations: %+v, %v", n, got, err)
		}
	}
}

// A way back goes by the forms of the data that is there, by each saved copy, one whose
// list cannot be read too, and by the versions in use.
func TestAWayBackGoesByWhatIsOnTheHost(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	linkTo(t, lay, "0.4.1")
	name := switchlog.NewSet(clock.Real().Now(), "0.4.1")
	if err := os.MkdirAll(lay.BackupSet(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchlog.WriteList(lay.BackupSet(name), &switchlog.List{ID: name, Formats: map[string]int{"database": 1}}); err != nil {
		t.Fatal(err)
	}
	torn := switchlog.NewSet(clock.Real().Now(), "0.4.0")
	putFile(t, filepath.Join(lay.BackupSet(torn), "manifest.json"), "{")
	in, err := installBack(lay)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	forms := map[string]goback.Form{}
	for _, f := range in.Forms {
		forms[f.Name] = f
	}
	if d, s := forms["database"], forms["settings"]; d.Have != 1 || !d.InCopy || s.Have != 1 || !s.InCopy || forms["spool"].InCopy {
		t.Errorf("the forms are %+v", in.Forms)
	}
	copies := map[string]goback.Copy{}
	for _, c := range in.Copies {
		copies[c.Name] = c
	}
	if len(copies) != 2 || copies[name].List == nil || copies[torn].Err == nil {
		t.Errorf("the copies are %+v", in.Copies)
	}
	if _, there := in.InUse.Extensions["mail"]; !there || in.InUse.Nestbox != "0.4.1" || in.InUse.ClaudeCode == "" {
		t.Errorf("in use are %+v", in.InUse)
	}
}

// The answer of an install that needs a yes has the time of the copy.
func TestAnInstallThatNeedsAYesSaysOfWhenTheCopyIs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 14, 10, 0, 0, time.UTC)
	f := installForm(outcome.Report{Outcome: outcome.NeedsConfirmation, CopyAt: at,
		Extensions: []switchlog.Extension{{Name: "notes", Version: "1.2.0", Problems: []string{"it needs nestbox 0.5.0", "go.sh is missing"}}}})
	if f.Outcome != "needs_confirmation" || f.CopyAt == nil || *f.CopyAt != "2026-12-09T14:10:00Z" ||
		!slices.Equal(f.Extensions, []console.InstallExtension{{Name: "notes", Version: "1.2.0", Reason: "it needs nestbox 0.5.0; go.sh is missing"}}) {
		t.Errorf("%+v", f)
	}
	if f := installForm(outcome.Report{Outcome: outcome.Installed}); f.CopyAt != nil {
		t.Errorf("%+v", f)
	}
}

// An earlier program that is run to go back finds what is there in a database of a later
// form too, which it does not read as its own; where nothing can be read of it the way
// back is there all the same.
func TestAWayBackIsFoundOverADatabaseOfALaterForm(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Home: t.TempDir(), Data: filepath.Join(t.TempDir(), "nestbox")}
	db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.6.0", OwnTables: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(store.Module{Name: tables.Module, Migrations: tables.Migrations}); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO extensions_installed (name, revision, source_kind, source, version, choices) VALUES ('notes', 1, 'git', 'x', '1.2.0', '{}'), ('mine', 1, 'folder', '/x', '', '{}')`)
		if err == nil {
			_, err = tx.Exec(`UPDATE schema SET min_reader = 9`)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	in, err := installBack(lay)(ctx)
	if err != nil || in.InUse.Extensions["notes"] != "1.2.0" || in.InUse.Extensions["mine"] != "" || len(in.InUse.Extensions) != 2 {
		t.Errorf("%+v, %v", in, err)
	}
	if !slices.Contains(in.Forms, goback.Form{Name: "database", Have: 9, InCopy: true}) {
		t.Errorf("the forms are %+v", in.Forms)
	}
	// Extensions of a copy are looked for where that version was fetched to, also one that
	// runs in a folder by now; nothing is asked where the copy names none.
	asked := filepath.Join(t.TempDir(), "asked")
	exe := filepath.Join(t.TempDir(), "nestbox")
	progtest.Script(t, exe, "case \"$1\" in version) echo '{\"version\": \"0.5.0\"}' ;; *) echo \"$3\" >>'"+asked+"'; echo '{\"ok\": true}' ;; esac\n")
	check := checkExtensions(lay, clock.Real())
	if _, err := check(ctx, exe, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(asked); len(b) != 0 {
		t.Errorf("asked was %s", b)
	}
	if _, err := check(ctx, exe, map[string]string{"mine": "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(asked); strings.TrimSpace(string(b)) != lay.ExtensionVersion("mine", "1.0.0") {
		t.Errorf("asked was %s", b)
	}
}

// The warden names the way back to a saved copy only where this program would go it.
func TestACopyThatThisVersionReadsIsAWayBack(t *testing.T) {
	t.Parallel()
	for form, want := range map[int]bool{readerVersion: true, 9: false} {
		lay := layout.Layout{Home: t.TempDir(), Data: filepath.Join(t.TempDir(), "nestbox")}
		db, err := store.Open(lay, store.Options{Reader: 9, Version: "9.0.0", OwnTables: true})
		if err == nil {
			err = db.Tx(ctx, func(tx *store.Tx) error {
				_, err := tx.Exec(`UPDATE schema SET min_reader = 9`)
				return err
			})
		}
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
		if kept, err := keptCopy(lay, "9.0.0"); kept || err != nil {
			t.Errorf("a way back without a copy: %v", err)
		}
		name := switchlog.NewSet(clock.Real().Now(), version)
		if err := os.MkdirAll(lay.BackupSet(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := switchlog.WriteList(lay.BackupSet(name), &switchlog.List{ID: name, Versions: switchlog.Versions{Nestbox: "0.5.0"}, Formats: map[string]int{"database": form, "settings": 2}}); err != nil {
			t.Fatal(err)
		}
		if got, err := keptCopy(lay, "9.0.0"); got != want || err != nil {
			t.Errorf("a copy of form %d: %v, %v", form, got, err)
		}
	}
}
