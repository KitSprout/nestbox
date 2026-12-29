package extension

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

func TestAManifestMayHaveOnlyMessagesAndWhatIsNotBuiltYetRefusesIt(t *testing.T) {
	var head = extdir.Head("nightly", "1.0.0", "b")
	m, err := manifest.Parse([]byte(head+`, "messages": {"send": "the result of each backup"}}`), "0.4.0")
	if err != nil || m.Messages == nil || m.Messages.Send != "the result of each backup" || len(m.Commands) != 0 {
		t.Fatalf("only messages: %+v %v", m, err)
	}
	for name, c := range map[string][2]string{
		"no send":            {`, "messages": {}}`, "messages has neither send"},
		"not an object":      {`, "messages": "all"}`, "messages must be an object"},
		"a later capability": {`, "messages": {"send": "x", "stream": true}}`, `the field "stream" of messages is not known`},
		"events":             {`, "messages": {"subscribe": [{"kind": "event", "code": "folder_down", "run": ["./x.sh"]}]}}`, "nestbox's events, which is reserved"},
		"copies":             {`, "messages": {"subscribe": [{"kind": "message", "folders": true, "run": ["./x.sh"]}]}}`, "copies of the folders' messages, which is reserved"},
		"another kind":       {`, "messages": {"subscribe": [{"kind": "result", "run": ["./x.sh"]}]}}`, `is message, reply, status or state, not "result"`},
		"nothing run":        {`, "messages": {"subscribe": [{"kind": "reply"}]}}`, "has no run"},
		"a sender of status": {`, "messages": {"subscribe": [{"kind": "status", "from": "web", "run": ["./x.sh"]}]}}`, "from and label do not go with the kind status"},
		"a bad timeout":      {`, "messages": {"subscribe": [{"kind": "reply", "run": ["./x.sh"], "timeout": "soon"}]}}`, "must be a duration"},
		"nothing at all":     {`}`, "there is no command, no messages, no report and no service"},
	} {
		if _, err := manifest.Parse([]byte(head+c[0]), "0.4.0"); err == nil || !strings.Contains(err.Error(), c[1]) {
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
	h := manifest.ThisHost("1.0.0")
	if _, err := Open(lay, h, "nightly"); err != ErrNotInstalled {
		t.Fatalf("an extension without a record: %v", err)
	}
	if err := Save(lay, "nightly", Record{Messages: &Sending{Credential: hash, Folders: []string{"web"}, Handling: "later"}}); err != nil {
		t.Fatal(err)
	}
	x, err := Open(lay, h, "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := x.Sends(); !ok || s.Handling != HandlingData || s.Folders[0] != "web" {
		t.Fatalf("the record's choice: %+v %v", s, ok)
	}
	// A record carried to a manifest without messages loses them.
	if rec := Carry(Record{Messages: &Sending{}}, &manifest.Manifest{}); rec.Messages != nil {
		t.Fatal("messages were carried to a manifest without them")
	}
	if name, ok := Named(Address("nightly")); !ok || name != "nightly" {
		t.Fatalf("address: %q %v", name, ok)
	}
	if _, ok := Named("nightly"); ok {
		t.Fatal("a folder's name read as an extension")
	}
}

func TestWhatAnExtensionTakesIsReadWithItsEntriesInOrderAndAProgramThatIsMissingIsFound(t *testing.T) {
	dir := t.TempDir()
	var manifestText = extdir.Head("ci", "1.0.0", "b") + `, "messages": {"subscribe": [
		{"kind": "message", "label": "deploy", "run": ["./deploy.sh", "now"], "timeout": "30s"},
		{"kind": "message", "from": ["web", "box/docs/1"], "run": ["./take.sh"]},
		{"kind": "status", "run": ["./take.sh"]}]}}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "take.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := manifest.Check(dir, manifest.ThisHost("0.4.0"))
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "deploy.sh is missing") {
		t.Fatalf("problems: %q", r.Problems)
	}
	takes := r.Manifest.Messages.Subscribe
	for _, c := range []struct {
		kind    string
		senders []string
		labels  []string
		run     string
	}{
		{manifest.TakesMessage, []string{"web", "box/web/2"}, []string{"deploy"}, "./deploy.sh"},
		{manifest.TakesMessage, []string{"web", "box/web/2"}, nil, "./take.sh"},
		{manifest.TakesMessage, []string{"docs", "box/docs/1"}, nil, "./take.sh"},
		{manifest.TakesMessage, []string{"docs", "box/docs/2"}, nil, ""},
		{manifest.TakesReply, []string{"web"}, nil, ""},
		{manifest.TakesStatus, nil, nil, "./take.sh"},
	} {
		got, ok := manifest.TakeFor(takes, c.kind, c.senders, c.labels)
		if ok != (c.run != "") || ok && got.Run[0] != c.run {
			t.Errorf("%+v: %+v %v", c, got, ok)
		}
	}
	if takes[0].Limit() != 30*time.Second || takes[1].Limit() != manifest.ItemTimeout {
		t.Errorf("limits: %s %s", takes[0].Limit(), takes[1].Limit())
	}
	if s := manifest.What(takes); s != "messages labelled deploy, and messages from web or box/docs/1" {
		t.Errorf("what it takes: %q", s)
	}
	if p := strings.Join(r.Manifest.Programs(), " "); p != "deploy.sh take.sh" {
		t.Errorf("programs: %q", p)
	}
}

func TestAnUpdateToAVersionThatOnlyAnswersTakesTheRightToSendBack(t *testing.T) {
	rec := Record{Messages: &Sending{Credential: "c", Folders: []string{"web"}, Handling: HandlingTask, Task: "do it", From: Allowed{All: true}}}
	only := &manifest.Manifest{Messages: &manifest.Messages{Subscribe: []manifest.Take{{Kind: manifest.TakesMessage}}}}
	if s := Carry(rec, only).Messages; s == nil || len(s.Folders) != 0 || s.Handling != HandlingData || s.Task != "" || s.Credential != "c" || !s.From.All {
		t.Errorf("carried over: %+v", s)
	}
	if len(rec.Messages.Folders) != 1 {
		t.Error("the record it comes from was changed")
	}
	both := &manifest.Manifest{Messages: &manifest.Messages{Send: "news"}}
	if s := Carry(rec, both).Messages; len(s.Folders) != 1 || s.Task != "do it" {
		t.Errorf("one that still sends: %+v", s)
	}
}
