// Package requests answers what an extension's program asks of nestbox: one envelope of
// the contract each, whatever carries it. Who asks is known by the extension's
// credential, never by what the program says of itself.
package requests

import (
	"strings"
	"unicode"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// Extensions is what the module extensions gives.
type Extensions interface {
	// Known says whether the credential is that of the extension name.
	Known(name, credential string) bool
	// One reads the extension name anew and calls then in the loop; nil where none is
	// installed any more.
	One(name string, then func(x *extension.Installed))
	// Targets are the targets that the extensions registered, by the extension.
	Targets(tx *store.Tx) (map[string][]extension.Target, error)
	// SetTargets puts those of a scheme in place of the ones that it registered before.
	SetTargets(tx *store.Tx, name, scheme string, targets []extension.Target) error
	// Progressed keeps how far a message has come that the extension carries; handed is
	// false for one that was not handed to it.
	Progressed(tx *store.Tx, name, id, state, note string) (handed bool, err error)
	// Acknowledged gives what the extension says of the id to who handed it over; false
	// where nothing of the id waits for its word.
	Acknowledged(name, id string, said ack.Said) bool
}

// Declare declares the operation and its commands.
func Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: extension.OpRequest, Kind: decl.Query, Args: extension.RequestArgs{}, Reply: extension.RequestReply{},
		Doc: "Answer one request of an installed extension, proven by its credential: an envelope of the contract, which is answered by one, a refusal too."})
	declareCommands(d)
}

type service struct {
	c core.Core
	x Extensions
}

// Start answers the requests.
func Start(c core.Core, x Extensions) {
	s := &service{c, x}
	c.Handle(extension.OpRequest, s.asked)
}

// asked takes a request that comes by the socket.
func (s *service) asked(call *core.Call) {
	var a extension.RequestArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	e, refused := envelope.Decode(a.Request)
	s.answer(a, e, refused, func(out envelope.Answer) {
		if out.Error != nil {
			call.Log().Info("extensions.request", "a request of an extension was refused", "extension", a.Extension, "type", e.Type, "code", out.Error.Code)
		}
		line, err := envelope.Encode(envelope.Envelope{Type: envelope.TypeAnswer.Name, ID: e.ID, Body: &out})
		if err != nil {
			call.FailErr(logx.Code(err, "answer_form"))
			return
		}
		call.Reply(extension.RequestReply{Answer: line})
	})
}

// answer answers a request, or a line that was refused as none.
func (s *service) answer(a extension.RequestArgs, e envelope.Envelope, refused *envelope.Error, answer func(envelope.Answer)) {
	refuse := func(code, format string, with ...any) {
		answer(envelope.Answer{Error: envelope.Refuse(code, format, with...)})
	}
	switch {
	case manifest.CheckName(a.Extension) != nil || !s.x.Known(a.Extension, a.Credential):
		refuse(envelope.NotAllowed, "no installed extension %q has this credential", a.Extension)
		return
	case refused != nil:
		answer(envelope.Answer{Error: refused})
		return
	}
	s.x.One(a.Extension, func(x *extension.Installed) {
		switch {
		case x == nil:
			refuse(envelope.NotAllowed, "no extension %q is installed", a.Extension)
			return
		case x.Asks != nil: // it rests, but what it is and what was chosen for it is known
			y := *x
			y.Manifest, x = x.Asks, &y
		case x.Rests, x.Manifest == nil:
			refuse(envelope.NotAllowed, "%s cannot be used now: %s", x.Name, x.Problem)
			return
		}
		if x.Manifest.Interface < 2 {
			refuse(envelope.NotAllowed, "the manifest of %s is written for interface %d, which has no request %s", x.Name, x.Manifest.Interface, e.Type)
			return
		}
		switch body := e.Body.(type) {
		case *envelope.Ack:
			if !s.x.Acknowledged(x.Name, e.ID, saidOf(body)) {
				refuse(envelope.NotFound, "nothing that %s was handed with the id %s waits for its word", x.Name, e.ID)
				return
			}
			answer(envelope.Answer{})
			return
		case *envelope.Targets:
			s.targets(x, body, answer)
			return
		case *envelope.Progress:
			s.progress(x, body, answer)
			return
		case *envelope.None:
			if e.Type == envelope.TypeConfig.Name {
				s.config(x, answer)
				return
			}
		}
		if of := envelope.TypeNamed(e.Type); !of.Request() {
			refuse(envelope.BadArguments, "an envelope of the type %s is no request", e.Type)
			return
		}
		refuse(envelope.UnknownOperation, "this version of nestbox does not answer %s", e.Type)
	})
}

// saidOf is what an acknowledgement says, with words of nestbox's own where it gives no
// reason for something that was not taken.
func saidOf(a *envelope.Ack) ack.Said {
	said := ack.Said{Outcome: a.Outcome, Reason: oneLine(a.Reason)}
	if said.Reason == "" {
		said.Reason = map[string]string{envelope.OutcomeLater: "it asked to be tried again", envelope.OutcomeFailed: "it failed and gave no reason"}[a.Outcome]
	}
	return said
}

// oneLine is the first line of a text from outside, cut.
func oneLine(text string) string { return ack.Reason(plain(text)) }

// plain is a text from outside without what a terminal would act on.
func plain(text string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c == '\r', c == '\n':
			return '\n'
		case unicode.IsControl(c):
			return ' '
		}
		return c
	}, text)
}

func (s *service) config(x *extension.Installed, answer func(envelope.Answer)) {
	var targets map[string][]extension.Target
	err := s.c.Tx(func(tx *store.Tx) (err error) { targets, err = s.x.Targets(tx); return })
	var out *envelope.Config
	if err == nil {
		out, err = ConfigOf(x.Name, x.Manifest, x.Choices(), targets[x.Name])
	}
	if err != nil {
		s.c.Log().WarnErr("extensions.config", logx.Code(err, "db_read"), "what the user chose for an extension could not be given to it", "extension", x.Name)
		answer(envelope.Answer{Error: envelope.Refuse(envelope.Internal, "what the user chose for %s could not be read", x.Name)})
		return
	}
	answer(envelope.Answer{Of: out})
}
