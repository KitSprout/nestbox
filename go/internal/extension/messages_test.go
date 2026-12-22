package extension

import (
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func TestAManifestMayHaveOnlyMessagesAndWhatIsNotBuiltYetRefusesIt(t *testing.T) {
	const head = `{"interface": 1, "name": "nightly", "version": "1.0.0", "brief": "b"`
	m, err := Parse([]byte(head+`, "messages": {"send": "the result of each backup"}}`), "0.4.0")
	if err != nil || m.Messages == nil || m.Messages.Send != "the result of each backup" || len(m.Commands) != 0 {
		t.Fatalf("only messages: %+v %v", m, err)
	}
	for name, c := range map[string][2]string{
		"no send":            {`, "messages": {}}`, "messages.send is missing"},
		"not an object":      {`, "messages": "all"}`, "messages must be an object"},
		"a later capability": {`, "messages": {"send": "x", "subscribe": []}}`, `the field "subscribe" of messages is not known`},
		"nothing at all":     {`}`, "there is no command and no messages"},
	} {
		if _, err := Parse([]byte(head+c[0]), "0.4.0"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestACredentialIsKeptApartAndTheRecordHoldsOnlyItsHash(t *testing.T) {
	lay := layout.Layout{Home: t.TempDir()}
	lay.Data = lay.Home + "/data"
	hash, err := IssueCredential(lay, "nightly")
	if err != nil {
		t.Fatal(err)
	}
	cred := Credential(lay, "nightly")
	if len(cred) != 64 || cred == hash || !(Sending{Credential: hash}).Holds(cred) || (Sending{Credential: hash}).Holds(hash) ||
		(Sending{}).Holds("") {
		t.Fatalf("credential %q, hash %q", cred, hash)
	}
	if _, ok := SendingOf(lay, "nightly"); ok {
		t.Fatal("an extension without a record sends")
	}
	if err := Save(lay, "nightly", Record{Messages: &Sending{Credential: hash, Folders: []string{"web"}, Handling: "later"}}); err != nil {
		t.Fatal(err)
	}
	if s, ok := SendingOf(lay, "nightly"); !ok || s.Handling != HandlingData || s.Folders[0] != "web" {
		t.Fatalf("the record's choice: %+v %v", s, ok)
	}
	// A record carried to a manifest without messages loses them.
	if rec := Carry(Record{Messages: &Sending{}}, &Manifest{}); rec.Messages != nil {
		t.Fatal("messages were carried to a manifest without them")
	}
	if name, ok := Named(Address("nightly")); !ok || name != "nightly" {
		t.Fatalf("address: %q %v", name, ok)
	}
	if _, ok := Named("nightly"); ok {
		t.Fatal("a folder's name read as an extension")
	}
}
