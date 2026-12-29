package manifest

import (
	"strings"
	"testing"
)

func TestATargetsNameIsOfAnyScriptAndComparedInOneForm(t *testing.T) {
	for name, want := range map[string]string{"amy": "amy", "\u5c0f\u660e": "\u5c0f\u660e", "ζωή": "ζωή", "Zoe\u0308": "Zo\u00eb", "\u0915\u093f\u0930\u0923": "\u0915\u093f\u0930\u0923", "a.b_c-٤": "a.b_c-٤",
		strings.Repeat("é", 64): strings.Repeat("é", 64), strings.Repeat("e\u0301", 64): strings.Repeat("é", 64)} {
		if got, err := TargetName(name); err != nil || got != want {
			t.Errorf("%q: %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"", "bob b", "a/b", "a@b", "a:b", "a\nb", "\u0301a", "\xff", "a\u200bb", "🙂", strings.Repeat("a", 65)} {
		if got, err := TargetName(name); err == nil {
			t.Errorf("%q is taken as %q", name, got)
		}
	}
}

func TestATargetsAddressIsReadInItsParts(t *testing.T) {
	for text, want := range map[string]TargetAddress{"person:amy": {"person", "amy", "", ""}, " person:amy/docs ": {"person", "amy", "", "docs"},
		"host:studio@link/docs/2": {"host", "studio", "link", "docs/2"}, "ticket:42@desk": {"ticket", "42", "desk", ""}, "person:": {"person", "", "", ""}, "person:amy@": {"person", "amy@", "", ""}} {
		if got, ok := TargetOf(text); !ok || got != want {
			t.Errorf("%q: %+v, %v", text, got, ok)
		}
	}
	for _, text := range []string{"docs", "studio/docs/2", "", ":amy", "Per son:amy"} {
		if got, ok := TargetOf(text); ok {
			t.Errorf("%q: %+v", text, got)
		}
	}
	if got := (TargetAddress{"host", "studio", "link", "docs"}).String(); got != "host:studio/docs" {
		t.Error(got)
	}
}
