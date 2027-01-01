package inbox_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it: its
// environment is not the one that programs are run in.
func TestAnExtensionsServiceGivesNoEnvironmentForItems(t *testing.T) {
	t.Parallel()
	newWorld(t, opt{}).h.ExtensionLives("web")
}
