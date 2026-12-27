package claudecli

import (
	"strings"
	"testing"

	"nestbox/internal/claudetext"
	"nestbox/internal/fakeclaude"
)

func TestAnOptionNestboxSetsIsRefusedNamingTheSettingToUse(t *testing.T) {
	t.Parallel()
	got := OwnFlags([]string{"--verbose", "--settings=/x", "--permission-mode", "plan", "-c", "--capacity=3"}, false)
	if len(got) != 4 {
		t.Fatalf("problems %q", got)
	}
	for i, want := range []string{"--settings", "folder.permission_mode", "-c", "folder.capacity"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("problem %d %q does not name %q", i, got[i], want)
		}
	}
	if e := OwnFlags([]string{"--spawn", "session"}, true); len(e) != 1 || !strings.Contains(e[0], "entry.spawn") {
		t.Errorf("the entry's own setting is named: %q", e)
	}
	for _, f := range []string{"--create-session-in-dir", "--no-create-session-in-dir", "--keep-environment"} {
		if e := OwnFlags([]string{f}, true); len(e) != 1 || !strings.Contains(e[0], "entry.create_session") {
			t.Errorf("the entry's setting for its first session is named: %q", e)
		}
		if e := OwnFlags([]string{f}, false); len(e) != 1 || !strings.Contains(e[0], "folder.create_session") {
			t.Errorf("the folder's setting for its first session is named: %q", e)
		}
	}
	if got := OwnFlags([]string{"--verbose", "--chrome"}, false); len(got) != 0 {
		t.Errorf("other options pass: %q", got)
	}
}

func TestEveryOptionNestboxSetsItselfIsRefused(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"--name", "--remote-control-session-name-prefix", "--settings", "--debug-file",
		"--permission-mode", "--capacity", "--spawn", "--session-id", "--continue", "-c", "--create-session-in-dir",
		"--no-create-session-in-dir", "--keep-environment", "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions"} {
		if len(OwnFlags([]string{f}, false)) != 1 {
			t.Errorf("%s is not refused", f)
		}
	}
}

func TestStartOptionsAreCheckedAgainstTheVersionsHelp(t *testing.T) {
	t.Parallel()
	help := claudetext.ParseHelp(fakeclaude.DefaultHelp())
	got := CheckStartOptions(StartOptions{Mode: "wild", ExtraFlags: []string{"--verbose", "--nonsense", "--blocked", "--name=x"}},
		[]string{"--blocked"}, &help)
	text := strings.Join(got, "\n")
	for _, want := range []string{"--name is set by nestbox", "--blocked is in blacklist.flags",
		"does not accept --nonsense", "wild is not a permission mode"} {
		if !strings.Contains(text, want) {
			t.Errorf("no problem naming %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "--verbose") {
		t.Errorf("an option the help defines is refused:\n%s", text)
	}
	if got := CheckStartOptions(StartOptions{Mode: "plan", ExtraFlags: []string{"--verbose"}}, nil, &help); len(got) != 0 {
		t.Errorf("valid options: %q", got)
	}
	if got := CheckStartOptions(StartOptions{ExtraFlags: []string{"--anything"}}, nil, nil); len(got) != 0 {
		t.Errorf("without a help only nestbox's own checks run: %q", got)
	}
}
