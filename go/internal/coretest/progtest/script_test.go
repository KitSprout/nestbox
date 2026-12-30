package progtest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"nestbox/internal/coretest/progtest"
)

// Each script is a program of its own by its name and what it does, and all are one file.
func TestEveryScriptIsTheOneFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	one, other := filepath.Join(dir, "one"), filepath.Join(dir, "other")
	runs := func(path, want string, code int) {
		t.Helper()
		cmd := exec.Command(path, "a b", "c")
		out, _ := cmd.Output()
		if string(out) != want || cmd.ProcessState.ExitCode() != code {
			t.Errorf("%s: exit %d, %q; want %d, %q", path, cmd.ProcessState.ExitCode(), out, code, want)
		}
	}
	progtest.Script(t, one, `echo "$0: $# $1"; exit 3`)
	progtest.Script(t, other, "echo other")
	runs(one, one+": 2 a b\n", 3)
	runs(other, "other\n", 0)
	progtest.Script(t, one, "echo anew")
	runs(one, "anew\n", 0)
	a, err := os.Stat(one)
	b, err2 := os.Stat(other)
	if err != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("two files: %v, %v", err, err2)
	}
}
