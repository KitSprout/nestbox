package selfupdate

import (
	"testing"

	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
)

// info is the release.json of version: from minimum on a host comes to it
// with its services running, and it converts the data of converts and later.
func info(version, minimum, converts string) releases.Info {
	return releases.Info{Version: version, MinimumCompatible: minimum, ConvertsFrom: converts}
}

func TestAReleaseWithNewFileNamesIsPlacedAndTriedWhenTheHostIsNotBelowItsMinimum(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) { s.PublishInfo(info("1.1.0", "1.0.0", "1.0.0"), script("1.1.0")) }})
	if up := e.upgrades(ipc.TypeUpgradeWarden); len(up) != 1 || up[0].Version != "1.1.0" {
		t.Fatalf("upgrade_warden %+v, %+v", up, e.nestboxUpdate())
	}
	if n := e.open("nestbox_update_waiting"); n != 0 {
		t.Fatalf("%d notices of an update that needs no one", n)
	}
}
