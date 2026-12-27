package claudetext

import (
	"reflect"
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
