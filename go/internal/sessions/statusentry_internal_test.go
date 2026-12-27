package sessions

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/sessions/history"
)

func TestTheStatusGivesNullForALastSignalNotYetSeen(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(statusEntryOf(&session{id: "cse_a", folder: "web", address: "box/web/1"}, "idle"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"last_signal_at":null`) {
		t.Fatalf("a session with no signal yet: %s", b)
	}
}

func TestARowWhoseWindowIsUnknownSaysSoInTheText(t *testing.T) {
	t.Parallel()
	r := ListReply{Sessions: []Entry{{ID: "x", Folder: "web", State: "active", Activity: "idle",
		Context: &history.ContextUse{UsedTokens: 5, WindowSource: "unknown"}}}}
	if text := listText(r); !strings.Contains(text, "  context 5 (unknown window)") {
		t.Fatalf("text %q", text)
	}
}

func TestARowsContextInTheTextIsItsTokensAndItsShare(t *testing.T) {
	t.Parallel()
	p := 51.1
	r := ListReply{Sessions: []Entry{{ID: "x", Folder: "web", State: "active", Activity: "idle",
		Context: &history.ContextUse{UsedTokens: 102345, Percent: &p}}}}
	if text := listText(r); !strings.Contains(text, "  context 102k (51.1%)") {
		t.Fatalf("text %q", text)
	}
}
