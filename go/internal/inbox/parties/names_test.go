package parties

import (
	"slices"
	"testing"

	"nestbox/internal/inbox/form"
)

func TestASenderIsNamedWithAnyNameOfItsHostOrNone(t *testing.T) {
	hosts := []string{"box", "oldbox"}
	for _, c := range []struct {
		of         string
		source     form.Source
		names, not []string
	}{
		{"a session", form.Source{Type: SourceSession, ID: "cse_a", Address: "oldbox/web/1", Folder: "web"},
			[]string{"web/1", "box/web/1", "oldbox/web/1", "web", "box/web", "oldbox/web", "cse_a"},
			[]string{"", "web/2", "shed/web/1", "shed/web", "notes", "box", "1"}},
		{"one opened by hand", form.Source{Type: SourceFolder, ID: "pid:7", Address: "pid:7", Folder: "web"},
			[]string{"web", "box/web", "oldbox/web", "pid:7"}, []string{"", "box/pid:7"}},
		{"an extension", form.Source{Type: SourceExtension, ID: "ci", Address: "extension:ci"},
			[]string{"extension:ci", "ci"}, []string{"", "box/ci", "box/"}},
		{"nestbox", form.Source{Type: SourceNestbox}, nil, []string{"", "box", "box/"}},
	} {
		got := NamesOf(hosts, c.source)
		for _, name := range c.names {
			if !slices.Contains(got, name) {
				t.Errorf("%s is not named by %q: %q", c.of, name, got)
			}
		}
		for _, name := range c.not {
			if slices.Contains(got, name) {
				t.Errorf("%s is named by %q", c.of, name)
			}
		}
	}
}
