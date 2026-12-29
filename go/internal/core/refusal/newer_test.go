package refusal

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/store"
)

func TestTheAnswerOverANewerDatabaseNamesTheWaysOut(t *testing.T) {
	t.Parallel()
	e := Newer(&store.NewerError{WrittenBy: "0.6.0", MinReader: 3, Reader: 2}, "0.5.0", "Move it away.")
	if e.Code != api.CodeNewerData || e.Where != "Move it away." ||
		e.Message != "The database was written by nestbox 0.6.0 for readers of version 3 or newer; this nestbox 0.5.0 reads version 2, so it manages nothing." {
		t.Errorf("%+v", e)
	}
}
