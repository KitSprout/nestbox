package extension

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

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
	x := Look(lay, h, "nightly", Row{Record: Record{Messages: &Sending{Credential: hash, Folders: []string{"web"}, Handling: "later"}}})
	if s := x.Record.Sending(); s.Handling != HandlingData || s.Folders[0] != "web" {
		t.Fatalf("the record's choice: %+v", s)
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

func TestWhatKeepsAnInstalledExtensionFromRunning(t *testing.T) {
	home := t.TempDir()
	install := func(name, dir string) *Installed {
		return Look(layout.Layout{Home: home, Data: filepath.Join(home, "data")}, manifest.ThisHost("0.5.0"), name, Row{Record: Record{Source: Source{Kind: FromFolder, Address: dir}}})
	}
	if x := install("notes", "../../../examples/extensions/notes"); x.Problem != "" {
		t.Errorf("a setting with a default: %s", x.Problem)
	} else if v, _ := x.Value(x.Manifest.Settings[0]); v != filepath.Join(home, "notes") {
		t.Errorf("the default is %s", v)
	}
	dir := t.TempDir()
	if x := install("gone", filepath.Join(dir, "x")); !strings.Contains(x.Problem, "is missing") || x.Manifest != nil {
		t.Errorf("a folder that is gone: %+v", x)
	}
	m := extdir.Head("a1", "1.0.0", "b") + `, "settings": [{"key": "host", "ask": "Host"}],
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	x := install("a1", dir)
	if reason := x.Unusable(); reason != `the setting "host" has no value; run 'nestbox extensions set a1'` {
		t.Errorf("a setting without a value: %s", reason)
	}
}
