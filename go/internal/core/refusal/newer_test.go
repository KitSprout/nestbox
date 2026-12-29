package refusal

import (
	"strings"
	"testing"

	"nestbox/internal/store"
)

func TestTheAnswerOverANewerDatabaseNamesTheWaysOut(t *testing.T) {
	t.Parallel()
	for by, want := range map[string]string{
		"0.6.0":     "Run 'nestbox install --version 0.6.0' to bring the version that wrote it; 'nestbox install --version 0.5.0' after that goes back",
		"0.6.0-dev": "Install a newer nestbox. Or move /data/nestbox.db away",
	} {
		e := Newer(&store.NewerError{WrittenBy: by, MinReader: 3, Reader: 2}, "0.5.0", "/data/nestbox.db", true)
		if e.Code != CodeNewer || !strings.HasPrefix(e.Where, want) ||
			e.Message != "The database was written by nestbox "+by+" for readers of version 3 or newer; this nestbox 0.5.0 reads version 2, so it manages nothing." {
			t.Errorf("%+v", e)
		}
	}
}
