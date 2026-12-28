package plugin_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, and no
// self-test is run for its start.
func TestTheStartOfAnExtensionsServiceTestsNoPlugin(t *testing.T) {
	t.Parallel()
	w := newWorld(t, map[string]string{"a": "1.0.0"}, "a")
	w.h.Settle()
	before := len(w.testedVersions())
	w.h.ExtensionLives("a")
	if n := len(w.testedVersions()); n != before {
		t.Errorf("%d self-tests ran", n-before)
	}
}
