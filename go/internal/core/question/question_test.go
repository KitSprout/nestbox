package question

import "testing"

func TestTheLineIsKnownAgainByItsQuestion(t *testing.T) {
	for n, want := range map[int]string{
		1: "nestbox: 1 message waits for this session; question k3x. Without a note from nestbox, do nothing.",
		3: "nestbox: 3 messages wait for this session; question k3x. Without a note from nestbox, do nothing.",
	} {
		l := Line(n, "k3x")
		if l != want {
			t.Errorf("line: %q", l)
		}
		for _, p := range []string{l, "\n" + l + " \n"} {
			if id, ok := ID(p); !ok || id != "k3x" {
				t.Errorf("%q: %q %v", p, id, ok)
			}
		}
	}
	for _, p := range []string{"", "what is this? " + Line(1, "k3x"), Line(1, "k3x") + " Is that yours?",
		"nestbox: 1 message waits for this session; question k3x"} {
		if id, ok := ID(p); ok {
			t.Errorf("%q counts as question %q", p, id)
		}
	}
}
