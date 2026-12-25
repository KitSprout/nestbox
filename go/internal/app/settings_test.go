package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/folders"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
)

func writeHostFile(t *testing.T, lay layout.Layout, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.HostSettings()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsx.WriteFile(lay.HostSettings(), []byte("schema = 1\n"+text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheWardenStartsWithTheValuesOfTheSettingsFiles(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "[folders]\nadd_wait = \"5m\"\n")
	set := loadSettings(lay, nil, nil)
	if set == nil {
		t.Fatal("no settings were read")
	}
	if got := folders.AddWait(set); got != 5*time.Minute {
		t.Fatalf("folders.add_wait = %v, want the 5m of the file", got)
	}
}

func TestAnInvalidSettingsFileLeavesTheDefaultsAndSaysWhy(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "[folders]\nadd_wait = \"never\"\n")
	sink := &logtest.Sink{}
	if set := loadSettings(lay, logx.New(sink, clock.Real(), nil, "warden"), nil); set != nil {
		t.Fatal("an invalid file was applied")
	}
	if len(sink.Find("warden", "warden.settings", "settings_invalid", "")) == 0 {
		t.Fatalf("the log has no reason for the defaults: %v", sink.Records())
	}
}

func TestNoSettingsFilesGiveTheDefaults(t *testing.T) {
	set := loadSettings(tempLayout(t), nil, nil)
	if set == nil || folders.AddWait(set) != 3*time.Minute {
		t.Fatalf("settings %v, want the defaults", set)
	}
}

func TestAnInvalidSettingsFileGivesInstallTheDefaultWait(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "[folders]\nadd_wait = \"never\"\n")
	if got := folders.AddWait(settingsOrDefaults(lay, nil)); got != 3*time.Minute {
		t.Fatalf("wait %v, want the default of 3m", got)
	}
}

func TestTheWardensFirstReadingTakesTheConfirmedCopyNotAnUnconfirmedEdit(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "[folders]\nadd_wait = \"5m\"\n")
	if err := os.MkdirAll(lay.Confirmed(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsx.WriteFile(filepath.Join(lay.Confirmed(), "host.toml"), []byte("schema = 1\n[folders]\nadd_wait = \"4m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := loadSettings(lay, nil, nil)
	if set == nil || folders.AddWait(set) != 4*time.Minute {
		t.Fatalf("folders.add_wait = %v, want the 4m of the confirmed copy", folders.AddWait(set))
	}
}

func TestAConfirmedValueThisVersionCannotUseKeepsTheRestInForceFromTheStart(t *testing.T) {
	lay := tempLayout(t)
	if err := os.MkdirAll(lay.Confirmed(), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, text := range map[string]string{"host.toml": "schema = 1\n[folders]\nadd_wait = \"4m\"\n[update]\nclaude = \"never\"\n",
		"folders.toml": "schema = 1\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\ncapacity = \"many\"\n"} {
		if err := fsx.WriteFile(filepath.Join(lay.Confirmed(), f), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set := loadSettings(lay, nil, nil)
	if set == nil || !set.HasFolder("web") || folders.AddWait(set) != 4*time.Minute {
		t.Fatalf("settings %v, want the folder and the 4m", set)
	}
}

func TestTheKeepersLogSettingsTakeTheConfirmedCopyNotAnUnconfirmedEdit(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "[log]\ndebug = [\"online\"]\n")
	sink, err := logx.OpenFile(lay.KeeperLog(), clock.Real(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	levels := logx.NewLevels()
	tuneKeeperLogs(lay, sink, levels, nil)
	if !levels.Debug(clock.Real().Now(), "online", "") {
		t.Fatal("without a confirmed copy the file is read")
	}
	if err := os.MkdirAll(lay.Confirmed(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsx.WriteFile(filepath.Join(lay.Confirmed(), "host.toml"), []byte("schema = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tuneKeeperLogs(lay, sink, levels, nil)
	if levels.Debug(clock.Real().Now(), "online", "") {
		t.Fatal("the keeper took the debug selector of an unconfirmed edit")
	}
}

func TestAnUnknownSettingsKeyIsLoggedOnceByTheWardenAndTheRestApplies(t *testing.T) {
	lay := tempLayout(t)
	writeHostFile(t, lay, "future_key = 1\n[folders]\nadd_wait = \"5m\"\n")
	sink := &logtest.Sink{}
	log := logx.New(sink, clock.Real(), nil, "warden")
	unknown := &settingsfile.UnknownKeys{}
	set := loadSettings(lay, log, unknown)
	if set == nil || folders.AddWait(set) != 5*time.Minute {
		t.Fatalf("settings %v, want the 5m of the file", set)
	}
	count := func() int { return len(sink.Find("", "settings.load", "unknown_key", "")) }
	if n := count(); n != 1 {
		t.Fatalf("%d unknown_key lines at the start, want 1: %v", n, sink.Records())
	}
	reg, err := programRegistry()
	if err != nil {
		t.Fatal(err)
	}
	files := settingsfile.Files{Layout: lay, Registry: reg, Log: log, Unknown: unknown}
	if _, err := files.Read(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("a reload logged the same key again (%d lines)", n)
	}
	writeHostFile(t, lay, "future_key = 1\nother_future_key = 2\n")
	if _, err := files.Read(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("%d lines after a new unknown key, want 2", n)
	}
	// Every other role reads the files without logging the key.
	other := &logtest.Sink{}
	if settingsOrDefaults(lay, logx.New(other, clock.Real(), nil, "hook")) == nil ||
		len(other.Find("", "settings.load", "unknown_key", "")) != 0 {
		t.Fatalf("another role logged the key: %v", other.Records())
	}
}
