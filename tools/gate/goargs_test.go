package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// plantedRace changes a buffer of its own while the SQLite driver reads it for
// a query. Neither side waits for the other, so the detector sees the race
// whichever comes first.
const plantedRace = `package plantedrace

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestPlanted(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	buf := make([]byte, 4096)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range buf {
			buf[i] = 1
		}
	}()
	var n int
	if err := db.QueryRow("select length(?)", buf).Scan(&n); err != nil || n != len(buf) {
		t.Errorf("length %d, %v", n, err)
	}
	<-done
}
`

// program returns an env over the program itself.
func program(t *testing.T) *env {
	t.Helper()
	e, err := newEnv(&bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestARaceOnABufferGivenToSQLiteIsFound(t *testing.T) {
	t.Parallel()
	e := program(t)
	// The test is laid over the program's module, which holds the driver, in a
	// folder without a package; nothing is written there.
	dir := t.TempDir()
	writeFile(t, dir, "planted_test.go", plantedRace)
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {
		filepath.Join(e.goDir, "internal", "planted_test.go"): filepath.Join(dir, "planted_test.go"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "overlay.json", string(overlay))
	args := slices.Concat([]string{"test", "-count=1", "-vet=off", "-overlay=" + filepath.Join(dir, "overlay.json")}, raceArgs(),
		[]string{"./internal"})
	out, err := e.command(e.goDir, raceEnv(""), "go", args...)
	if err == nil || !strings.Contains(out, "WARNING: DATA RACE") || !strings.Contains(out, "--- FAIL: TestPlanted") {
		t.Errorf("the planted race was not found (%v):\n%s", err, out)
	}
	if strings.Contains(out, "length ") {
		t.Errorf("the query itself failed:\n%s", out)
	}
}

// go test says nothing about a flag for a package that is not there, so one
// that was renamed would be watched again without a word.
func TestThePackagesLeftOutOfTheRaceRunAreTheProgramsOwn(t *testing.T) {
	t.Parallel()
	e := program(t)
	out, err := e.command(e.goDir, nil, "go", "list", "-deps", ".")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	deps := strings.Fields(out)
	for _, pkg := range unwatched {
		if !slices.Contains(deps, pkg) {
			t.Errorf("the program does not use %s", pkg)
		}
	}
}

func TestTheWorkflowRunsTheTestsWithTheGatesArguments(t *testing.T) {
	e := program(t)
	for name, want := range map[string]string{
		"race":        "-race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc=-race=false",
		"integration": "-parallel=12",
	} {
		var out, errOut bytes.Buffer
		if code := run([]string{"goargs", name}, &out, &errOut); code != 0 || out.String() != want+"\n" {
			t.Errorf("goargs %s = %d, %q, %q; want %q", name, code, out.String(), errOut.String(), want)
		}
	}
	src, err := os.ReadFile(filepath.Join(e.root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"race", "integration"} {
		want := "args=$(cd ../tools/gate && go run . goargs " + name + ")\n          go test $args -count=1 "
		if strings.Count(string(src), want) != 1 {
			t.Errorf("ci.yml does not run its %s tests with the arguments of the gate: no lines %q", name, want)
		}
	}
	for _, own := range []string{"-race", "-parallel", "-gcflags"} {
		if strings.Contains(string(src), own) {
			t.Errorf("ci.yml has %q of its own", own)
		}
	}
}
