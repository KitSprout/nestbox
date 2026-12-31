// Package program is the inbox as an extension's program reaches it by the contract: it
// sends messages and brings in those of its targets, asks how its own stand, and works on
// those that are for it. Who asks is known by the extension's credential, and what it may
// do by what the user agreed to for it. Nothing of this host is told to it but what the
// user chose for it: a folder that is there and one that is not get the same answer.
//
// The package knows the inbox only through the Side the inbox gives it.
package program

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// Message is a message to write for the extension: an answer where ReplyTo is given.
type Message struct {
	Extension string
	Request   string // the request that writes it (requestOf)
	// Source is the extension, or the target of its own whose message it brings in, with
	// Person, more about who that is.
	Source form.Source
	Person *form.Person
	// Send is the request, To put right for an answer.
	envelope.Send
	// May says whether it may go there.
	May func(form.Target) bool
}

// Written is what a message or a hand-over is answered with.
type Written struct {
	ID, Delivery string
	Next         *extform.Next
	Duplicate    bool
}

// Refusal is why the inbox did not take something, by its own code.
type Refusal interface {
	error
	Why() string
}

// Side is what the inbox gives.
type Side interface {
	// Write passes a message through the write path; the error is a Refusal where that
	// refused it.
	Write(m Message) (Written, error)
	// Refused records a message that is not even tried, with the reason, a code.
	Refused(m Message, reason, says string)
	// Room is when the extension may write its next message at its rate; zero for now.
	Room(extension string) time.Time
	// Standing is a message that was written before, as Write would answer it now.
	Standing(tx *store.Tx, id string) (Written, error)
	// Shown gives a message as the lists show it now, with its next step.
	Shown(tx *store.Tx) (func(stored.Record) (stored.Record, *extform.Next), error)
	// Called says whether the open session called a tool of the extension.
	Called(extension, session string) bool
	// Ends saves a message that the extension took, or that is to be handed over to it anew.
	Ends(tx *store.Tx, r stored.Record, extension string) error
	Anew(tx *store.Tx, r stored.Record, extension string) error
	// HandOver gives a message to the target, which it is for from then on.
	HandOver(tx *store.Tx, r stored.Record, to parties.Resolved, by, request string) (Written, error)
	// Settled follows a message that was for an extension and that something was done with.
	Settled(was stored.Record)
}

// Service answers the requests.
type Service struct {
	c    core.Core
	side Side
}

// Start has the requests of the extensions about messages answered here.
func Start(c core.Core, side Side) {
	core.Extensions(c).MessagesBy(&Service{c, side})
}

// asker is the extension that asks, with what the user agreed to.
type asker struct {
	name string
	extform.Sending
}

func (a asker) address() string { return extform.Address(a.name) }

// Answer answers a request about messages.
func (s *Service) Answer(x *extform.Installed, e envelope.Envelope) (envelope.Answer, bool) {
	do := s.of(e)
	if do == nil {
		return envelope.Answer{}, false
	}
	a, refused := s.asker(x, e.Type)
	if refused != nil {
		if send, is := e.Body.(*envelope.Send); is {
			s.side.Refused(s.message(asker{name: x.Name}, "", *send), reasonNotAllowed, refused.Message)
		}
		return envelope.Answer{Error: refused}, true
	}
	of, err := do(a)
	if err == nil {
		return envelope.Answer{Of: of}, true
	}
	var why *envelope.Error
	if !errors.As(err, &why) {
		s.c.Log().WarnErr("inbox.request", logx.Code(err, "db_write"), "a request of an extension could not be carried out", "extension", x.Name, "type", e.Type)
		why = envelope.Refuse(envelope.Internal, "nestbox could not carry it out; its log says how")
	}
	return envelope.Answer{Error: why}, true
}

// Found writes a message that a run of the extension x at set times found, by the same way.
func (s *Service) Found(x *extform.Installed, e envelope.Envelope) (a envelope.Answer, next time.Time) {
	from, refused := s.asker(x, e.Type)
	if refused != nil { // it holds of the extension as it is now, and not of the message
		refused.Retry = true
		return envelope.Answer{Error: refused}, time.Time{}
	}
	if send, is := e.Body.(*envelope.Send); is {
		out, known, err := s.known(from, send.SourceMsgID)
		switch {
		case err != nil:
			s.c.Log().WarnErr("inbox.request", logx.Code(err, "db_read"), "whether a message was found before could not be read", "extension", x.Name)
			return envelope.Answer{Error: envelope.Refuse(envelope.Internal, "nestbox could not carry it out; its log says how")}, time.Time{}
		case known:
			return envelope.Answer{Of: sent(out)}, time.Time{}
		}
		if next = s.side.Room(x.Name); !next.IsZero() {
			return envelope.Answer{}, next
		}
	}
	a, _ = s.Answer(x, e)
	return a, time.Time{}
}

