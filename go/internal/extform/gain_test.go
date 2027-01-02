package extform

import (
	"testing"

	"nestbox/internal/manifest"
)

// What a manifest of interface 1 said counts beside the record: the commands it had, and
// whether the extension sends. Of one that did not send, sending is new; of one whose text is
// not known, the folders chosen for it say that it did.
func TestWhatWasAgreedToForInterface1IsHeldAgainstTheManifestOfNow(t *testing.T) {
	now := &manifest.Manifest{Interface: 2, Messages: &manifest.Messages{Send: "news of now"}}
	for name, c := range map[string]struct {
		text    string
		folders []string
		send    string
	}{
		"it sent":         {`{"interface": 1, "messages": {"send": "news", "subscribe": []}, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`, []string{"web"}, "news"},
		"it did not":      {`{"interface": 1, "messages": {"subscribe": []}, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`, nil, ""},
		"it is not known": {`{"interface": 1, "messages": {"subscribe": []}, "commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`, []string{"web"}, "news of now"},
	} {
		was := AgreedTo(Record{Messages: &Sending{Folders: c.folders}}, c.text, now)
		if was == nil || was.Messages.Send != c.send || len(was.Commands) != 1 || was.Commands[0].Name != "go" {
			t.Errorf("%s: %+v", name, was)
		}
	}
	if now.Messages.Send != "news of now" {
		t.Error("the manifest of now was changed")
	}
}

// What the manifest says of a service at first is what an extension gets with it. Once it is
// had, nothing that a later manifest says of it is new, and what was chosen stays.
func TestOnlyAServiceThatIsNewIsAsItsManifestHasItAtFirst(t *testing.T) {
	with := func(off bool) *manifest.Manifest {
		return &manifest.Manifest{Interface: 2, Service: &manifest.Service{Run: []string{"sh"}, OffAtFirst: off}}
	}
	for _, off := range []bool{false, true} {
		if r := Defaults(with(off), "/home/you", "/"); !r.ServiceAsked || r.ServiceOff != off {
			t.Errorf("added, off %v: %+v", off, r)
		}
		if g := Gain(&Installed{}, &manifest.Manifest{}, with(off)); !g.Service || g.Record.ServiceOff != off || len(g.Labels) != 1 || len(g.Permissions) != 1 {
			t.Errorf("brought by an update, off %v: %+v", off, g)
		}
		for _, chosen := range []bool{false, true} {
			x := &Installed{Manifest: with(!off), Record: Record{ServiceAsked: true, ServiceOff: chosen}}
			if g := Gain(x, with(!off), with(off)); g.Service || g.Record.ServiceOff != chosen || len(g.Labels)+len(g.Permissions) != 0 {
				t.Errorf("had, off %v, and now %v at first: %+v", chosen, off, g)
			}
		}
	}
}
