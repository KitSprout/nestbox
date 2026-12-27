package selfupdate

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it.
func TestAnExtensionsServiceMovesNoUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0"})
	e.ExtensionLives("a")
}
