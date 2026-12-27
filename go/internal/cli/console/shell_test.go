package console

import "testing"

func TestATypedPathIsOneWordWhenTypedAgain(t *testing.T) {
	for in, want := range map[string]string{
		"./asks":            "./asks",
		"~":                 "~",
		"~/ext/notes":       "~/ext/notes",
		"~/my notes":        `"~/my notes"`,
		"/tmp/a b":          `"/tmp/a b"`,
		"https://x.test/r":  "https://x.test/r",
		"~/a$b":             `"~/a\$b"`,
		"/tmp/wow!":         `'/tmp/wow!'`,
		"../examples/notes": "../examples/notes",
	} {
		if got := TypedPath(in); got != want {
			t.Errorf("%q is shown as %s, want %s", in, got, want)
		}
	}
}
