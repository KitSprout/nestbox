package extension

import "testing"

func TestABriefIsCapitalisedWhateverItsFirstLetter(t *testing.T) {
	for in, want := range map[string]string{"list notes": "List notes", "\u8a18\u9304": "\u8a18\u9304",
		"\u00e9t\u00e9": "\u00c9t\u00e9", "": ""} {
		if got := Capital(in); got != want {
			t.Errorf("Capital(%q) = %q, want %q", in, got, want)
		}
	}
}
