package reports_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it: its
// environment is not the one that programs are run in.
func TestAnExtensionsServiceGivesNoEnvironmentForReports(t *testing.T) {
	t.Parallel()
	newWorld(t).ExtensionLives("web")
}
