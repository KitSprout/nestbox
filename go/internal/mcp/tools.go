package mcp

import (
	"encoding/json"

	"nestbox/internal/decl"
)

// Roles of the session a tool process runs under, from the service's
// environment.
const (
	RoleEntry  = "entry"
	RoleFolder = "folder"
)

// metaUserInteraction marks a tool Claude Code must always ask the user about.
const metaUserInteraction = "anthropic/requiresUserInteraction"

// emptySchema is the input schema of a tool that declares none: an object
// with no properties.
var emptySchema = json.RawMessage(`{"type":"object","properties":{}}`)

// listed is one tool as tools/list shows it.
type listed struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]bool `json:"_meta,omitempty"`
}

// toolsFor lists the tools of the declarations for a session of role. A
// tool declared for the entry only, and a tool of a change operation, are left
// out of every role but the entry's; a role not known gets the folder's list,
// the narrower one. The warden refuses such a call from other sessions
// whatever this list says.
func toolsFor(decls []*decl.Decl, role string) []listed {
	opKind := map[string]decl.OpKind{}
	for _, d := range decls {
		for _, o := range d.Ops() {
			opKind[o.Name] = o.Kind
		}
	}
	out := []listed{}
	for _, d := range decls {
		for _, t := range d.Tools() {
			if role != RoleEntry && (t.EntryOnly || opKind[t.Op] == decl.Change) {
				continue
			}
			schema := t.Schema
			if len(schema) == 0 {
				schema = emptySchema
			}
			l := listed{Name: t.Name, Description: t.Description, InputSchema: schema}
			if t.Confirm == decl.Asks {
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
