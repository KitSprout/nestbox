package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestARunGivesItsTimeItsExitCodeAndWhatItPrinted(t *testing.T) {
	s := run(context.Background(), command{Args: []string{"/bin/sh", "-c", "cat; echo problem >&2; exit 3"}, Stdin: "hello"})
	if s.Exit != 3 || s.MS <= 0 || s.Out != "hello" || !strings.Contains(s.Err, "problem") {
		t.Fatalf("%+v", s)
	}
	if s := run(context.Background(), command{Args: []string{"/nonexistent/program"}}); s.Exit != -1 || s.Err == "" {
		t.Fatalf("a program that does not start: %+v", s)
	}
	if s := run(context.Background(), command{Args: []string{"/bin/sh", "-c", "echo $A"}, Env: []string{"A=b"}}); s.Out != "b\n" {
		t.Fatalf("the environment: %+v", s)
	}
}

func TestTheRunnerInASessionRunsWhatItIsToldUntilTheConnectionCloses(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nbperf-test") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	hub, err := listen(filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer hub.close()
	ended := make(chan error, 1)
	go func() { ended <- serve(filepath.Join(dir, "s"), "old") }()
	r, err := hub.accept()
	if err != nil {
		t.Fatal(err)
	}
	if r.side != "old" {
		t.Fatalf("the runner of side %q", r.side)
	}
	for _, code := range []string{"0", "4"} {
		s, err := r.run(context.Background(), command{Args: []string{"/bin/sh", "-c", "exit " + code}})
		if err != nil || (s.Exit == 0) != (code == "0") {
			t.Fatalf("exit %s: %+v, %v", code, s, err)
		}
	}
	r.close()
	if err := <-ended; err != nil {
		t.Fatalf("the runner ended with %v", err)
	}
}

func TestEveryRoundRunsEveryCaseOnEverySideOnce(t *testing.T) {
	plan := []job{{c: 0, side: 0, runs: 3}, {c: 0, side: 1, runs: 3}, {c: 1, side: 0, runs: 2}}
	var got []job
	for _, round := range rounds(plan) {
		seen := map[[2]int]bool{}
		for _, j := range round {
			if seen[[2]int{j.c, j.side}] {
				t.Fatalf("a round runs %+v twice", j)
			}
			seen[[2]int{j.c, j.side}] = true
		}
		got = append(got, round...)
	}
	n := map[[2]int]int{}
	for _, j := range got {
		n[[2]int{j.c, j.side}]++
	}
	if len(got) != 8 || n[[2]int{0, 0}] != 3 || n[[2]int{0, 1}] != 3 || n[[2]int{1, 0}] != 2 {
		t.Fatalf("runs %v", n)
	}
	// Each job is in every round while it has runs left: three, three, two.
	var sizes []int
	for _, round := range rounds(plan) {
		sizes = append(sizes, len(round))
	}
	if !slices.Equal(sizes, []int{3, 3, 2}) {
		t.Fatalf("the rounds have %v jobs", sizes)
	}
}

func TestAHookTheWardenDidNotTakeIsAnError(t *testing.T) {
	dir := t.TempDir()
	write := func(lines string) {
		if err := os.WriteFile(filepath.Join(dir, "hooks-20260101.jsonl"), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	begun := time.Date(2026, 1, 1, 10, 0, 0, 700_000, time.UTC) // the lines are written to the millisecond
	const early, taken = `{"t":"2026-01-01T09:59:59.999Z","event":"SessionStart","outcome":"spooled","code":"warden_starting"}`,
		`{"t":"2026-01-01T10:00:00.000Z","event":"Stop","outcome":"sent"}`
	write(early + "\n" + taken + "\n" + `{"t":"2026-01-01T10:00:01.000Z","event":"SelfTest","outcome":"sent"}` + "\n")
	if n, err := takenHooks(dir, begun); err != nil || n != 1 {
		t.Fatalf("%d, %v", n, err)
	}
	write(taken + "\n" + `{"t":"2026-01-01T10:00:01.000Z","event":"Stop","outcome":"refused","code":"not_allowed"}` + "\n")
	if _, err := takenHooks(dir, begun); err == nil || !strings.Contains(err.Error(), "refused (not_allowed)") {
		t.Fatalf("%v", err)
	}
}

func TestOnlyAnUnknownCommandToolOrHookCountsAsNotInTheOldVersion(t *testing.T) {
	for wrong, want := range map[string]bool{
		`exit 2 error: unknown command "notes list"`:                                                               true,
		`the call failed: {"text":"nestbox has no tool \"ext_notes_list\"."}`:                                      true,
		`the call failed: There is no tool "ext_notes_list": the extension it belonged to was removed or changed.`: true,
		"exit -1 the plugin has no such hook":                                                                      true,
		"exit 1 error: nestbox is not running":                                                                     false,
		"exit -1 signal: killed":                                                                                   false,
	} {
		if absent(wrong) != want {
			t.Errorf("%q: absent is %v", wrong, !want)
		}
	}
}
