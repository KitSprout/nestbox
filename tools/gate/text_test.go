package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestTextGuardTestsMustAllHaveRun(t *testing.T) {
	out := "=== RUN   TestNoCJKInUserText\n--- PASS: TestNoCJKInUserText (0.20s)\n" +
		"--- PASS: TestTextGuardFindsPlantedViolations (0.01s)\nok  \tnestbox\t0.5s\n"
	if got, want := guardTestsMissing(out), []string{"TestNoInternalRefsInUserText"}; !reflect.DeepEqual(got, want) {
		t.Errorf("missing %q, want %q", got, want)
	}
	if got := guardTestsMissing("testing: warning: no tests to run\nPASS\n"); len(got) != len(textGuardTests) {
		t.Errorf("no tests run: missing %q, want all", got)
	}
}

// Record ids are assembled at run time, so this file holds none for the
// repository's own guard to find.
var (
	plantDecision = "D" + "12"
	plantReq      = "ARC-R" + "01"
)

// Files not yet added to git are read like tracked ones; ignored files are
// not.
func TestPublicTextReadsUntrackedFiles(t *testing.T) {
	t.Parallel()
	e := gitFixture(t, map[string]string{".gitignore": "/build/\n", "README.md": "clean\n"}, true)
	writeFile(t, e.root, "tools/notes.txt", "decided in "+plantDecision+" earlier, see "+plantReq+"\n")
	writeFile(t, e.root, "go/internal/folders/msg.go",
		"package folders\n\nconst Msg = \"see TST-A"+"01 and FND-P"+"22, the L"+"01 check\"\n")
	writeFile(t, e.root, "build/out.txt", "see "+plantDecision+"\n")
	var r report
	checkPublicFiles(e, &r)
	wantFailure(t, &r, "tools/notes.txt:1: decision")
	wantFailure(t, &r, "go/internal/folders/msg.go:3: code")
	for _, f := range r.failures {
		if strings.Contains(f, "build/out.txt") {
			t.Errorf("an ignored file was read: %s", f)
		}
	}

	clean := gitFixture(t, map[string]string{"README.md": "clean\n"}, true)
	writeFile(t, clean.root, "notes.txt", "nothing internal\n")
	r = report{}
	checkPublicFiles(clean, &r)
	wantNoFailures(t, &r)
}

// The messages of the commits since the merge base are read with the same
// rules; a commit before the base is not.
func TestCommitMessagesSinceTheBaseAreChecked(t *testing.T) {
	t.Parallel()
	e := gitFixture(t, map[string]string{"README.md": "clean\n"}, false)
	git(t, e.root, "add", "-A")
	git(t, e.root, "commit", "-q", "-m", "old: as "+plantDecision+" said")
	git(t, e.root, "checkout", "-q", "-b", "work")
	writeFile(t, e.root, "a.txt", "a\n")
	git(t, e.root, "add", "-A")
	git(t, e.root, "commit", "-q", "-m", "a: a plain change")

	var r report
	checkCommitMessages(e, &r, "main")
	wantNoFailures(t, &r)

	writeFile(t, e.root, "b.txt", "b\n")
	git(t, e.root, "add", "-A")
	git(t, e.root, "commit", "-q", "-m", "b: the second change\n\nThis follows "+plantReq+".")
	bad := git(t, e.root, "rev-parse", "--short=12", "HEAD")
	r = report{}
	checkCommitMessages(e, &r, "main")
	wantFailure(t, &r, "commit "+bad+" (b: the second change) line 3: code")
	for _, f := range r.failures {
		if strings.Contains(f, "old:") {
			t.Errorf("a commit before the base was read: %s", f)
		}
	}

	r = report{}
	checkCommitMessages(e, &r, "nonexistent")
	wantFailure(t, &r, "no merge base with nonexistent")
}
