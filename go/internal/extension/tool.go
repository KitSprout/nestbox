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

// OpCaller is the warden's operation that tells a tool process who its
// session is and whether the user lets it run an action: the warden alone
// knows which folder's service a session belongs to.
const OpCaller = "extension_run"

// CallerArgs name the action asked about.
type CallerArgs struct {
	Extension string `json:"extension" doc:"the installed extension's name"`
	Command   string `json:"command" doc:"the command's name"`
}

// CallerReply is the warden's answer.
type CallerReply struct {
	Allowed bool   `json:"allowed" doc:"whether the user lets this folder's sessions run the command"`
	Folder  string `json:"folder" doc:"the session's folder"`
	Session string `json:"session" doc:"the session's address, empty while it has none"`
	// Dir is where a session opened by hand is now; its tool process stays in the
	// folder the session was opened in.
	Dir string `json:"dir,omitempty" doc:"the folder a session opened by hand is in; empty for any other"`
}
