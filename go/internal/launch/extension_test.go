package launch_test

import (
	"testing"
	"time"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, and the
// login shell is read once for it, as for the start of any service.
func TestTheStartOfAnExtensionsServiceReadsTheLoginShellLikeAnyOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	w.h.Clock.Advance(2 * time.Minute)
	w.h.Settle()
	before := w.reads
	w.h.ExtensionLives("alpha")
	if w.reads != before+1 {
		t.Errorf("read %d times", w.reads-before)
	}
}
