package sessions

import (
	"encoding/json"
	"strings"
	"testing"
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
