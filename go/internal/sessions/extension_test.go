package sessions_test

import (
	"testing"

	"nestbox/internal/coretest"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, and a
// session of the folder stays in its turn.
func TestTheEndOfAnExtensionsServiceEndsNoSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.ExtensionLives("web")
	if !w.busy("web") || w.busy("docs") {
		t.Error("the folder's session is not in its turn any more")
	}
}
