package question

import "testing"

func TestTheQuestionIsKnownByItsWords(t *testing.T) {
	for s, want := range map[string]bool{
		"1 message from Amy is waiting. Bring it in now?":                               true,
		"9 messages from Amy, docs/1, ci and 2 others are waiting. Bring them in now?":  true,
		"notes: 1 message waiting, from box/web/1. Bring it in now?":                    true, // as versions before asked
		"notes: 12 messages waiting, from box/web/1 x9, person:kim. Bring them in now?": true,
		"Which database?":  false,
		"Bring it in now?": false,
		"I ask: 1 message from kim is waiting. Bring it in now?":                      false,
		"I ask: notes: 1 message waiting, from kim. Bring it in now?":                 false,
		"1 message from Amy is waiting. Bring it in now? Or is that for the evening?": false,
	} {
		if IsText(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
	if got := Text(1, "Amy"); got != "1 message from Amy is waiting. Bring it in now?" {
		t.Errorf("one: %q", got)
	}
	if got := Text(4, "Amy, docs/1 and ci"); got != "4 messages from Amy, docs/1 and ci are waiting. Bring them in now?" || !IsText(got) {
		t.Errorf("several: %q", got)
	}
}
