package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ownAddress is an address with the name that the host of the expected texts has in
// front, in the text of a command.
var ownAddress = regexp.MustCompile(`\bstudio/[a-z0-9-]+(/[0-9]+)?`)

// Every text of a command that has an expected file shows an address of this host
// without the host's name, as every command takes it.
func TestNoExpectedTextShowsTheHostsNameInAnAddress(t *testing.T) {
	seen := 0
	for _, dir := range []string{"answers", "everyday", "views"} {
		files, err := filepath.Glob(filepath.Join("testdata", dir, "*.txt"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(files), err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for line := range strings.SplitSeq(string(b), "\n") {
				if a := ownAddress.FindString(line); a != "" {
					t.Errorf("%s shows %s:\n%s", f, a, line)
				}
			}
			seen++
		}
	}
	if seen < 40 {
		t.Errorf("only %d files were read", seen)
	}
}
