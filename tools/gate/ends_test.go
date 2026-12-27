package main

import (
	"strings"
	"testing"
)

func TestAFailureShowsItsFirstAndLastLines(t *testing.T) {
	line := func(ls ...string) string { return "\n      " + strings.Join(ls, "\n      ") }
	for in, want := range map[string]string{
		"a\nb\nc\nd\n":    line("a", "b", "c", "d"),
		"a\nb\nc\nd\ne\n": line("a", "b", "...", "d", "e"),
	} {
		if got := ends(in, 2); got != want {
			t.Errorf("%q gives %q, want %q", in, got, want)
		}
	}
}
