package inbox

import (
	"cmp"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/manifest"
)

// The message format and its layout are the form package's.
type (
	Source    = form.Source
	Target    = form.Target
	Message   = form.Message
	Person    = form.Person
	Remote    = form.Remote
	Step      = form.Step
	Status    = form.Status
	Row       = form.Row
	ReplyRef  = form.ReplyRef
	Ended     = form.Ended
	ListReply = form.ListReply
)

// The kinds of history steps.
const (
	stepWritten    = form.StepWritten
	stepDispatched = form.StepDispatched
	stepState      = form.StepState
	stepReassigned = form.StepReassigned
	stepDelivered  = form.StepDelivered
	stepNotice     = form.StepNotice
	stepRemoved    = form.StepRemoved
)

// handling is how a session of folder takes a message: an extension's as
// the user chose for it, with the words written for it, but its reply as
// data, since the words are for what the extension brings up, and would set
// off again what the reply is the result of; nestbox's own as data; another
// session's as a peer request unless the receiver's peer_messages says data.
func (m *Module) handling(msg Message, folder string) (how, task string) {
	switch msg.Source.Type {
	case SourceSession, SourceFolder:
		if messaging.DataFor(m.c.Settings(), folder) {
			return extform.HandlingData, ""
		}
		return "", ""
	case SourceExtension, SourcePerson:
		if msg.Kind == KindReply || msg.Handling == extform.HandlingData {
			return extform.HandlingData, ""
		}
		name := msg.Source.ID
		if msg.Source.Type == SourcePerson {
			name = msg.Via // a person's message is handled as its extension's
		}
		s, _ := core.Extensions(m.c).Sending(name)
		if s.Handling == extform.HandlingTask && strings.TrimSpace(s.Task) == "" {
			return extform.HandlingData, ""
		}
		if s.Handling != "" {
			return s.Handling, s.Task
		}
	}
	return extform.HandlingData, ""
}

// takesAnswer says whether a reply to the message reaches anybody: none does nestbox, nor an
// extension that takes no replies, for itself or for the people it speaks for.
func (m *Module) takesAnswer(msg Message) bool {
	name := msg.Source.ID
	switch msg.Source.Type {
	case SourceNestbox:
		return false
	case SourcePerson:
		name = msg.Via
	case SourceExtension:
	default:
		return true
	}
	s, _ := core.Extensions(m.c).Sending(name)
	return manifest.Takes(s.Subscribe, manifest.TakesReply)
}

// present is how a message is brought into a session of folder in
// full: nestbox's header, with the title of the sending session, and note,
// then the body, cut to max characters. answered is the message a reply
// answers, when the inbox still holds it.
func (m *Module) present(msg Message, title, folder string, answered *Message, max int) string {
	how, task := m.handling(msg, folder)
	if msg.Source.Type == SourcePerson {
		title = personTitle(msg)
	}
	h := messaging.Header{ID: msg.ID, From: core.Address(m.c, form.FromText(msg)), Title: title, Handling: how, Task: task,
		Extension: msg.Source.Type == SourceExtension || msg.Source.Type == SourcePerson, Reply: msg.Kind == KindReply, ReplyTo: msg.ReplyTo, Named: msg.Title, NoAnswer: !m.takesAnswer(msg)}
	if msg.Source.Type == SourceExtension {
		h.From = "extension " + msg.Source.ID
	}
	if answered != nil {
		h.ReplyText = cmp.Or(form.OneLine(answered.Title), form.FirstWords(answered.Body, firstWordsMax))
	}
	return messaging.Present(h, msg.Body, max)
}
