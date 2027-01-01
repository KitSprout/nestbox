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
