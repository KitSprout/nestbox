package usage_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it.
func TestAnExtensionsServiceNamesNoClaudeCodeForTheUsage(t *testing.T) {
	t.Parallel()
	w, h := newWorld(t)
	read := len(w.exes)
	h.ExtensionLives("entry")
	if len(w.exes) != read {
		t.Errorf("the usage was read with %q", w.exes[read:])
	}
}
