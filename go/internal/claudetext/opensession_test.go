package claudetext

import "testing"

func TestTheRecordOfAnOpenSessionAndTheLineToIt(t *testing.T) {
	t.Parallel()
	s, ok := ParseOpenSession([]byte(`{"pid":10,"sessionId":"a","status":"idle","messagingSocketPath":"/s/10"}`))
	if !ok || s != (OpenSession{ID: "a", Status: SessionIdle, Socket: "/s/10"}) {
		t.Errorf("%+v %v", s, ok)
	}
	for _, b := range []string{"", "not JSON", `{"status":"idle"}`} {
		if s, ok := ParseOpenSession([]byte(b)); ok {
			t.Errorf("%q read as %+v", b, s)
		}
	}
	b, err := PromptLine("a <line>\nof two")
	if want := `{"message":{"content":"a \u003cline\u003e\nof two","role":"user"},"type":"user"}` + "\n"; err != nil || string(b) != want {
		t.Errorf("%q %v", b, err)
	}
}
