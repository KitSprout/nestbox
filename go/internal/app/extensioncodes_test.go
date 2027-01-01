package app

import (
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

// The event codes that an extension can name are part of the contract with
// extensions: a code of the program that is not among them cannot be subscribed
// to, and one that the program no longer raises is still taken.
func TestTheContractOfExtensionsHasEveryEventCode(t *testing.T) {
	raised := map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Codes() {
			raised[c.Name()] = true
			records, gone, known := manifest.EventCode(c.Name())
			switch {
			case !known:
				t.Errorf("%s is not in the contract with extensions: add it to eventCodes in internal/manifest/eventcodes.go", c.Name())
			case records != (c.Kind() == decl.RecordEvent):
				t.Errorf("%s: that it only records is %v in the contract and %v in its declaration", c.Name(), records, !records)
			case gone:
				t.Errorf("%s is marked as gone and is declared", c.Name())
			}
		}
	}
	for _, name := range manifest.EventCodes() {
		if _, gone, _ := manifest.EventCode(name); !gone && !raised[name] {
			t.Errorf("%s is not declared any more: mark it as gone in internal/manifest/eventcodes.go, and do not take it out", name)
		}
	}
}
