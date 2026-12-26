package inbox

import (
	"testing"

	"nestbox/internal/core/hooktext"
)

func TestThePartsOfTheSessionStartTextFitTheHookAnswer(t *testing.T) {
	t.Parallel()
	if got := hooktext.EventsTextMax + startMessagesTextMax + startHeadroom; got > turnTextMax {
		t.Fatalf("the parts take %d of %d", got, turnTextMax)
	}
	if startMessagesTextMax != 2000 || turnTextMax != hooktext.TurnTextMax {
		t.Fatalf("messages share %d, turn %d", startMessagesTextMax, turnTextMax)
	}
}
