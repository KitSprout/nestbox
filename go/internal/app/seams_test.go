package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/switchlog"
)

func TestTheStandInReleaseSitesAreHonouredOnlyInTheTestsOwnBuild(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key.asc")
	if err := os.WriteFile(keyFile, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{releaseSiteEnv: "http://127.0.0.1:1", releaseRepoEnv: "test/nestbox",
		releaseKeyEnv: "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=", claudeSiteEnv: "http://127.0.0.1:2",
		claudeKeyEnv: keyFile, claudeFingerprintEnv: "ABCD"}
	getenv := func(k string) string { return env[k] }
	if _, standIns := wardenModules(getenv, false); len(standIns) != 0 {
		t.Fatalf("a release build took stand-in sites: %v", standIns)
	}
	_, standIns := wardenModules(getenv, true)
	slices.Sort(standIns)
	if !slices.Equal(standIns, []string{"claudever", "selfupdate"}) {
		t.Fatalf("test build stand-ins %v", standIns)
	}
	if _, standIns := wardenModules(func(string) string { return "" }, true); len(standIns) != 0 {
		t.Fatalf("stand-ins without their variables: %v", standIns)
	}
}

func TestTheUnraidRootStandInIsHonouredOnlyInTheTestsOwnBuild(t *testing.T) {
	getenv := func(k string) string {
		if k == unraidRootEnv {
			return t.TempDir()
		}
		return ""
	}
	if _, standIns := wardenModules(getenv, false); len(standIns) != 0 {
		t.Fatalf("a release build took the stand-in root: %v", standIns)
	}
	if _, standIns := wardenModules(getenv, true); !slices.Equal(standIns, []string{"bootfile"}) {
		t.Fatalf("test build stand-ins %v", standIns)
	}
}

func TestTheWardenTimerScaleIsHonouredOnlyInTheTestsOwnBuild(t *testing.T) {
	getenv := func(k string) string {
		if k == wardenScaleEnv {
			return "0.05"
		}
		return ""
	}
	if got := wardenScale(getenv, false); got != 1 {
		t.Fatalf("a release build scaled the warden's waits: %v", got)
	}
	if got := wardenScale(getenv, true); got != 0.05 {
		t.Fatalf("test build scale %v", got)
	}
	if got := wardenScale(func(string) string { return "-3" }, true); got != 1 {
		t.Fatalf("a bad scale %v", got)
	}
	if _, standIns := wardenModules(getenv, false); len(standIns) != 0 {
		t.Fatalf("a release build took the scale: %v", standIns)
	}
	_, standIns := wardenModules(getenv, true)
	slices.Sort(standIns)
	if !slices.Equal(standIns, []string{"claudever", "online", "selfupdate"}) {
		t.Fatalf("test build stand-ins %v", standIns)
	}
}

func TestTheStepsOfASwitchAreSteeredOnlyInTheTestsOwnBuild(t *testing.T) {
	file := filepath.Join(t.TempDir(), "at")
	if err := os.WriteFile(file, []byte("backup/copying the files full\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == switchAtEnv {
			return file
		}
		return ""
	}
	if at := steeredPoints(getenv, false, "backup"); at != nil {
		t.Fatal("a release build is steered")
	}
	at := steeredPoints(getenv, true, "backup")
	if err := at("copying the database"); err != nil {
		t.Errorf("another point: %v", err)
	}
	if err := at("copying the files"); err == nil || switchlog.CodeOf(switchlog.ErrorLine(err)) != switchlog.CodeNoSpace {
		t.Errorf("the disk is not full: %v", err)
	}
}
