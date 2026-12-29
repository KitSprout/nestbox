package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/folders"
	"nestbox/internal/hook"
	"nestbox/internal/layout"
	"nestbox/internal/setup/records"
	"nestbox/internal/store"
)

// recordEntry writes the place install records for the entry into the
// database of lay, as install does.
func recordEntry(t *testing.T, lay layout.Layout, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.DB()), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(records.Module()); err != nil {
		t.Fatal(err)
	}
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO setup_steps (name, value, at) VALUES ('entry_dir', ?, 0)`,
			`{"path":"`+path+`","created":false}`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryRoleFindsTheEntryAtThePlaceInstallRecorded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv(layout.SystemServiceEnvVar, "")
	// Before any install: the default place.
	lay, err := osEnv{}.Layout()
	if err != nil {
		t.Fatal(err)
	}
	if lay.Entry != lay.DefaultEntry() {
		t.Fatalf("before install the entry is at %s, want the default %s", lay.Entry, lay.DefaultEntry())
	}
	given := filepath.Join(home, "elsewhere", "entry")
	recordEntry(t, lay, given)
	// The warden, keeper and tool process take their layout here; the command
	// line and install build theirs the same way. The hook uses no entry.
	if lay, err := (osEnv{}).Layout(); err != nil || lay.Entry != given {
		t.Errorf("the roles' layout has the entry at %s (%v), want %s", lay.Entry, err, given)
	}
	if lay, err := hostLayout(); err != nil || lay.Entry != given {
		t.Errorf("the command line's layout has the entry at %s (%v), want %s", lay.Entry, err, given)
	}
	cfg, err := installConfig(nil, io.Discard, io.Discard, cli.SetupOptions{})
	if err != nil || cfg.Layout.Entry != given {
		t.Errorf("install's layout has the entry at %s (%v), want %s", cfg.Layout.Entry, err, given)
	}
}

// The hook runs at every turn and uses neither the entry nor anything else the
// database holds. A named pipe in the database's place makes any opening of it
// wait for ever.
func TestTheHookRunsWithoutOpeningTheDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv(layout.SystemServiceEnvVar, "")
	lay, err := hostLayout()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lay.DB()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(lay.DB(), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- Main([]string{"hook", hook.SelfTestEvent}, &out, &errOut) }()
	select {
	case code := <-done:
		if code != 0 || !strings.Contains(out.String(), `"ok":true`) {
			t.Fatalf("exit %d, stdout %q", code, out.String())
		}
	case <-clock.Real().NewTimer(2 * time.Second).C():
		t.Fatal("the hook opened the database")
	}
}

func TestInstallIsGivenTheEntryOptionTheListedFoldersAndTheEntrysText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv(layout.SystemServiceEnvVar, "")
	lay, err := hostLayout()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lay.FolderSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	list := "schema = 2\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\n"
	if err := os.WriteFile(lay.FolderSettings(), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := installConfig(nil, io.Discard, io.Discard, cli.SetupOptions{Entry: "/x/entry"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Entry != "/x/entry" || len(cfg.Listed) != 1 || cfg.Listed[0] != "/srv/web" ||
		!bytes.Equal(cfg.EntryText, folders.EntryText()) || len(cfg.EntryText) == 0 || cfg.OwnText == nil || !cfg.OwnText(cfg.EntryText) {
		t.Fatalf("install is given entry %q, listed %v, text %q", cfg.Entry, cfg.Listed, cfg.EntryText)
	}
}

func TestTheInstallCommandPassesItsEntryOptionAndUninstallItsPurge(t *testing.T) {
	var got []cli.SetupOptions
	run := func(args ...string) int {
		var out, errOut bytes.Buffer
		return cli.Run(cli.Env{Decls: programDecls(), Client: &recordingClient{}, Stdout: &out, Stderr: &errOut, Terminal: true,
			Zone: time.UTC, Setup: func(_ string, o cli.SetupOptions) (int, string, error) { got = append(got, o); return 0, "", nil }}, args)
	}
	if code := run("install", "--entry", "/x/entry"); code != 0 {
		t.Fatalf("install --entry exited %d", code)
	}
	if code := run("uninstall", "--purge"); code != 0 {
		t.Fatalf("uninstall --purge exited %d", code)
	}
	if len(got) != 2 || got[0].Entry != "/x/entry" || got[1] != (cli.SetupOptions{Purge: true}) {
		t.Fatalf("the steps were given %+v", got)
	}
	if code := run("install", "--entry"); code != 2 {
		t.Errorf("install --entry without a path exited %d, want 2", code)
	}
}
