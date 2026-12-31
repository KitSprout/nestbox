package form

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// below gives the lines under a list of rows, each "state next [reason] [to]".
func below(t *testing.T, rows ...string) []string {
	t.Helper()
	var list []map[string]json.RawMessage
	for _, r := range rows {
		f := append(strings.Fields(r), "", "", "")
		row := map[string]any{"id": "msg-" + f[0], "state": f[0], "next": nil, "unclaimed": nil, "session": nil, "to": "box/git/1",
			"state_changed_at": "2026-12-28T09:00:00Z"}
		if f[1] != "-" {
			row["next"] = map[string]any{"action": f[1], "at": nil}
		}
		if f[2] != "" && f[2] != "-" {
			row["unclaimed"] = map[string]any{"reason": f[2], "session": "", "since": "2026-12-29T09:00:00Z"}
		}
		if f[3] != "" {
			row["to"] = f[3]
		}
		b, _ := json.Marshal(row)
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(b, &raw)
		list = append(list, raw)
	}
	return Below(list)
}

func TestEachWordThatNeedsOneHasOneLineBelowTheList(t *testing.T) {
	t.Parallel()
	for row, want := range map[string]string{
		"unclaimed - needs_session":     "needs session: no session is named for it. Ask for it in the session that should take it.",
		"unclaimed - session_gone":      "session gone: its session is archived or has ended. Ask for it in another session.",
		"unclaimed - put_off":           "put off: you chose Later. Ask for it in its session.",
		"unclaimed - open_failed":       "open failed: no new session could be opened. Ask for it in any session.",
		"unclaimed - broken_off":        "broken off: its turn ended early; part of it may be done. Ask in its session, or in another if it is archived or has ended.",
		"unclaimed - maybe_received":    "maybe received: it was sent, but its session did not report it. Ask there.",
		"unread other_account":          "other account: its session belongs to another account. It comes in once that account is in use.",
		"unread needs_restart":          "needs restart: its folder runs under another account. Run 'nestbox restart git'.",
		"unread your_answer":            "your answer: its session waits for an answer from you. Then it comes in.",
		"unread when_open":              "when open: its session is not open. It comes in once it is.",
		"unread manual":                 "manual: comes in only when you ask for it.",
		"unclaimed manual waiting":      "manual: comes in only when you ask for it.",
		"unclaimed next_turn waiting":   "unclaimed: waiting for more than 24 hours. It still comes in as NEXT says.",
		"failed -":                      "failed: it could not be delivered. 'nestbox inbox read msg-failed' says why.",
		"unread next_turn":              "",
		"unread automatic":              "",
		"unread scheduled":              "",
		"unread ask":                    "",
		"unread new_session":            "",
		"unread expires":                "",
		"unread retry":                  "",
		"unread queued":                 "",
		"read -":                        "",
		"answered -":                    "",
		"expired -":                     "",
		"unread needs_restart - box/me": "needs restart: its folder runs under another account. Run 'nestbox restart me'.",
	} {
		if got := strings.Join(below(t, row, row), "\n"); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", row, got, want)
		}
	}
	two := below(t, "unread needs_restart - box/git/1", "unread needs_restart - box/web", "unclaimed - put_off", "unclaimed - needs_session")
	if !slices.Equal(two, []string{reasons["needs_session"].line(), reasons["put_off"].line(),
		"needs restart: its folder runs under another account. Run 'nestbox restart --all'."}) {
		t.Errorf("%q", two)
	}
}

func TestEveryReasonAndStepHasItsWord(t *testing.T) {
	t.Parallel()
	for name, word := range NextWords() {
		if word == "" || strings.Contains(word, "_") {
			t.Errorf("%s: %q", name, word)
		}
	}
	for name, r := range reasons {
		if u := (Unclaimed{Reason: name}); !strings.HasPrefix(u.Tells("", time.UTC), r.word+": ") || strings.Contains(u.Tells("a/1", time.UTC), "..") {
			t.Errorf("%s is %q in a read and %q in the list", name, u.Tells("a/1", time.UTC), r.word)
		}
	}
}
