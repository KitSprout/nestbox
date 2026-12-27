package console

import (
	"encoding/json"

	"nestbox/internal/api"
)

// want is what the request for the command's own operation asks of its answer:
// with --json the public form, which the warden makes; nil for a text, and for
// a command whose answer has none.
func (r *Run) want(op string) *api.Want {
	c := r.Cmd
	if !r.JSON || op != c.Op || !made(c) {
		return nil
	}
	w := &api.Want{Verbose: r.Verbose, Fields: r.Fields}
	if c.List != nil {
		w.Limit = max(r.Cut(c.List), 0)
	}
	return w
}

// made says whether the warden makes the command's public answer.
func made(c Command) bool { return c.Op != "" && c.JSON != nil && c.Shaped() }

// Answer prints a command's JSON. An answer the warden made is printed as it
// came; of a reply that this executable read itself the answer is made here, in
// the same way. A form that is not laid out is printed as the reply is, but for
// what --fields leaves out, and so is an answer without one.
func (r *Run) Answer(c Command, data json.RawMessage) int {
	switch {
	case made(c):
		return r.EmitJSON(data)
	case c.JSON == nil || !c.Shaped() && !r.Pick.Named():
		return r.PrintJSON(data)
	}
	host := r.host
	if host == "" && r.Env.Host != nil {
		host = r.Env.Host()
	}
	limit := 0
	if c.List != nil {
		limit = max(r.Cut(c.List), 0)
	}
	v, err := c.Public(data, host, r.Pick, limit)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	return r.EmitJSON(v)
}
