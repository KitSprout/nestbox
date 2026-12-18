package usage

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
)

// The empty history says why in words and names the key without
// parentheses.
func TestTheEmptyHistorySaysRecordingIsOffInWords(t *testing.T) {
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range d.Commands() {
		if c.List == nil {
			continue
		}
		for _, e := range c.List.EmptyBecause {
			if strings.Contains(e.Line, "(") || !strings.Contains(e.Line, "usage.record") {
				t.Errorf("%s: %q", c.Name, e.Line)
			}
		}
	}
}

// The history's --kind names every quota kind the table has words for,
// five_hour among them.
func TestTheKindFilterNamesEveryKnownQuotaKind(t *testing.T) {
	d := decl.New(Name)
	New().Declare(d)
	for _, c := range d.Commands() {
		for _, f := range c.Flags {
			if c.Name != "usage history" || f.Name != "kind" {
				continue
			}
			for kind := range quotaWords {
				if !strings.Contains(f.Doc, kind) {
					t.Errorf("--kind does not name %s: %q", kind, f.Doc)
				}
			}
			return
		}
	}
	t.Fatal("no --kind on usage history")
}
