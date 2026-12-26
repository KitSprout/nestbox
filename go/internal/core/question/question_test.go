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

func TestTheDeliveryLineIsKnownAgainAndIsNoQuestion(t *testing.T) {
	for n, want := range map[int]string{
		1: "nestbox: 1 message for this session; delivery k3x. Without a note from nestbox, do nothing.",
		4: "nestbox: 4 messages for this session; delivery k3x. Without a note from nestbox, do nothing.",
	} {
		l := DeliveryLine(n, "k3x")
		if l != want {
			t.Errorf("line: %q", l)
		}
		if id, ok := Delivery(l); !ok || id != "k3x" {
			t.Errorf("%q: %q %v", l, id, ok)
		}
		if _, ok := ID(l); ok || !Own(l) {
			t.Errorf("%q counts as a question, or not as nestbox's own", l)
		}
	}
	if _, ok := Delivery(Line(1, "k3x")); ok || !Own(Line(1, "k3x")) {
		t.Error("a question's line counts as a delivery, or not as nestbox's own")
	}
	if Own("nestbox: 1 message for this session; delivery k3x. Is that yours?") {
		t.Error("a prompt that only begins like the line is nestbox's own")
	}
}
