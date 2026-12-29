package nestbox

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
)

func TestTheUpdateTextSaysWhatTheModeIsTheModeOf(t *testing.T) {
	e := newEnv(t, setup{})
	r := e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil)
	if !r.OK {
		t.Fatalf("update: %+v", r.Error)
	}
	if !strings.Contains(string(r.Data), "update mode auto") {
		t.Fatalf("the update text: %s", r.Data)
	}
}

func TestUpdateNowAnswersStableFieldsUnderTheProgramsName(t *testing.T) {
	e := newEnv(t, setup{})
	e.m.src = nil
	r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, struct{}{})
	var u coredecl.UpdateReply
	e.Decode(r, &u)
	if len(u.Parts) != 1 || u.Parts[0].Key != "nestbox" {
		t.Fatalf("parts %+v", u.Parts)
	}
	b, _ := json.Marshal(u.Parts[0].State)
	if !strings.Contains(string(b), `"reason":"no_release_key"`) || !strings.Contains(string(b), `"checking":false`) {
		t.Errorf("the fields: %s", b)
	}
	if u.Parts[0].Text != "nestbox is not checked (this build has no release key)." {
		t.Errorf("the text: %q", u.Parts[0].Text)
	}
}

func TestTheUpdateStateOfABuildWithNoReleaseKeySaysItDoesNotCheck(t *testing.T) {
	e := newEnv(t, setup{})
	e.m.src = nil
	r := e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil)
	if !strings.Contains(string(r.Data), "no release key") || strings.Contains(string(r.Data), "never") {
		t.Fatalf("the update text: %s", r.Data)
	}
}

// A build without a release key is not checked, for that reason, and shows no
// update mode auto, in the status and in the update list.
func TestABuildWithNoReleaseKeyIsNotCheckedAndShowsNoModeAuto(t *testing.T) {
	e := newEnv(t, setup{})
	e.m.src = nil
	st := e.m.updateState()
	if st["last_outcome"] != api.OutcomeNotChecked || st["last_reason"] != api.ReasonNoKey || st["mode"] == "auto" {
		t.Errorf("host.nestbox_update: %v", st)
	}
	r := e.Call(coretest.Terminal(), false, coredecl.OpUpdate, nil)
	var reply coredecl.UpdateReply
	e.Decode(r, &reply)
	for _, p := range reply.Parts {
		if p.Key != "nestbox" {
			continue
		}
		if p.Row == nil || p.Row.Mode == "auto" || p.Row.State != "not checked: this build has no release key" ||
			strings.Contains(p.Text, "auto") {
			t.Errorf("the update row: %+v %q", p.Row, p.Text)
		}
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
	if st := m.updateState(); st["last_outcome"] != api.OutcomeNotChecked || st["last_reason"] != api.ReasonNoKey {
		t.Errorf("host.nestbox_update: %v", st)
	}
}

func TestTheUpdateStateIsAllInItsDocumentedForm(t *testing.T) {
	e := newEnv(t, setup{})
	e.m.src = nil // so that it also says why it does not check
	e.PartOfUpdate("nestbox")
}
