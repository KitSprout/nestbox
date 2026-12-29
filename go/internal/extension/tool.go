package extension

import (
	"encoding/json"
	"strings"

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
func (x *Installed) Tools() []Tool {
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
