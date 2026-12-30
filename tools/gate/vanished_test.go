package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// goneTests are a package whose test TestGoes ends the process as how says; others are the
// tests before it. go test says ok for it, though the last one never begins.
func goneTests(others, how string) string {
	return `package gone

import (
	"syscall"
	"testing"
)

var path = "/bin/sh"

func TestDone(t *testing.T) { t.Run("a case", func(*testing.T) {}) }
` + others + `
func TestGoes(t *testing.T) { ` + how + ` }

func TestNeverBegins(*testing.T) { _ = syscall.Getpid() }
`
}

func TestAPackageWhoseTestsVanishFails(t *testing.T) {
	t.Parallel()
	const waits = "func TestWaits(t *testing.T) { t.Parallel() }\n"
	const exec = `_ = syscall.Exec(path, []string{"sh", "-c", "exit 0"}, nil); t.Fatal("it goes on")`
	for name, c := range map[string]struct{ others, how, want string }{
		"another program, with one that waits": {waits, exec, "2 of the 4 tests and cases that began have no end, so its process did not end by itself. Under way: TestGoes. Waiting: TestWaits."},
		"another program":                      {"", exec, "1 of the 3 tests and cases that began have no end, so its process did not end by itself. Under way: TestGoes."},
		"another program, in a case":           {"", `t.Run("b", func(t *testing.T) { ` + exec + ` })`, "2 of the 4 tests and cases that began have no end, so its process did not end by itself. Under way: TestGoes, TestGoes/b."},
		"the end with 0":                       {waits, "syscall.Exit(0)", "2 of the 4 tests and cases that began have no end, so its process did not end by itself. Under way: TestGoes. Waiting: TestWaits."},
		"nothing of it":                        {waits, "t.SkipNow()", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeFile(t, root, filepath.Join("go", "go.mod"), "module gone\n\ngo 1.24\n")
			writeFile(t, root, filepath.Join("go", "gone_test.go"), goneTests(c.others, c.how))
			e, r := &env{root: root, goDir: filepath.Join(root, "go")}, &report{}
			run, _ := goTestWith(e, r, []string{"test", "-count=1", "-json", "./..."}, nil, "without race")
			if p := run.pkgs["gone"]; p == nil || p.failed {
				t.Fatalf("go test does not say ok: %+v, %q", p, r.failures)
			}
			if c.want == "" {
				wantNoFailures(t, r)
				return
			}
			if want := "gone passed without race, but " + c.want; len(r.failures) != 1 || !strings.Contains(r.failures[0], want) {
				t.Errorf("reported:\n%s\nwant\n%s", strings.Join(r.failures, "\n"), want)
			}
		})
	}
}
