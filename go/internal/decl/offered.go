package decl

import "encoding/json"

// Place is where a session that is offered tools runs.
type Place struct {
	// Listed says its folder is one of nestbox's: a session of a service, or one
	// the user opened by hand in a listed folder.
	Listed bool
	Entry  bool // the folder is the entry
	Hand   bool // the user opened it by hand
}

// Offers says whether a session at p is offered the tool t of an operation of
// kind k: outside the listed folders queries alone, but those that need one; elsewhere all but what only
// the entry has (what answers a change is there for the session's own), and to a session opened by hand neither a change of settings nor
// what needs a session of a service. The list of tools and the check of a call
// both go by it.
func (p Place) Offers(t Tool, k OpKind) bool {
	switch {
	case !p.Listed:
		return k == Query && !t.EntryOnly && !t.ServiceOnly && !t.ListedOnly
	case t.OwnOnly:
		return !p.Hand
	case t.EntryOnly || k == Change:
		return p.Entry && !p.Hand
	}
	return !p.Hand || !t.ServiceOnly
}

// ListedTool is one tool as Claude Code is given it.
type ListedTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]bool `json:"_meta,omitempty"`
}

// metaUserInteraction marks a tool Claude Code must always ask the user about.
const metaUserInteraction = "anthropic/requiresUserInteraction"

// emptySchema is the input schema of a tool that declares none: an object
// with no properties.
var emptySchema = json.RawMessage(`{"type":"object","properties":{}}`)

// ToolsAt are the declared tools that a session at p is offered.
func ToolsAt(decls []*Decl, p Place) []ListedTool {
	kinds := map[string]OpKind{}
	for _, d := range decls {
		for _, o := range d.Ops() {
			kinds[o.Name] = o.Kind
		}
	}
	out := []ListedTool{}
	for _, d := range decls {
		for _, t := range d.Tools() {
			if !p.Offers(t, kinds[t.Op]) {
				continue
			}
			l := ListedTool{Name: t.Name, Description: t.Description, InputSchema: t.SchemaIn(decls)}
			if len(l.InputSchema) == 0 {
				l.InputSchema = emptySchema
			}
			if t.Confirm == Asks {
				// Claude Code asks the user before every use of the tool, and
				// an allow rule does not skip it; dontAsk mode, and a -p run
				// with no one to answer, deny the call.
				l.Meta = map[string]bool{metaUserInteraction: true}
			}
			out = append(out, l)
		}
	}
	return out
}
