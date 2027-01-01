package claudetext

import (
	"errors"
	"strings"
	"testing"
)

const pointerSeen = `{"sessionId":"","environmentId":"env_1","source":"standalone","pid":7,"dir":"/srv/<web>"}`

func TestTheSessionIsNamedAndAllElseStaysToTheByte(t *testing.T) {
	for was, want := range map[string]string{
		pointerSeen: strings.Replace(pointerSeen, `""`, `"session_b"`, 1),
		" {\n  \"environmentId\" : \"env_1\",\n  \"later\": {\"sessionId\": 3, \"n\": 1.50},\n  \"sessionId\" :\t\"session_a\"\n}\n": " {\n  \"environmentId\" : \"env_1\",\n  \"later\": {\"sessionId\": 3, \"n\": 1.50},\n  \"sessionId\" :\t\"session_b\"\n}\n",
		strings.Replace(pointerSeen, `""`, `"cse_b"`, 1):     strings.Replace(pointerSeen, `""`, `"session_b"`, 1),
		strings.Replace(pointerSeen, `""`, `"session_b"`, 1): strings.Replace(pointerSeen, `""`, `"session_b"`, 1),
	} {
		if got, err := NameFirst([]byte(was), "cse_b"); err != nil || string(got) != want {
			t.Errorf("%s\nbecomes %s, %v", was, got, err)
		}
		if got, err := NameFirst([]byte(was), "session_b"); err != nil || string(got) != want {
			t.Errorf("%s\nbecomes by the other form %s, %v", was, got, err)
		}
	}
}

func TestARecordOfAnotherFormIsRefused(t *testing.T) {
	for what, content := range map[string]string{
		"empty":                      "",
		"half written":               pointerSeen[:40],
		"no object":                  `["sessionId", "environmentId"]`,
		"a null":                     "null",
		"no session":                 `{"environmentId":"env_1"}`,
		"no computer":                `{"sessionId":""}`,
		"a session that is null":     `{"sessionId":null,"environmentId":"env_1"}`,
		"a session that is a list":   `{"sessionId":["cse_a"],"environmentId":"env_1"}`,
		"a session of another form":  `{"sessionId":"0b1f","environmentId":"env_1"}`,
		"a computer of another form": `{"sessionId":"","environmentId":"machine-1"}`,
		"a session twice":            `{"sessionId":"","environmentId":"env_1","sessionId":"cse_a"}`,
		"something after it":         pointerSeen + "{}",
		"the ids below another key":  `{"v2":` + pointerSeen + `}`,
	} {
		if got, err := NameFirst([]byte(content), "cse_b"); !errors.Is(err, ErrPointer) || got != nil {
			t.Errorf("%s: %s, %v", what, got, err)
		}
	}
	for _, session := range []string{"", "pid:7", "0b1f-22", `cse_"b`, "cse_b\n"} {
		if _, err := NameFirst([]byte(pointerSeen), session); err == nil {
			t.Errorf("the session %q is named", session)
		}
	}
}
