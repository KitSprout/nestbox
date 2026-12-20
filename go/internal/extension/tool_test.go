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

func TestNullIsNoValueOfAList(t *testing.T) {
	c := Command{Name: "add", Args: []Arg{{Name: "words", Brief: "text", Many: true}}}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", null]}`)); err == nil {
		t.Errorf("taken as %q", args)
	}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", 2]}`)); err != nil || len(args) != 2 || args[1] != "2" {
		t.Errorf("%q %v", args, err)
	}
}
