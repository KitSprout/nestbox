package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"build", "extra"}, {"fixed", "extra"}, {"goargs"}, {"goargs", "nope"}, {"goargs", "race", "extra"}, {"auto", "a", "b"}, {"tests", "--linux"}, {"tests", "--no-race"}, {"auto", "--no-race"}, {"all", "--frobnicate"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
		if !strings.Contains(errOut.String(), "gate") {
			t.Errorf("run(%q): stderr %q, want a usage message", args, errOut.String())
		}
	}
}

func TestStepsRunInOrderAndAllRunToTheEnd(t *testing.T) {
	var names []string
	for _, s := range allSteps(nil, "main") {
		names = append(names, s.name)
	}
	if got, want := strings.Join(names, " "), "build imports time definitions logging text tests"; got != want {
		t.Errorf("steps %q, want %q", got, want)
	}

	var out bytes.Buffer
	e := &env{out: &out}
	var ran []string
	mk := func(name string, fail bool) step {
		return step{name, func(_ *env, r *report) {
			ran = append(ran, name)
			if fail {
				r.fail("planted")
			}
		}}
	}
	if code := runSteps(e, []step{mk("one", false), mk("two", true), mk("three", false)}); code != exitFailed {
		t.Errorf("a failing step gives %d", code)
	}
	if strings.Join(ran, " ") != "one two three" {
		t.Errorf("ran %q; every step must run", ran)
	}
	for _, want := range []string{"gate: one      ok", "two: FAIL: planted", "gate: two      FAILED", "gate: FAILED: two"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestLinuxRunMountsTheRepositoryReadOnly(t *testing.T) {
	got := strings.Join(linuxCommand("/repo", "/repo/.git"), " ")
	for _, want := range []string{"-v /repo:/src:ro", linuxImage, "go run . all --no-budgets"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Count(got, ":ro") != 1 {
		t.Errorf("%q: a plain checkout needs only its own mount", got)
	}
	// A worktree's .git file points into the main checkout's git folder.
	got = strings.Join(linuxCommand("/tmp/wt", "/home/me/repo/.git"), " ")
	for _, want := range []string{"-v /tmp/wt:/src:ro", "-v /home/me/repo/.git:/home/me/repo/.git:ro"} {
		if !strings.Contains(got, want) {
			t.Errorf("worktree: %q lacks %q", got, want)
		}
	}
}
