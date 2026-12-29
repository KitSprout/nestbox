// Package answer gives an answer of the warden the public form that a command asks for.
package answer

import (
	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// Public is the answer r to req as the warden writes it to the socket;
// forms are decl.PublicForms of the program.
func Public(forms map[string]decl.Command, req api.Request, r api.Response) api.Response {
	c, ok := forms[req.Op]
	if req.Want == nil || !ok || !r.OK || r.WaitingFor != "" {
		return r
	}
	pick, err := c.Pick(req.Want.Fields, req.Want.Verbose)
	if err != nil {
		return Refused(r.Host, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: err.Error()})
	}
	r.Public = true
	if r.Data, err = c.Public(r.Data, r.Host, pick, req.Want.Limit); err != nil {
		return Refused(r.Host, &api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The answer could not be written in its form: " + err.Error() + "."})
	}
	return r
}

// Refused is the answer with an error e of this host.
func Refused(host string, e *api.Error) api.Response {
	r := api.Fail(e)
	r.Host = host
	return r
}
