package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// textGuardTests are the program's tests that check its user-visible strings;
// the step fails if any of them did not run, so a rename cannot turn the step
// into a pass on nothing.
var textGuardTests = []string{"TestNoCJKInUserText", "TestNoInternalRefsInUserText", "TestTextGuardFindsPlantedViolations"}

// stepText runs the repository's public-text guard (its own self-test, then
// every file that would be committed, then the messages of the commits since
// the merge base with base) and the program's text guard tests.
func stepText(e *env, r *report, base string) {
	script := filepath.Join(e.root, "tools", "check-public.sh")
	if out, err := e.command(e.root, nil, "bash", script, "--self-test"); err != nil {
		r.fail("check-public.sh --self-test:%s", lastLines(out, 20))
	}
	checkPublicFiles(e, r)
	checkCommitMessages(e, r, base)
	pattern := "^(" + strings.Join(textGuardTests, "|") + ")$"
	out, err := e.command(e.goDir, nil, "go", "test", "-count=1", "-v", "-run", pattern, ".")
	if err != nil {
		r.fail("text guard tests:%s", lastLines(out, 40))
		return
	}
	if missing := guardTestsMissing(out); len(missing) > 0 {
		r.fail("text guard tests did not run: %s", strings.Join(missing, ", "))
		return
	}
	r.note("public-text guard and %d text guard tests passed", len(textGuardTests))
}

// checkPublicFiles runs the public-text guard over every file that would be
// committed: the tracked files and the untracked ones git does not ignore.
func checkPublicFiles(e *env, r *report) {
	script := filepath.Join(e.root, "tools", "check-public.sh")
	if out, err := e.command(e.root, nil, "bash", script); err != nil {
		r.fail("check-public.sh:%s", lastLines(out, 40))
	}
}

// checkCommitMessages runs the public-text guard over the message of every
// commit between the merge base of base and HEAD, and HEAD, naming each
// commit whose message breaks a rule.
func checkCommitMessages(e *env, r *report, base string) {
	mb, err := e.command(e.root, nil, "git", "merge-base", base, "HEAD")
	if err != nil {
		r.fail("commit messages: no merge base with %s, so they are not checked (git merge-base: %v)%s", base, err, lastLines(mb, 5))
		return
	}
	rng := strings.TrimSpace(mb) + "..HEAD"
	script := filepath.Join(e.root, "tools", "check-public.sh")
	out, err := e.command(e.root, nil, "bash", script, "--commits", rng)
	if err != nil {
		var lines []string
		for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			// "commit-<hash>:line: rule: text" -> "commit <hash> (<subject>) line ..."
			if rest, ok := strings.CutPrefix(l, "commit-"); ok {
				hash, after, _ := strings.Cut(rest, ":")
				subject, _ := e.command(e.root, nil, "git", "log", "-1", "--format=%s", hash)
				l = fmt.Sprintf("commit %s (%s) line %s", hash, strings.TrimSpace(subject), after)
			}
			lines = append(lines, l)
		}
		r.fail("commit messages since the merge base with %s:%s", base, lastLines(strings.Join(lines, "\n"), 40))
		return
	}
	n, _ := e.command(e.root, nil, "git", "rev-list", "--count", rng)
	r.note("%s commit messages since the merge base with %s checked", strings.TrimSpace(n), base)
}

// guardTestsMissing returns the text guard tests that verbose go test output
// does not show as passed.
func guardTestsMissing(out string) []string {
	var missing []string
	for _, t := range textGuardTests {
		if !strings.Contains(out, "--- PASS: "+t+" ") {
			missing = append(missing, t)
		}
	}
	return missing
}
