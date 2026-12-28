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

func TestTheListOfTheOptionsHoldsNothingElse(t *testing.T) {
	h := ParseHelp("- one thing\n  -p, --print   Print it, with\n                --stream) or\n  --[no-]chrome In Chrome\n--debug[=<filter>]\n      --further-in\n")
	if got := h.Options(); !slices.Equal(got, []string{"--chrome", "--debug", "--further-in", "--no-chrome", "--print", "-p"}) {
		t.Errorf("%q", got)
	}
}
