package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nestbox/internal/clitest"
)

// The inbox with one message for each thing that NEXT can say, in terminals of three
// widths.
func TestTheInboxsScreensPrintTheirExpectedTexts(t *testing.T) {
	t.Parallel()
	row := func(id int, state, next, reason, session, from, to, text string) string {
		at := func(s string) any {
			if s == "" {
				return nil
			}
			return s
		}
		m := map[string]any{"id": fmt.Sprintf("msg-01M8RDA4M0YAVJ14MAWCZS6W%02d", id), "kind": "message", "state": state, "from": from, "to": to, "text": text,
			"body": text, "created_at": "2026-12-28T09:00:00Z", "state_changed_at": "2026-12-28T09:00:00Z", "session": session,
			"source": map[string]any{"type": "session", "address": from}, "target": map[string]any{"type": "session", "address": to}}
		if word, when, _ := strings.Cut(next, " "); word != "" {
			m["next"] = map[string]any{"what": word, "at": at(when)}
		}
		if reason != "" {
			m["unclaimed"] = map[string]any{"reason": reason, "session": session, "since": "2026-12-29T09:00:00Z"}
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	reply := `{"messages":[` + strings.Join([]string{
		row(1, "unread", "next_turn", "", "studio/git/3", "studio/docs/1", "studio/git/3", "The page on folders is ready for a look."),
		row(2, "unread", "automatic", "", "studio/git/3", "extension:ci", "studio/git/3", "Build 214 is red: two tests fail."),
		row(3, "unread", "scheduled 2026-12-29T18:00:00Z", "", "studio/git/3", "extension:backup", "studio/git", "The nightly backup finished."),
		row(4, "unread", "ask", "", "studio/git/1", "person:kim", "studio/git", "Can you test the new layout?"),
		row(5, "unread", "your_answer", "", "studio/git/1", "person:kim", "studio/git", "And the one of the menu?"),
		row(6, "unread", "when_open", "", "studio/web/2", "studio/docs/1", "studio/web/2", "Which branch is the release on?"),
		row(7, "unread", "other_account", "", "studio/web/1", "extension:ci", "studio/web/1", "Build 215 is green."),
		row(8, "unread", "needs_restart", "", "studio/notes/1", "extension:ci", "studio/notes/1", "Build 216 is green."),
		row(9, "unread", "manual", "", "studio/git/1", "studio/web/1", "studio/git/1", "No hurry with this one."),
		row(10, "unread", "retry 2026-12-29T09:05:00Z", "", "", "studio/git/1", "extension:ci", "Run the tests again."),
		row(11, "unclaimed", "next_turn", "waiting", "studio/web/1", "studio/git/1", "studio/web/1", "This one waits since yesterday."),
		row(12, "unclaimed", "", "needs_session", "", "studio/docs/1", "studio/git", "Who can check the index?"),
		row(13, "unclaimed", "", "session_gone", "studio/git/2", "studio/docs/1", "studio/git/2", "The links are fixed."),
		row(14, "unclaimed", "", "put_off", "studio/git/1", "person:kim", "studio/git", "One more thing."),
		row(15, "unclaimed", "", "broken_off", "studio/git/3", "extension:ci", "studio/git/3", "Publish the page."),
		row(16, "unclaimed", "", "maybe_received", "studio/git/3", "extension:ci", "studio/git/3", "Build 217 is red."),
		row(17, "unclaimed", "", "open_failed", "", "extension:ci", "studio/docs", "Build 218 is red."),
		row(18, "failed", "", "", "", "studio/git/1", "extension:post", "Send the report."),
	}, ",") + `]}`
	for _, width := range []int{80, 120, 200} {
		out := clitest.AtWidth(t, Declarations(), cannedReply(reply), width, "", "inbox")
		clitest.Expected(t, fmt.Sprintf("inbox-%d.txt", width), out, nil)
	}
}
