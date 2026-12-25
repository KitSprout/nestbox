package console

import (
	"encoding/json"

	"nestbox/internal/api"
)

// Answer prints a reply as the JSON of the command: the fields of its form
// under their names, all of the level asked for or those --fields names. A
// form the command line does not lay out is printed as the reply is but for
// what --fields leaves out, and so is an answer without one.
func (r *Run) Answer(c Command, data json.RawMessage) int {
	if c.JSON == nil || !c.Shaped() && !r.Pick.Named() {
		return r.PrintJSON(data)
	}
	host := r.host
	if host == "" && r.Env.Host != nil {
		host = r.Env.Host()
	}
	v, err := c.Lay(data, host, r.Pick)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	return r.EmitJSON(v)
}
