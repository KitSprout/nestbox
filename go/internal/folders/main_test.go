package folders_test

import (
	"fmt"
	"os"
	"testing"
)

// TestMain gives the tests a temporary folder of their own under /tmp. Adding
// a folder reads every folder above it to find the case its name has on
// disk, so a test's folder under a system temporary folder that holds
// thousands of entries costs that many at each add.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("/tmp", "nbf")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv("TMPDIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
