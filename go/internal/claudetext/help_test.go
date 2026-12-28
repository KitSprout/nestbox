package claudetext

import (
	"reflect"
	"slices"
	"testing"
)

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

// An option at the beginning of a description's line is mentioned, not defined;
// neither is a line of a list.
func TestOnlyTheLinesOfTheOptionsDefineThem(t *testing.T) {
	h := ParseHelp("Usage: claude [options]\n\n- one thing\n\nOptions:\n  -p, --print           Print it, with\n                        --stream or\n" +
		"                        --output-format=stream-json)\n  --[no-]chrome         In Chrome\n  --debug[=<filter>]    Debug\n")
	if got := h.Options(); !slices.Equal(got, []string{"--chrome", "--debug", "--no-chrome", "--print", "-p"}) {
		t.Errorf("%q", got)
	}
}
