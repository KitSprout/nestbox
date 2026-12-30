package app

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
)

// What a folder can have the entry can have too, by the same name and with the same values
// and the same default, but for what says of a listed folder what it is and whether it
// runs. The entry alone has the one key that keeps messages from it.
func TestTheEntryHasEveryKeyThatAFolderHas(t *testing.T) {
	t.Parallel()
	ofAListedFolder := map[string]bool{"short": true, "path": true, "state": true, "expires": true, "config_dir": true}
	keys := map[string]map[string]decl.Key{"folder.": {}, "entry.": {}}
	for _, d := range programDecls() {
		for _, k := range d.Keys() {
			for scope := range keys {
				if name, ok := strings.CutPrefix(k.Name(), scope); ok {
					keys[scope][name] = k
				}
			}
		}
	}
	folder, entry := keys["folder."], keys["entry."]
	if len(folder) < 10 || entry["sender_only"] == nil {
		t.Fatalf("found are %d keys of a folder and %d of the entry", len(folder), len(entry))
	}
	for name, f := range folder {
		e := entry[name]
		switch {
		case ofAListedFolder[name] != (e == nil):
			t.Errorf("folder.%s: the entry has it: %v", name, e != nil)
		case e != nil && (e.Values() != f.Values() || e.Default() != f.Default() || e.OffAllowed() != f.OffAllowed()):
			t.Errorf("%s: a folder takes %q, by default %s, the entry %q, by default %s", name, f.Values(), f.Default(), e.Values(), e.Default())
		}
	}
	for name := range entry {
		if folder[name] == nil && name != "sender_only" {
			t.Errorf("the entry alone has entry.%s", name)
		}
	}
}
