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

func TestTheShortIDOfAnOpenedSession(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, printed, title, want string }{
		{"alone", "0a1b2c3d\n", "web/3", "0a1b2c3d"},
		{"in a sentence, twice, with colours", "\x1b[1mStarted 0a1b2c3d\x1b[0m\nclaude attach 0a1b2c3d\n", "web/3", "0a1b2c3d"},
		{"a word of the title is none", "deadbeef is 0a1b2c3d\n", "web/3 look at deadbeef", "0a1b2c3d"},
		{"two", "0a1b2c3d or 11223344\n", "web/3", ""},
		{"none", "Error: no\n", "web/3", ""},
		{"a part of a whole id", "session 0a1b2c3d4e\n", "web/3", ""},
	} {
		if got := OpenedJob(c.printed, c.title); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	r := OpenSession{ID: "0a1b2c3d-11", Job: "0a1b2c3d"}
	if !r.IsJob("0a1b2c3d") || r.IsJob("") || r.IsJob("0a1b2c3e") || (OpenSession{ID: "ffffffff-11", Job: "0a1b2c3d"}).IsJob("0a1b2c3d") {
		t.Error("a record is taken for another session's, or not for its own")
	}
}
