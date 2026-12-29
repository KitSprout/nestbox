package records

import (
	"slices"
	"testing"
)

func TestASessionIsNamedWithAnyNameOfItsHostOrNone(t *testing.T) {
	hosts := []string{"studio", "attic"}
	both := []string{"studio/web/3", "attic/web/3"}
	for name, want := range map[string][]string{
		"studio/web/3": both, "attic/web/3": both, "web/3": append(slices.Clone(both), "web/3"),
		"shed/web/3": {"shed/web/3"}, "web": {"web"}, "studio/web": {"studio/web"}, "cse_1": {"cse_1"}, "": {""}, "web/0": {"web/0"}, "web/03": {"web/03"},
		"/3": {"/3"}, "a/b/c/3": {"a/b/c/3"}, "extension:notes": {"extension:notes"}, "person:amy": {"person:amy"},
		"studio/3": {"studio/studio/3", "attic/studio/3", "studio/3"},
	} {
		if got := Addresses(hosts, name); !slices.Equal(got, want) {
			t.Errorf("%q stands for %q, want %q", name, got, want)
		}
	}
}

func TestAFolderIsNamedWithAnyNameOfItsHostOrNone(t *testing.T) {
	for name, want := range map[string]string{"web": "web", "studio/web": "web", "attic/web": "web", "shed/web": "shed/web", "studio/web/3": "studio/web/3", "studio": "studio"} {
		if got := FolderOf([]string{"studio", "attic"}, name); got != want {
			t.Errorf("%q is %q, want %q", name, got, want)
		}
	}
}
