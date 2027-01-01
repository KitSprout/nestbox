package nestbox

import (
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/versions/asked"
)

// A build without a release key is not checked, for that reason, and shows no update mode
// auto; an update asked for says so.
func TestABuildWithNoReleaseKeyIsNotCheckedAndShowsNoModeAuto(t *testing.T) {
	e := newEnv(t, setup{})
	e.m.src = nil
	st := e.nestboxUpdate()
	if st["last_outcome"] != api.OutcomeNotChecked || st["last_reason"] != api.ReasonNoKey || st["mode"] == "auto" {
		t.Errorf("host.nestbox: %v", st)
	}
	if got := e.switchText(); got != "not checked: this build has no release key" {
		t.Errorf("shown as %q", got)
	}
	var p answered
	e.Decode(e.Call(coretest.Terminal(), true, asked.OpUpdate, struct{}{}), &p)
	if p.Checking || p.Reason != api.ReasonNoKey || p.Text != "nestbox is not checked (this build has no release key)." {
		t.Errorf("asked for: %+v", p)
	}
}

// A module that trusts no release key never builds a source, whatever keys
// the program has built in, and its status says it does not check.
func TestAModuleWithoutKeysDoesNotCheck(t *testing.T) {
	m := New(WithoutKeys())
	m.readExe = fakeReadExe
	coretest.New(t, coretest.Options{Version: "1.0.0", Folders: []string{"a"}}, &world{}, alone{m, &world{}})
	if m.src != nil {
		t.Fatal("a source was built without keys")
	}
	if v := m.Versions(); v.Outcome != api.OutcomeNotChecked || v.Reason != api.ReasonNoKey {
		t.Errorf("host.nestbox: %+v", v)
	}
}
