package login_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it.
func TestAnExtensionsServiceStartsNoReadOfTheLogin(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	f.h.ExtensionLives("a")
}
