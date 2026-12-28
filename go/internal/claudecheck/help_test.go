package claudecheck

import (
	"context"
	"reflect"
	"testing"

	"nestbox/internal/claudetext"
)

func helpOf(t *testing.T, p Program) claudetext.Help {
	t.Helper()
	res, err := p.Short(context.Background(), remoteControlHelp...)
	if err != nil {
		t.Fatal(err)
	}
	return parseHelp(res)
}

func TestHelpListsTheOptionsAndModesOfTheCapturedHelp(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	h := helpOf(t, c)
	if m := h.Missing(ServiceOptions); len(m) != 0 {
		t.Errorf("missing %q", m)
	}
	for _, o := range []string{"-c", "--continue", "--session-id", "--chrome", "--no-chrome", "-d", "--debug",
		"--create-session-in-dir", "--no-create-session-in-dir", "-h", "--help"} {
		if !h.Has(o) {
			t.Errorf("%s not found", o)
		}
	}
	if h.Has("--model") || h.Has("claude.ai/code") {
		t.Error("an option that the help only mentions was taken")
	}
	want := []string{"acceptEdits", "auto", "bypassPermissions", "default", "dontAsk", "plan"}
	if !reflect.DeepEqual(h.PermissionModes, want) {
		t.Errorf("modes %q, want %q", h.PermissionModes, want)
	}
}

func TestHelpWithoutAnOptionSaysItIsMissing(t *testing.T) {
	c := newTestCLI(t, fakeControl{HelpOmit: []string{"--capacity"}})
	h := helpOf(t, c)
	if m := h.Missing(ServiceOptions); !reflect.DeepEqual(m, []string{"--capacity"}) {
		t.Errorf("missing %q", m)
	}
}
