package extension

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

// OpToolsList is the operation that gives a tool process its list of tools, and
// holds the answer back while the list is the one it has.
const OpToolsList = "tools_list"

// ToolsListArgs are its arguments.
type ToolsListArgs struct {
	Mark string `json:"mark,omitempty" doc:"the mark of the list the tool process has; the answer comes once the list is another"`
}

// ToolsListReply is its answer.
type ToolsListReply struct {
	Mark  string            `json:"mark" doc:"the mark of this list"`
	Tools []decl.ListedTool `json:"tools" doc:"the tools as Claude Code is given them"`
}

// sendTool is the tool that sends a message, whose description names the
// extensions that take messages.
const sendTool = "inbox_send"

// ToolsAt are the tools a session in folder ("" for one outside the listed
// folders) is offered at p: those declared, and of the extensions of list every
// query and the actions the user lets the folder run. What a program needs of the
// host is not looked at: a tool whose extension cannot run says why when it is
// called.
func ToolsAt(decls []*decl.Decl, list []*Installed, folder string, p decl.Place) []decl.ListedTool {
	out := decl.ToolsAt(decls, p)
	for i := range out {
		if out[i].Name == sendTool {
			out[i].Description += receivers(list, folder)
		}
	}
	for _, x := range list {
		for _, t := range x.Tools() {
			if c, ok := x.Manifest.Command(t.Command); ok && (c.Kind == manifest.Query || x.Record.Allowed[c.Name].In(folder)) {
				out = append(out, decl.ListedTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
			}
		}
	}
	return out
}

// receivers is what the send tool's description says of the extensions that
// take messages from the folder; "" when none does.
func receivers(list []*Installed, folder string) string {
	var out, people []string
	others := map[string][]string{} // the extensions of every other scheme, by the form of its addresses
	for _, x := range list {
		if x.Manifest == nil {
			continue
		}
		sending := x.Record.Sending()
		switch {
		case sending.Inbox != nil: // an inbox extension is written to as person:<name>
			for _, s := range x.Manifest.Inbox.AllSchemes() {
				if s.Scheme == manifest.KindPerson {
					people = append(people, x.Name)
				} else {
					form := s.Scheme + ":<name>"
					if s.Folders {
						form += " or " + form + "/<folder>"
					}
					others[form] = append(others[form], x.Name)
				}
			}
		case manifest.Takes(sending.Subscribe, manifest.TakesMessage) && sending.From.In(folder):
			out = append(out, fmt.Sprintf("%s (%s)", Address(x.Name), x.Manifest.Brief))
		}
	}
	said := ""
	if len(out) > 0 {
		said = " Extensions that take messages, as to: " + strings.Join(out, "; ") + "."
	}
	if len(people) > 0 {
		said += " People elsewhere, through the inbox extension " + strings.Join(people, " or ") + ", as to: person:<name>, " +
			"or person:<name>/<folder> for one of their folders; inbox_targets lists them."
	}
	for _, form := range slices.Sorted(maps.Keys(others)) {
		said += " Through the inbox extension " + strings.Join(others[form], " or ") + ", as to: " + form + "; inbox_targets lists them."
	}
	return said
}
