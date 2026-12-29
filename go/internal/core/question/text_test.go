package question

import "testing"

func TestTheQuestionIsKnownByItsWords(t *testing.T) {
	for s, want := range map[string]bool{
		Text("notes", 1, "box/web/1"):                 true,
		Text("notes", 12, "box/web/1 x9, person:kim"): true,
		"Which database?":                             false,
		"Bring it in now?":                            false,
		"I ask: " + Text("notes", 1, "kim"):           false,
	} {
		if IsText(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}
