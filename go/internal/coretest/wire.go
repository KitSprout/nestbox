package coretest

import (
	"encoding/json"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// Caller answers a request with a reply as a module writes it.
type Caller interface {
	Call(api.Request) (api.Response, error)
}

type wire struct {
	forms map[string]decl.Command
	to    Caller
}

// Wire stands for the warden's socket in front of a stand-in: an answer gets the
// public form that its request asks for, as it does where the warden writes it.
func Wire(decls []*decl.Decl, to Caller) Caller { return wire{decl.PublicForms(decls), to} }

func (w wire) Call(req api.Request) (api.Response, error) {
	resp, err := w.to.Call(req)
	if err != nil {
		return resp, err
	}
	return core.PublicAnswer(w.forms, req, resp), nil
}

// Public asks an operation from a terminal for its public answer, as nestbox
// <command> --json gets it, with the fields of --verbose too when verbose.
func (h *Harness) Public(op string, args any, verbose bool) json.RawMessage {
	h.T.Helper()
	req, err := api.NewRequest(op, "", args)
	if err != nil {
		h.T.Fatal(err)
	}
	req.Want = &api.Want{Verbose: verbose}
	r := h.W.Public(req, h.Call(Terminal(), true, op, args))
	if !r.OK {
		h.T.Fatalf("%s: %+v", op, r.Error)
	}
	return r.Data
}
