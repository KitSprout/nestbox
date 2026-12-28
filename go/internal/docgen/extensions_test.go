package docgen

import (
	"strings"
	"testing"

	"nestbox/internal/decl"
)

func TestTheContractOfExtensionsIsFilledIntoItsDocument(t *testing.T) {
	c := Contract{
		Parts: []decl.ManifestPart{{Doc: "The file.", Fields: []decl.ManifestField{{Name: "page", Holds: "[object](#part-page)", Doc: "a page"}}},
			{Name: "page", Doc: "A page.", Fields: []decl.ManifestField{{Name: "url", Holds: "a text", Doc: "its address", Required: true}}}},
		Capabilities: []decl.ExtensionCapability{{Name: "page", Doc: "It has a page.",
			Rows: []decl.ExtensionRow{{Label: "Opens", Takes: "yes or no", Default: "yes", Writes: "page", When: "with `url`"}}}},
		EventCodes: []string{"a_down", "b_down"},
		Anchor:     func(p string) string { return "part-" + p },
		Samples:    map[string]string{"page": "{}\n"},
	}
	places := func(names ...string) string {
		out := "before\n"
		for _, n := range names {
			out += "<!-- generated: " + n + " -->\nstale\n<!-- end: " + n + " -->\n"
		}
		return out + "after\n"
	}
	text, err := Fill(places("capabilities", "manifest", "event codes"), c.Blocks())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"before\n", "after\n", "| [`page`](#part-page) | It has a page. | nothing |", "| `Opens` | `page`, with `url` | yes or no | yes |",
		"#### Part `page`\n\nA page.\n", "| `url` | a text | required: its address |", "```json\n{}\n```", "\n`a_down`, `b_down`\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the document has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "stale") {
		t.Error("what stood there before is still there")
	}
	if again, err := Fill(text, c.Blocks()); err != nil || again != text {
		t.Errorf("filled a second time it is another: %v", err)
	}
	for _, bad := range []string{places("capabilities", "manifest"), places("capabilities", "manifest", "event codes", "more"),
		places("capabilities", "manifest", "manifest", "event codes")} {
		if _, err := Fill(bad, c.Blocks()); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}
