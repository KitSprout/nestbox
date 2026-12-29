package extensions

import (
	"slices"
	"testing"

	"nestbox/internal/extension"
)

// Readings overlap: one in a worker ends after a later one at a change. What an
// earlier one found never takes the place of what a later one did, also not of what
// that one no longer found.
func TestAnEarlierReadingNeverTakesTheLaterOnesPlace(t *testing.T) {
	x := func(name, version string) *extension.Installed {
		return &extension.Installed{Name: name, Record: extension.Record{Version: version}}
	}
	list := func(b *book) (out []string) {
		for _, x := range b.list {
			out = append(out, x.Name+" "+x.Record.Version)
		}
		return out
	}
	type reading struct {
		name  string
		n     int
		found []*extension.Installed
	}
	whole := []*extension.Installed{x("a", "1"), x("b", "1")}
	for name, c := range map[string]struct {
		readings []reading
		want     []string
	}{
		"in their order":                      {[]reading{{"", 1, whole}, {"", 2, []*extension.Installed{x("b", "2")}}}, []string{"b 2"}},
		"a whole one late":                    {[]reading{{"", 2, []*extension.Installed{x("b", "2")}}, {"", 1, whole}}, []string{"b 2"}},
		"one of an extension":                 {[]reading{{"", 1, whole}, {"a", 2, []*extension.Installed{x("a", "2")}}}, []string{"a 2", "b 1"}},
		"that one before the whole":           {[]reading{{"a", 2, []*extension.Installed{x("a", "2")}}, {"", 1, whole}}, []string{"a 2", "b 1"}},
		"that one after a later whole":        {[]reading{{"", 2, whole}, {"a", 1, nil}}, []string{"a 1", "b 1"}},
		"removed since the whole one began":   {[]reading{{"a", 2, nil}, {"", 1, whole}}, []string{"b 1"}},
		"two of an extension, the first late": {[]reading{{"", 1, whole}, {"a", 3, nil}, {"a", 2, []*extension.Installed{x("a", "2")}}}, []string{"b 1"}},
		"added":                               {[]reading{{"", 1, whole}, {"aa", 2, []*extension.Installed{x("aa", "1")}}}, []string{"a 1", "aa 1", "b 1"}},
	} {
		b := &book{one: map[string]int{}}
		for _, r := range c.readings {
			b.take(r.name, r.n, r.found)
		}
		if got := list(b); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
