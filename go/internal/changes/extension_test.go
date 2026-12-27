package changes_test

import (
	"testing"
)

// An extension's service with a folder's name is not taken for the folder's: no
// subscriber of this package is told of it, whatever becomes of it, and its
// failed starts are not those of the folder's new options.
func TestTheFailuresOfAnExtensionsServiceAreNotTheFolders(t *testing.T) {
	t.Parallel()
	w := newWorldWith(t, "", &others{spec: true})
	w.Settle()
	w.confirmCapacity()
	w.Settle()
	w.ExtensionLives("web")
	if v := keyCapacity.For(w.o.c.Settings(), "web"); !v.Set || len(w.EventsOf("settings_rolled_back")) != 0 {
		t.Errorf("fallen back: %+v", v)
	}
}
