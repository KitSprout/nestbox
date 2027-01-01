package asking

import (
	"strings"
	"testing"
)

func TestTheBoxSaysWhatEachAnswerDoes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		n     int
		told  bool
		bring string
		later string
	}{
		{1, false, "It comes into this conversation now.", "It waits in the inbox until you ask for it here."},
		{3, false, "They come into this conversation now.", "They wait in the inbox until you ask for them here."},
		{1, true, "Claude is told only that there is one and from whom.", "It waits in the inbox until you ask for it here."},
		{3, true, "Claude is told only how many there are and from whom.", "They wait in the inbox until you ask for them here."},
	} {
		text := Ask(c.n, "Amy", c.told)
		want := "\"Bring it in\" with the description \"" + c.bring + "\", and \"Later\" with the description \"" + c.later + "\""
		if !strings.Contains(text, want) {
			t.Errorf("%d, %v: %s", c.n, c.told, text)
		}
	}
}
