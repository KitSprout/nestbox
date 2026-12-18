package claudecli

import (
	"context"
	"reflect"
	"testing"
)

func TestHelpListsTheOptionsAndModesOfTheCapturedHelp(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	h, err := c.Help(context.Background())
	if err != nil {
		t.Fatal(err)
	}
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
	h, err := c.Help(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m := h.Missing(ServiceOptions); !reflect.DeepEqual(m, []string{"--capacity"}) {
		t.Errorf("missing %q", m)
	}
}

func TestPermissionModesInOtherForms(t *testing.T) {
	cases := map[string][]string{
		"  --permission-mode <mode>  Mode (choices: \"default\", \"plan\")\n":  {"default", "plan"},
		"  --permission-mode <mode>  Mode for sessions\n      (a, b-c, d_e)\n": {"a", "b-c", "d_e"},
		"  --permission-mode <mode>  Mode (see docs) (x, y)\n":                 {"x", "y"},
		"  --permission-mode <mode>  Mode\n  --spawn (a, b)\n":                 nil,
		"  --spawn <mode>  (a, b)\n":                                           nil,
	}
	for text, want := range cases {
		if got := ParseHelp(text).PermissionModes; !reflect.DeepEqual(got, want) {
			t.Errorf("%q: modes %q, want %q", text, got, want)
		}
	}
}
