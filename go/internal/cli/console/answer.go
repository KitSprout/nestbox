package console

import (
	"encoding/json"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// want is what the request for the command's own operation asks of its answer:
// the public form, which the warden makes, whole for a text; nil for a command
// whose answer has none.
func (r *Run) want(op string) *api.Want {
	c := r.Cmd
	if op != c.Op || c.JSON == nil || !c.Shaped() || !r.JSON && c.TextOfReply {
		return nil
	}
	w := &api.Want{Verbose: true}
	if r.JSON {
		w.Verbose, w.Fields = r.Verbose, r.Fields
	}
	if c.List != nil {
		w.Limit = max(r.Cut(c.List), 0)
	}
	return w
}

// Answer prints a command's JSON. An answer the warden made is printed as it
// came; of a reply that this executable read itself, or that a warden of before
// gave, the answer is made here, in the same way. A form that is not laid out is
// printed as the reply is, but for what --fields leaves out, and so is an answer
// without one.
func (r *Run) Answer(c Command, data json.RawMessage) int {
	if c.JSON == nil || !c.Shaped() && !r.Pick.Named() {
		return r.PrintJSON(data)
	}
	v, err := r.public(c, data, r.Pick)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	return r.EmitJSON(v)
}

// ForText is what a command's text is laid out from: its public answer, whole,
// or the reply itself where it has none or the text is still made of that.
func (r *Run) ForText(c Command, data json.RawMessage) (json.RawMessage, error) {
	if !fromAnswer(c) {
		return data, nil
	}
	return r.public(c, data, decl.Pick{Verbose: true})
}

// fromAnswer says whether the command's text is laid out from its public answer.
func fromAnswer(c Command) bool { return c.JSON != nil && c.Shaped() && !c.TextOfReply }

// public is the public answer of data, which is one where the warden made it.
func (r *Run) public(c Command, data json.RawMessage, pick decl.Pick) (json.RawMessage, error) {
	if r.made {
		return data, nil
	}
	host := r.host
	if host == "" && r.Env.Host != nil {
		host = r.Env.Host()
	}
	limit := 0
	if c.List != nil {
		limit = max(r.Cut(c.List), 0)
	}
	return c.Public(data, host, pick, limit)
}
