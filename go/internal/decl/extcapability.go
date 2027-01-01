package decl

import "strings"

// ExtensionCapability is one thing an extension can be beside its commands: a
// field of its manifest, what the user is told of it before adding, and what
// the user chooses for it. What it does is code of its own.
type ExtensionCapability struct {
	Name string // the manifest's field
	Doc  string // what the extension does with it, in one sentence
	// Permission are the lines the user agrees to, "" lines none; a word in
	// braces stands for what the manifest at hand says.
	Permission []string
	// Rows are its rows in the menu.
	Rows []ExtensionRow
}

// ExtensionRow is a row of the menu in which the user chooses something for an
// extension.
type ExtensionRow struct {
	Label   string
	Takes   string // what can be chosen
	Default string // what adding gives without a change
	Writes  string // the choice it writes, as the object of the choices has it
	When    string // when the row is there; "" with the capability always
}

// Row is the capability's row that writes a choice.
func (x ExtensionCapability) Row(writes string) ExtensionRow {
	for _, r := range x.Rows {
		if r.Writes == writes {
			return r
		}
	}
	return ExtensionRow{}
}

// ManifestPart is one object of an extension's manifest with its fields, which
// the parser takes and the documents list.
type ManifestPart struct {
	Name   string // its place, such as messages.subscribe; "" for the manifest itself
	Doc    string // what it is, in one sentence
	Fields []ManifestField
}

// ManifestField is a field of a part.
type ManifestField struct {
	Name     string
	Holds    string // the form of its value, in a few words
	Doc      string
	Required bool
}

// Names are the names of the part's fields.
func (p ManifestPart) Names() []string {
	var out []string
	for _, f := range p.Fields {
		out = append(out, f.Name)
	}
	return out
}

func (c *checker) extensionCapability(x ExtensionCapability) {
	bad := func(what string) { c.bad("extension capability %q: %s", x.Name, what) }
	if !oneSentence(x.Doc) {
		bad("the description must be one sentence starting with a capital letter")
	}
	for _, p := range x.Permission {
		if strings.TrimSpace(p) == "" || strings.Count(p, "{") != strings.Count(p, "}") {
			bad("a line of its permission is empty or has a brace alone")
		}
	}
	seen := map[string]bool{}
	for _, r := range x.Rows {
		if r.Label == "" || r.Takes == "" || r.Default == "" || r.Writes == "" {
			bad("a row needs its label, what it takes, its default and the choice it writes")
		}
		if seen[r.Writes] {
			bad("two rows write " + r.Writes)
		}
		seen[r.Writes] = true
	}
}

// ExtensionCapabilitiesOf collects the capabilities that decls declare.
func ExtensionCapabilitiesOf(decls []*Decl) []ExtensionCapability {
	var out []ExtensionCapability
	for _, d := range decls {
		out = append(out, d.extensionCapabilities...)
	}
	return out
}
