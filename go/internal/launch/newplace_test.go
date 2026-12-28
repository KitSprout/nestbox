package launch_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"nestbox/internal/ipc"
)

// atFormerPlace has the keeper hold and run the folder's service as a version
// started it that kept the settings file elsewhere: none is at its place now,
// while the record names what the service started with.
func (w *world) atFormerPlace(folder string) {
	w.t.Helper()
	spec := w.spec(folder)
	path := w.h.Layout.ServiceSettings(ipc.Folder(folder).Parts())
	spec.Args = slices.Clone(spec.Args)
	spec.Args[slices.Index(spec.Args, path)] = "/former/" + folder + "/settings.json"
	w.h.Keeper.Holds(spec.WithID())
	if err := os.Remove(path); err != nil {
		w.t.Fatal(err)
	}
}

// A file that is not at its place is written before the service starts, though
// the record already names its content: nothing is told and it starts once.
func TestASettingsFileThatIsNotAtItsPlaceIsWrittenBeforeTheServiceStarts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	path := w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts())
	good := w.fileText(path)
	w.atFormerPlace("alpha")
	w.h.RestartKeeper()
	if got := w.fileText(path); got != good || good == "" {
		t.Fatalf("the service started with %q", got)
	}
	pid := w.service("alpha").PID
	w.advance(3 * time.Minute)
	if n := len(w.h.EventsOf("service_settings_restored")); n != 0 || w.service("alpha").PID != pid {
		t.Errorf("%d events; the service runs as %d, was %d", n, w.service("alpha").PID, pid)
	}
}

// Under a new warden alone the service runs on with the file it has elsewhere:
// neither an event nor a restart comes of the one that is not at the new place.
func TestAServiceThatRunsWithItsFileElsewhereRunsOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	pid := w.service("alpha").PID
	w.atFormerPlace("alpha")
	w.h.Restart()
	w.advance(5 * time.Minute)
	if s := w.service("alpha"); s.PID != pid || s.State != ipc.StateRunning {
		t.Fatalf("the service was %d and is %+v", pid, s)
	}
	if n := len(w.h.EventsOf("service_settings_restored")); n != 0 {
		t.Errorf("%d events", n)
	}
	w.restartNow("alpha")
	path := w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts())
	if !hasArg(w.spec("alpha").Args, path) || w.fileText(path) == "" {
		t.Errorf("restarted, it has %v", w.spec("alpha").Args)
	}
}

// A file that a command changed while the service did not run is put back before
// it starts, and that is told.
func TestAFileChangedWhileTheServiceIsStoppedIsPutBackBeforeItStarts(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	path := w.h.Layout.ServiceSettings(ipc.Folder("alpha").Parts())
	good := w.fileText(path)
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.h.RestartKeeper()
	if got := w.fileText(path); got != good {
		t.Fatalf("the service started with %q", got)
	}
	if n := len(w.h.EventsOf("service_settings_restored")); n != 1 {
		t.Errorf("%d events", n)
	}
}
