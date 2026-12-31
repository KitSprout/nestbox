// Package requests answers what an extension's program asks of nestbox: one envelope of
// the contract each, whatever carries it. Who asks is known by the extension's
// credential, never by what the program says of itself.
package requests

import (
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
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
	One(name string, then func(x *extform.Installed))
	// Targets are the targets that the extensions registered, by the extension.
	Targets(tx *store.Tx) (map[string][]extform.Target, error)
	// SetTargets puts those of a scheme in place of the ones that it registered before.
	SetTargets(tx *store.Tx, name, scheme string, targets []extform.Target) error
	// Progressed keeps how far a message has come that the extension carries; handed is
	// false for one that was not handed to it.
	Progressed(tx *store.Tx, name, id, state, note string) (handed bool, err error)
	// Acknowledged gives what the extension says of the id to who handed it over; false
	// where nothing of the id waits for its word. The error says that it could not be kept.
	Acknowledged(name, id string, said ack.Said) (known bool, err error)
	// Polled gives done the items that the extension asks for.
	Polled(name string, asks installed.Poll, done func([]envelope.Envelope, error))
	// Delivers is what was chosen for the extension, with how its messages come in.
	Delivers(x *extform.Installed) *extform.Choices
	// Messages answers the requests about messages; nil without an inbox.
	Messages() installed.Messages
}

// Declare declares the operation and its commands.
func Declare(d *decl.Decl) {
	d.Op(decl.Op{Name: extform.OpRequest, Kind: decl.Query, Args: extform.RequestArgs{}, Reply: extform.RequestReply{},
		Doc: "Answer one request of an installed extension, proven by its credential: an envelope of the contract, which is answered by one, a refusal too."})
	declareCommands(d)
}

// Service answers the requests.
type Service struct {
	c core.Core
	x Extensions
}

// Start answers the requests that come by the socket.
func Start(c core.Core, x Extensions) *Service {
	s := &Service{c, x}
	c.Handle(extform.OpRequest, s.asked)
	return s
}

// Channel answers the requests that the program of the extension name wrote on its
// channel, in their order; nestbox knows whose they are, having started it.
func (s *Service) Channel(name string, asked []envelope.Envelope, done func([]envelope.Answer)) {
	s.x.One(name, func(x *extform.Installed) {
		out := make([]envelope.Answer, len(asked))
		for i, e := range asked {
			out[i] = s.answerTo(name, x, e)
		}
		done(out)
	})
}

// asked takes a request that comes by the socket.
func (s *Service) asked(call *core.Call) {
	var a extform.RequestArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	e, refused := envelope.Decode(a.Request)
	if of, ok := e.Body.(*envelope.Poll); ok && of.Wait != nil {
		call.Hold()
	}
	s.answer(a, call.Caller.PID, e, refused, func(out envelope.Answer) {
		if out.Error != nil {
			call.Log().Info("extensions.request", "a request of an extension was refused", "extension", a.Extension, "type", e.Type, "code", out.Error.Code)
		}
		line, err := envelope.Encode(envelope.Envelope{Type: envelope.TypeAnswer.Name, ID: e.ID, Body: &out})
		if err != nil {
			call.FailErr(logx.Code(err, "answer_form"))
			return
		}
		call.Reply(extform.RequestReply{Answer: line})
	})
}

// answer answers a request of the process pid, or a line that was refused as none.
func (s *Service) answer(a extform.RequestArgs, pid int, e envelope.Envelope, refused *envelope.Error, answer func(envelope.Answer)) {
	refuse := func(code, format string, with ...any) {
		answer(envelope.Answer{Error: envelope.Refuse(code, format, with...)})
	}
	switch {
	case manifest.CheckName(a.Extension) != nil || !s.x.Known(a.Extension, a.Credential):
		if m := s.x.Messages(); m != nil && refused == nil && manifest.CheckName(a.Extension) == nil {
			m.Refused(a.Extension, e)
		}
		refuse(envelope.NotAllowed, "no installed extension %q has this credential", a.Extension)
		return
	case refused != nil:
		answer(envelope.Answer{Error: refused})
		return
	}
	gone := goneOf(pid)
	s.x.One(a.Extension, func(x *extform.Installed) {
		if of, ok := e.Body.(*envelope.Poll); ok && asksItself(x) {
			s.poll(x.Name, of, a.Began, gone, answer)
			return
		}
		answer(s.answerTo(a.Extension, x, e))
	})
}

// answerTo answers a request of the extension name, x being what it is now.
func (s *Service) answerTo(name string, x *extform.Installed, e envelope.Envelope) envelope.Answer {
	refuse := func(code, format string, with ...any) envelope.Answer {
		return envelope.Answer{Error: envelope.Refuse(code, format, with...)}
	}
	if m := s.x.Messages(); x != nil && m != nil {
		if a, is := m.Answer(x, e); is {
			return a
		}
	}
	switch {
	case x == nil:
		return refuse(envelope.NotAllowed, "no extension %q is installed", name)
	case x.Asks != nil: // it rests, but what it is and what was chosen for it is known
		y := *x
		y.Manifest, x = x.Asks, &y
	case x.Rests, x.Manifest == nil:
		return refuse(envelope.NotAllowed, "%s cannot be used now: %s", x.Name, x.Problem)
	}
	if x.Manifest.Interface < 2 {
		return refuse(envelope.NotAllowed, "the manifest of %s is written for interface %d, which has no request %s", x.Name, x.Manifest.Interface, e.Type)
	}
	switch body := e.Body.(type) {
	case *envelope.Ack:
		switch known, err := s.x.Acknowledged(x.Name, e.ID, ack.SaidOf(body)); {
		case err != nil:
			return refuse(envelope.Internal, "what became of %s could not be kept", e.ID)
		case !known:
			return refuse(envelope.NotFound, "nothing that %s was handed with the id %s waits for its word", x.Name, e.ID)
		}
		return envelope.Answer{}
	case *envelope.Targets:
		return s.targets(x, body)
	case *envelope.Progress:
		return s.progress(x, body)
	case *envelope.Poll:
		return noPoll(x)
	case *envelope.None:
		if e.Type == envelope.TypeConfig.Name {
			return s.config(x)
		}
	}
	if of := envelope.TypeNamed(e.Type); !of.Request() {
		return refuse(envelope.BadArguments, "an envelope of the type %s is no request", e.Type)
	}
	return refuse(envelope.UnknownOperation, "this version of nestbox does not answer %s", e.Type)
}

func (s *Service) config(x *extform.Installed) envelope.Answer {
	var targets map[string][]extform.Target
	err := s.c.Tx(func(tx *store.Tx) (err error) { targets, err = s.x.Targets(tx); return })
	var out *envelope.Config
	if err == nil {
		out, err = ConfigOf(x.Name, x.Manifest, s.x.Delivers(x), targets[x.Name])
	}
	if err != nil {
		s.c.Log().WarnErr("extensions.config", logx.Code(err, "db_read"), "what the user chose for an extension could not be given to it", "extension", x.Name)
		return envelope.Answer{Error: envelope.Refuse(envelope.Internal, "what the user chose for %s could not be read", x.Name)}
	}
	return envelope.Answer{Of: out}
}
