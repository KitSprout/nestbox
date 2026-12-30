// Package clitest runs a command line as a person's terminal shows it, so a
// feature module's tests can compare its printed text with an expected file
// without importing the command line themselves.
package clitest

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

var escape = regexp.MustCompile("\x1b\\[[0-9;]*m")

// AtTerminal runs a command line on a terminal of 120 columns in the zone
// UTC+08:00, with the lines typed, and returns what the terminal shows: the
// command line after "$ ", the escape codes left out and each typed line
// after the question it answers. A command that fails fails the test.
func AtTerminal(t testing.TB, decls []*decl.Decl, client cli.Client, typed string, args ...string) string {
	t.Helper()
	return AtWidth(t, decls, client, 120, typed, args...)
}

// AtWidth is AtTerminal on a terminal of the given number of columns.
func AtWidth(t testing.TB, decls []*decl.Decl, client cli.Client, width int, typed string, args ...string) string {
	t.Helper()
	return at(t, decls, client, clock.Real(), width, typed, args...)
}

// AtTime is AtTerminal on a host whose clock is clk, for a text that says how long
// ago or how far off something is.
func AtTime(t testing.TB, decls []*decl.Decl, client cli.Client, clk clock.Clock, args ...string) string {
	t.Helper()
	return at(t, decls, client, clk, 120, "", args...)
}

func at(t testing.TB, decls []*decl.Decl, client cli.Client, clk clock.Clock, width int, typed string, args ...string) string {
	t.Helper()
	var out strings.Builder
	styled := textfmt.Stream{Mode: textfmt.Styled, Width: width}
	env := cli.Env{Decls: decls, Client: coretest.Wire(decls, client), Stdin: strings.NewReader(typed), Stdout: &out, Stderr: &out,
		Terminal: true, Zone: time.FixedZone("", 8*3600), Clock: clk, FollowScale: 0.01, Out: styled, Err: styled}
	if code := cli.Run(env, args); code != 0 {
		t.Fatalf("nestbox %s: exit %d\n%s", strings.Join(args, " "), code, out.String())
	}
	shown := escape.ReplaceAllString(out.String(), "")
	if typed != "" {
		shown = strings.Replace(shown, "[y/N] ", "[y/N] "+typed, 1)
	}
	return "$ nestbox " + strings.Join(args, " ") + "\n" + shown
}

// Expected compares a terminal's text with its file in the program's
// expected texts, after writing each drawn id as the file names it.
func Expected(t testing.TB, file, got string, ids map[string]string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	want, err := os.ReadFile(filepath.Join(filepath.Dir(here), "..", "app", "testdata", "everyday", file))
	if err != nil {
		t.Fatal(err)
	}
	for id, as := range ids {
		got = strings.ReplaceAll(got, id, as)
	}
	if got != string(want) {
		t.Errorf("%s: the program prints\n%s\nthe expected file is\n%s", file, got, want)
	}
}
