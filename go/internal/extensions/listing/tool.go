package listing

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// Tool is one command of an extension as a tool of a session.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	// Extension and Command are what the tool runs.
	Extension, Command string
}

// Tools are the extension's queries and actions as tools. A change is none:
// it is the user's own at a terminal.
func Tools(x *extform.Installed) []Tool {
	if x.Manifest == nil {
		return nil
	}
	var out []Tool
	for _, c := range x.Manifest.Commands {
		if c.Disabled != "" || c.Kind == manifest.Change {
			continue
		}
		about := manifest.Capital(c.Brief) + " (" + x.Name + ": " + x.Manifest.Brief + ")."
		if c.Help != "" {
			about += " " + c.Help
		}
		if units := c.Units(); units != "" {
			if !strings.ContainsAny(about[len(about)-1:], ".!?") {
				about += "."
			}
			about += units
		}
		out = append(out, Tool{Name: manifest.ToolPrefix + x.Name + "_" + strings.ReplaceAll(c.Name, " ", "_"), Description: about,
			Schema: c.Schema(), Extension: x.Name, Command: c.Name})
	}
	return out
}

// sendTool is the tool that sends a message, whose description names the
// extensions that take messages.
const sendTool = "inbox_send"

// ToolsAt are the tools a session in folder ("" for one outside the listed
// folders) is offered at p: those declared, and of the extensions of list every
// query and the actions the user lets the folder run. What a program needs of the
// host is not looked at: a tool whose extension cannot run says why when it is
// called.
func ToolsAt(decls []*decl.Decl, list []*extform.Installed, folder string, p decl.Place) []decl.ListedTool {
	out := decl.ToolsAt(decls, p)
	for i := range out {
		if out[i].Name == sendTool {
			out[i].Description += receivers(list, folder)
		}
	}
	for _, x := range list {
		for _, t := range Tools(x) {
			if c, ok := x.Manifest.Command(t.Command); ok && (c.Kind == manifest.Query || x.Record.Allowed[c.Name].In(folder)) {
				out = append(out, decl.ListedTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
			}
		}
	}
	return out
}

// receivers is what the send tool's description says of the extensions that
// take messages from the folder; "" when none does.
func receivers(list []*extform.Installed, folder string) string {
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
			out = append(out, fmt.Sprintf("%s (%s)", extform.Address(x.Name), x.Manifest.Brief))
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
