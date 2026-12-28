package claudever

import (
	"testing"

	"nestbox/internal/ipc"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, its
// program is no version of Claude Code, and its death is no damaged one's.
func TestTheProgramOfAnExtensionIsNoClaudeCode(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	e.ExtensionLives("a")
	f := e.W.Facts()
	if v := f.ClaudeVersion(ipc.Folder("a")); v != oldV || f.ClaudeVersion(ipc.Extension("a")) != "" {
		t.Errorf("the folder runs %q, the extension %q", v, f.ClaudeVersion(ipc.Extension("a")))
	}
	if e.m.rep.suspect {
		t.Error("the executable of Claude Code is suspected")
	}
}
