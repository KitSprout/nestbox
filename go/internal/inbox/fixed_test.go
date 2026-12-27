package inbox

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core/hooktext"
)

func TestThePartsOfTheSessionStartTextFitTheHookAnswer(t *testing.T) {
	t.Parallel()
	if got := hooktext.EventsTextMax + startMessagesTextMax + startHeadroom; got > api.TurnTextMax {
		t.Fatalf("the parts take %d of %d", got, api.TurnTextMax)
	}
	if startMessagesTextMax != 2000 || api.TurnTextMax != 9000 {
		t.Fatalf("messages share %d, turn %d", startMessagesTextMax, api.TurnTextMax)
	}
}
