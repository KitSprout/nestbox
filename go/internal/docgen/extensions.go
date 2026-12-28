package docgen

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/decl"
)

// Contract is what the document for extensions says of the contract between
// nestbox and an extension, each part from its declaration.
type Contract struct {
	Parts        []decl.ManifestPart
	Capabilities []decl.ExtensionCapability
	EventCodes   []string
	// Anchor is the place of a part of the manifest in the document.
	Anchor func(part string) string
	// Samples are manifests by the capability they show.
	Samples map[string]string
}

// Blocks are the generated parts of the document by name.
func (c Contract) Blocks() map[string]string {
	return map[string]string{"capabilities": c.capabilities(), "manifest": c.manifest(), "event codes": c.codes()}
}

// capabilities lists what the user is told and asked for each capability.
func (c Contract) capabilities() string {
	var b strings.Builder
	var rows, menu [][]string
	for _, x := range c.Capabilities {
		told := strings.Join(x.Permission, "<br>")
		if told == "" {
			told = "nothing"
		}
		rows = append(rows, []string{fmt.Sprintf("[`%s`](#%s)", x.Name, c.Anchor(x.Name)), x.Doc, told})
		for _, r := range x.Rows {
			menu = append(menu, []string{fmt.Sprintf("`%s`", r.Label), "`" + x.Name + "`" + spaced(r.When), r.Takes, r.Default})
		}
	}
	table(&b, []string{"Capability", "What it is", "What the user is told before adding"}, rows)
	b.WriteString("In the menu the user chooses:\n\n")
	table(&b, []string{"Row", "For", "Choices", "Without a change"}, menu)
	return b.String()
}

func spaced(s string) string {
	if s == "" {
		return ""
	}
	return ", " + s
}

// manifest lists the fields of each part under a heading of its own.
func (c Contract) manifest() string {
	var b strings.Builder
	for i, p := range c.Parts {
		if i > 0 {
			fmt.Fprintf(&b, "#### Part `%s`\n\n", p.Name)
		}
		fmt.Fprintf(&b, "%s\n\n", p.Doc)
		var rows [][]string
		for _, f := range p.Fields {
			doc := f.Doc
			if f.Required {
				doc = "required: " + doc
			}
			rows = append(rows, []string{"`" + f.Name + "`", f.Holds, doc})
		}
		table(&b, []string{"Field", "Holds", "Meaning"}, rows)
		if s := c.Samples[p.Name]; s != "" {
			fmt.Fprintf(&b, "```json\n%s\n```\n\n", strings.TrimSpace(s))
		}
	}
	return b.String()
}

func (c Contract) codes() string {
	return "`" + strings.Join(c.EventCodes, "`, `") + "`\n"
}

// Fill puts the blocks in their places in a document that is written by hand:
// between a line <!-- generated: name --> and the line <!-- end: name -->. A
// block without a place, or a place without a block, is an error.
func Fill(text string, blocks map[string]string) (string, error) {
	names := make([]string, 0, len(blocks))
	for n := range blocks {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		from, to := "<!-- generated: "+n+" -->\n", "<!-- end: "+n+" -->\n"
		before, rest, ok := strings.Cut(text, from)
		_, after, ended := strings.Cut(rest, to)
		if !ok || !ended || strings.Contains(after, from) {
			return "", fmt.Errorf("the document has no one place for %q, between %q and %q", n, strings.TrimSpace(from), strings.TrimSpace(to))
		}
		text = before + from + "\n" + strings.TrimSpace(blocks[n]) + "\n\n" + to + after
	}
	if n := strings.Count(text, "<!-- generated: "); n != len(blocks) {
		return "", fmt.Errorf("the document has %d places for %d generated blocks", n, len(blocks))
	}
	return text, nil
}
