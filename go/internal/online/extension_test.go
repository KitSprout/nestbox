package online

import (
	"testing"

	"nestbox/internal/ipc"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, and the
// folder's verdict and its last restart stay.
func TestAnExtensionsServiceIsNotJudgedAsTheFolderOfItsName(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	last := f.m.f["a"].lastRestart
	asked := len(f.sentFor(ipc.TypeGetOutput, "a"))
	f.h.ExtensionLives("a")
	f.wantState("a", StateOnline, "")
	if now := f.m.f["a"].lastRestart; now != last || len(f.sentFor(ipc.TypeGetOutput, "a")) != asked {
		t.Errorf("the folder's last restart is %+v, was %+v", now, last)
	}
	if len(f.m.f) != 2 {
		t.Errorf("%d services are judged", len(f.m.f))
	}
}
