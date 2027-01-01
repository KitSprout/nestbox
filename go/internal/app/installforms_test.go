package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/folders"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/switchlog"
)

func linkTo(t *testing.T, lay layout.Layout, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(lay.Bin())
	if err := os.Symlink(lay.NestboxExe(version), lay.Bin()); err != nil {
		t.Fatal(err)
	}
}

// Install converts the data of the oldest version it can and refuses that of
// one before it, whose forms have the same numbers, naming the version to
// install first.
func TestInstallJudgesTheFormsOfTheHost(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	for version, want := range map[string]config.DataForms{
		ConvertsFrom(): {State: config.DataOlder}, "9.0.0": {State: config.DataOlder}, "0.4.0": {State: config.DataTooOld, By: ConvertsFrom()},
	} {
		linkTo(t, lay, version)
		got, err := installForms(lay)(context.Background())
		if err != nil || got.State != want.State || got.By != want.By || len(got.Forms) != 0 {
			t.Errorf("data of %s: %+v, %v", version, got, err)
		}
	}
	empty := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	if got, err := installForms(empty)(context.Background()); err != nil || got.State != config.DataFits {
		t.Errorf("no data: %+v, %v", got, err)
	}
}

func TestInstallNamesTheFormsItDoesNotRead(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	linkTo(t, lay, ConvertsFrom())
	if err := os.MkdirAll(lay.Confirmed(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{lay.HostSettings(), filepath.Join(lay.Confirmed(), "host.toml")} {
		if err := os.WriteFile(p, []byte("schema = 9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := installForms(lay)(context.Background())
	if err != nil || got.State != config.DataTooNew || len(got.Forms) != 1 || got.Forms[0].Name != "settings" || got.Forms[0].Have != 9 {
		t.Errorf("%+v, %v", got, err)
	}
}

// The settings of an earlier form are read before anything is converted, so
// that install knows the listed folders; the files stay as they are.
func TestInstallReadsSettingsOfAnEarlierForm(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	text := "schema = 1\n[[folder]]\npath = \"/Users/you/web\"\nshort = \"web\"\n"
	if err := os.MkdirAll(filepath.Dir(lay.FolderSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lay.FolderSettings(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := folders.ListedPaths(installSettings(lay)); !slices.Equal(got, []string{"/Users/you/web"}) {
		t.Errorf("listed: %v", got)
	}
	if b, _ := os.ReadFile(lay.FolderSettings()); string(b) != text {
		t.Errorf("the file was changed: %s", b)
	}
}

// The size install checks the disk for is that of the copy made afterwards.
func TestTheSizeOfTheCopyIsKnownBefore(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	before, err := installSetSize(lay)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	j := save(t, newSwitching(lay))
	l, err := switchlog.ReadList(lay.BackupSet(j.Set))
	if err != nil || l == nil {
		t.Fatal(l, err)
	}
	var size int64
	for _, f := range l.Files {
		size += f.Size
	}
	if before < size {
		t.Errorf("the check counts %d bytes, the copy holds %d", before, size)
	}
}

// What the log of a database behind a link holds counts too.
func TestTheSizeOfTheCopyCountsTheLogOfALinkedDatabase(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	to := filepath.Join(t.TempDir(), "own.db")
	if err := errors.Join(os.Rename(lay.DB(), to), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	before, err := installSetSize(lay)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, to+"-wal", "a log of 20 bytes...")
	if after, err := installSetSize(lay)(context.Background()); err != nil || after != before+20 {
		t.Errorf("%d bytes, %d without the log: %v", after, before, err)
	}
}

// A form that cannot be read is no reason to go on: what the data is stays
// unknown.
func TestInstallRefusesFormsThatCannotBeRead(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes and reads where the mode forbids it")
	}
	lay := form1Location(t)
	if err := os.Chmod(lay.DB(), 0); err != nil {
		t.Fatal(err)
	}
	if got, err := installForms(lay)(context.Background()); err == nil || !strings.Contains(err.Error(), "database") {
		t.Errorf("%+v, %v", got, err)
	}
}

// The processes to wait for are those of the version bin/nestbox names: each
// keeper writes its own file, and the other's is from an earlier time.
func TestTheKeepersProcessesAreReadFromTheFileOfTheVersionInPlace(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	if err := os.MkdirAll(filepath.Dir(lay.KeeperFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(lay.KeeperFile(), `{"schema":1,"warden":{"pid":50,"pgid":50}}`)
	write(lay.KeeperState(), `{"schema":1,"warden":{"pid":41,"pgid":41}}`)
	for version, want := range map[string]int{"0.4.1": 41, "0.5.0": 50, "0.6.0": 50} {
		linkTo(t, lay, version)
		if got := keeperProcs(lay).Warden; got == nil || got.PID != want {
			t.Errorf("%s: %+v, want pid %d", version, got, want)
		}
	}
	_ = os.Remove(lay.KeeperState())
	linkTo(t, lay, "0.4.1")
	if got := keeperProcs(lay).Warden; got == nil || got.PID != 50 {
		t.Errorf("without its own file: %+v", got)
	}
}

// Data from before the present names is refused without a version to go to
// first, since none converts it, and without a word on deleting it.
func TestInstallNamesNoVersionForDataNoneConverts(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	db := openRaw(t, lay.DB())
	if _, err := db.Exec(`UPDATE schema SET version = 1, written_by = '0.1.0' WHERE module = 'store'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	got, err := installForms(lay)(context.Background())
	if err != nil || got.State != config.DataTooOld || got.By != "" ||
		!strings.Contains(got.Why, "no release converts this data") || strings.Contains(got.Why, "purge") {
		t.Errorf("%+v, %v", got, err)
	}
}
