package claudecli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/clock"
)

// What systemd-run says of a scope that it cannot start is told, and an option that Claude
// Code does not have; what else that says is not, whatever it begins with, since it can hold words of the session's title.
func TestWhyASessionCouldNotBeOpenedIsToldWhereSystemdRunSaysIt(t *testing.T) {
	t.Parallel()
	const failed = "claude --bg: exit status 1: "
	const hidden = failed + "it said why in no form that is known"
	noSocket := "Failed to connect to user scope bus via local transport: No such file or directory"
	for _, c := range []struct {
		said  string
		scope bool
		want  string
	}{
		{"Failed to connect to bus: No medium found", true, failed + "systemd-run: Failed to connect to bus: No medium found"},
		{noSocket, true, failed + "systemd-run: " + noSocket},
		{"Failed to start transient scope unit: Access denied\nmore", true, failed + "systemd-run: Failed to start transient scope unit: Access denied"},
		{"Failed to connect to bus: of the build", false, hidden},
		{"Failed to open web/1 the build is red", true, hidden},
		{"error: unknown option '--bg'\nweb/1 the build is red", false, failed + "error: unknown option '--bg'"},
		{"web/1 the build is red\nerror: unknown option '--bg'", false, failed + "error: unknown option '--bg'"},
		{"Could not open 'web/1 why error: unknown option --foo'", false, hidden},
		{"the build is red: Failed to connect to bus: x", true, hidden},
	} {
		dir := t.TempDir()
		exe, said := filepath.Join(dir, "says"), filepath.Join(dir, "said")
		if err := os.WriteFile(said, []byte(c.said+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, []byte("#!/bin/sh\ncat '"+said+"'\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		b := Background{Exe: exe, Dir: dir, Env: os.Environ(), Title: "web/1 the build is red", Output: filepath.Join(dir, "out"), Clock: clock.Real()}
		if c.scope {
			b.Outside = []string{exe, "--"}
		}
		if err := OpenBackground(context.Background(), b); err == nil || err.Error() != c.want {
			t.Errorf("%q, in a scope %v: %v, want %s", c.said, c.scope, err, c.want)
		}
	}
}