// known is the message that the extension gave the id of its own before.
func (s *Service) known(a asker, id string) (out Written, is bool, err error) {
	if id == "" {
		return out, false, nil
	}
	err = s.c.Tx(func(tx *store.Tx) error {
		out.ID, err = stored.ByOwnID(tx, a.name, id)
		return err
	})
	out.Duplicate = true
	return out, out.ID != "", err
}

// of is what answers the request; nil for one that is not about messages.
func (s *Service) of(e envelope.Envelope) func(a asker) (any, error) {
	request := requestOf(e)
	switch b := e.Body.(type) {
	case *envelope.Send:
		return func(a asker) (any, error) { return s.send(a, request, *b) }
	case *envelope.StatusOf:
		return func(a asker) (any, error) { return s.statusOf(a, b) }
	case *envelope.InboxList:
		return func(a asker) (any, error) { return s.list(a, b) }
	case *envelope.InboxMark:
		return func(a asker) (any, error) { return s.mark(a, request, b) }
	case *envelope.InboxReassign:
		return func(a asker) (any, error) { return s.reassign(a, request, b) }
	case *envelope.InboxReply:
		return func(a asker) (any, error) { return s.reply(a, request, b) }
	case *envelope.InboxOne:
		if e.Type == envelope.TypeInboxClaim.Name {
			return func(a asker) (any, error) { return s.claim(a, b) }
		}
		return func(a asker) (any, error) { return s.read(a, b) }
	}
	return nil
}

// requestOf names a request by its id and by all that it says: the same id with something
// else in it is another request, as of a program that counts anew at each start.
func requestOf(e envelope.Envelope) string {
	b, _ := json.Marshal(e.Body)
	sum := sha256.Sum256(append([]byte(e.Type+"\x00"), b...))
	return e.ID + " " + hex.EncodeToString(sum[:12])
}

func refuse(code, format string, with ...any) *envelope.Error {
	return envelope.Refuse(code, format, with...)
}

// asker is the extension x as it may ask about messages, or why it may not. What counts is
// what the user agreed to, also while its manifest cannot be read.
func (s *Service) asker(x *extform.Installed, request string) (asker, *envelope.Error) {
	no := func(format string, with ...any) (asker, *envelope.Error) {
		return asker{}, refuse(envelope.NotAllowed, format, with...)
	}
	a := asker{name: x.Name}
	var ok bool
	a.Sending, ok = core.Extensions(s.c).Sending(x.Name)
	number := a.Interface
	if x.Manifest != nil {
		number = x.Manifest.Interface
	}
	switch m := x.Manifest; {
	case x.Unread, x.Rests, m == nil && !ok:
		return no("%s cannot be used now: %s", x.Name, x.Problem)
	case number < 2 && (ok || m != nil):
		return no("the manifest of %s is written for interface %d, which has no request %s", x.Name, number, request)
	case m != nil && slices.Contains(m.Skipped, manifest.MessagesCapability.Name):
		return no("%s asks for %s", x.Name, manifest.SkippedText([]string{manifest.MessagesCapability.Name}))
	case !ok && m.Messages == nil:
		return no("the manifest of %s has no messages", x.Name)
	case !ok, a.Interface != number:
		return no("the folder of %s has another manifest than the user agreed to: 'nestbox extensions update %s' asks about it", x.Name, x.Name)
	}
	return a, nil
}

// Refused records a message with a credential that is nobody's.
func (s *Service) Refused(name string, e envelope.Envelope) {
	if b, is := e.Body.(*envelope.Send); is {
		s.side.Refused(s.message(asker{name: name}, "", *b), reasonSource, "")
	}
}

// Ways is how the extension's messages come in, by the lists.
func (s *Service) Ways(name string, folders []string) map[string]extform.DeliveryWay {
	return extapi.Ways(s.c, name, folders)
}

// The inbox's reasons for a refusal.
const (
	reasonSource           = "source"
	reasonNotAllowed       = "not_allowed"
	reasonTargetUnknown    = "target_unknown"
	reasonExtensionRemoved = "extension_removed"
)

var _ installed.Messages = (*Service)(nil)
