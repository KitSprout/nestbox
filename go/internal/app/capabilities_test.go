package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/decl"
)

// What a capability says of the rest of the program is there: the module whose
// work rests on it and the setting that needs it; and a pattern that stands in
// another package names one.
func TestTheCapabilitiesNameWhatTheProgramHas(t *testing.T) {
	var modules, keys []string
	var capabilities, patterns int
	for _, d := range programDecls() {
		modules = append(modules, d.Module())
		for _, k := range d.Keys() {
			keys = append(keys, k.Name())
		}
	}
	for _, d := range programDecls() {
		for _, c := range d.Capabilities() {
			capabilities++
			if !slices.Contains(modules, c.Owner) {
				t.Errorf("%s: no module %q", c.Name, c.Owner)
			}
			if c.Need == decl.RequiredWhile && !slices.Contains(keys, c.While) {
				t.Errorf("%s: no setting %q", c.Name, c.While)
			}
		}
		for _, p := range d.Patterns() {
			patterns++
			if fi, err := os.Stat(filepath.Join("..", filepath.FromSlash(p.In))); p.In != "" && (err != nil || !fi.IsDir()) {
				t.Errorf("%s: no package %q", p.Name, p.In)
			}
		}
	}
	if capabilities == 0 || patterns == 0 {
		t.Errorf("%d capabilities and %d patterns are declared", capabilities, patterns)
	}
}
