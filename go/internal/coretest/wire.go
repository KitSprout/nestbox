package coretest

import (
	"encoding/json"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/answer"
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
	return answer.Public(w.forms, req, resp), nil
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

// AnswerOf is the public answer of the declared command, with all its fields,
// made of a module's reply: what the command's text is laid out from.
func AnswerOf(t testing.TB, d *decl.Decl, command, reply string) json.RawMessage {
	t.Helper()
	c, ok := decl.CommandNamed([]*decl.Decl{d}, command)
	if !ok {
		t.Fatalf("no command %q", command)
	}
	b, err := c.Public(json.RawMessage(reply), "box", decl.Pick{Verbose: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// CoreAnswerOf is AnswerOf for a command the core itself declares.
func CoreAnswerOf(t testing.TB, command, reply string) json.RawMessage {
	t.Helper()
	for _, d := range core.Decls() {
		if _, ok := decl.CommandNamed([]*decl.Decl{d}, command); ok {
			return AnswerOf(t, d, command, reply)
		}
	}
	t.Fatalf("the core has no command %q", command)
	return nil
}
