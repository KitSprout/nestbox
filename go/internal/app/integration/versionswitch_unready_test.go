package integration

import (
	"testing"

	"nestbox/internal/fakeclaude"
	"nestbox/internal/switchlog"
)

// The login has ended when the user runs the update to a version that converts the
// data, and a folder is turned off: no service can come online, and that says nothing
// against the new version. It stays, the folders still need the login, the event of
// before is the one that is open, and nothing says that nestbox went back.
func TestAnUpdateThatConvertsTheDataStaysWhereTheLoginHasEnded(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "off")
	o.confirmAtTerminal("disable", "off", "--now")
	if !eventually(func() bool { _, on := o.running()["off"]; return !on }) {
		t.Fatalf("the folder turned off still runs\n%s", o.logLines(`"off"`))
	}
	o.folders = []string{"web"}
	o.released("")
	steerAs(t, o.host, o.records, fakeclaude.Control{Auth: map[string]any{"loggedIn": false, "authMethod": "none"},
		Service: fakeclaude.Service{Register: true, AuthFailed: true}})
	needsLogin := func(v string) {
		t.Helper()
		if !within(onlinePatience, func() bool {
			doc, _, ok := o.statusJSON()
			for _, f := range []string{"entry", "web"} {
				s := folderStatus(doc, f)
				ok = ok && s != nil && s["state"] == "needs_action" && s["reason"] == "login_invalid"
			}
			off := folderStatus(doc, "off")
			return ok && path(doc, "nestbox", "version") == v && off != nil && off["state"] == "disabled"
		}) {
			t.Fatalf("on %s: %s\n%s", v, o.command("status"), o.logLines("login", "online.cause", "switch.", "keeper."))
		}
	}
	needsLogin(oldVersion)
	before := o.openEvents("login_invalid")
	if len(before) != 1 {
		t.Fatalf("%d events of the login are open", len(before))
	}

	goOn := o.holdBackup()
	ends := o.updateRun()
	o.waitLocked()
	j := o.journal()
	o.plantFormOne() // what the version before really leaves
	goOn()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	ends()
	if j.Kind != switchlog.KindConversion {
		t.Errorf("the journal: %+v", j)
	}
	needsLogin(newVersion)
	if now := o.openEvents("login_invalid"); len(now) != 1 || now[0]["id"] != before[0]["id"] {
		t.Errorf("the login's event was %v and is %v", before, now)
	}
	if n := len(o.recordedEvents("nestbox_rolled_back")); n != 0 {
		t.Errorf("events: %s", o.command("events", "--all"))
	}
	if n := len(o.running()); n != 0 {
		t.Errorf("%d services run without a login", n)
	}
	o.sys.down()
}
