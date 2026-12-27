package extension

import (
	"testing"

	"nestbox/internal/manifest"
)

func TestABriefIsCapitalisedWhateverItsFirstLetter(t *testing.T) {
	for in, want := range map[string]string{"list notes": "List notes", "\u8a18\u9304": "\u8a18\u9304",
		"\u00e9t\u00e9": "\u00c9t\u00e9", "": ""} {
		if got := manifest.Capital(in); got != want {
			t.Errorf("Capital(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNullIsNoValueOfAList(t *testing.T) {
	c := manifest.Command{Name: "add", Args: []manifest.Arg{{Name: "words", Brief: "text", Many: true}}}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", null]}`)); err == nil {
		t.Errorf("taken as %q", args)
	}
	if _, args, err := c.FromJSON([]byte(`{"words": ["a", 2]}`)); err != nil || len(args) != 2 || args[1] != "2" {
		t.Errorf("%q %v", args, err)
	}
}

func TestAToolsDescriptionSaysWhichFieldsAreSecondsBytesOrATime(t *testing.T) {
	cols := func(as ...string) *manifest.Output {
		o := &manifest.Output{}
		for i, a := range as {
			o.Columns = append(o.Columns, manifest.Column{Field: string(rune('a' + i)), As: a})
		}
		return o
	}
	x := &Installed{Name: "demo", Manifest: &manifest.Manifest{Brief: "show things", Commands: []manifest.Command{
		{Name: "none", Kind: manifest.Query, Brief: "list them", Output: cols(manifest.AsText, manifest.AsNumber)},
		{Name: "one", Kind: manifest.Query, Brief: "list them", Help: "More.", Output: cols(manifest.AsText, manifest.AsSeconds)},
		{Name: "open", Kind: manifest.Query, Brief: "list them", Help: "More", Output: cols(manifest.AsSeconds)},
		{Name: "three", Kind: manifest.Query, Brief: "list them", Output: cols(manifest.AsBytes, manifest.AsSeconds, manifest.AsText, manifest.AsTime)},
		{Name: "text", Kind: manifest.Action, Brief: "do it"},
	}}}
	want := []string{
		"List them (demo: show things).",
		"List them (demo: show things). More. Its rows give `b` in seconds.",
		"List them (demo: show things). More. Its rows give `a` in seconds.",
		"List them (demo: show things). Its rows give `a` in bytes, `b` in seconds and `d` as a time in UTC.",
		"Do it (demo: show things).",
	}
	tools := x.Tools()
	if len(tools) != len(want) {
		t.Fatalf("%d tools", len(tools))
	}
	for i, tool := range tools {
		if tool.Description != want[i] {
			t.Errorf("%s: %q", tool.Name, tool.Description)
		}
	}
}
