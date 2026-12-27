package cli

import (
	"regexp"
	"strings"
	"testing"
)

func TestAMenuIsDrawnInTheWindowAsItIsNow(t *testing.T) {
	t.Parallel()
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "asks", askingManifest, nil)
	env.Window = func() (int, int) { return 30, 9 }
	_, out, _ := inMenu(env, up+up+up+esc, "extensions", "add", "./asks")
	_, menu, _ := strings.Cut(out, "\x1b[?25l")
	frames := strings.Split(menu, "\r\x1b[J")
	if len(frames) < 4 {
		t.Fatalf("the menu was not drawn: %q", out)
	}
	for _, f := range frames[1 : len(frames)-1] {
		f = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(f, "")
		if n := strings.Count(f, "\r\n"); n > 8 || !strings.Contains(f, "❯") {
			t.Errorf("%d lines in a window of 9:\n%s", n, f)
		}
	}
}
