// Package asking is how nestbox reaches a session without the user: the one line that
// begins a turn there, the box in which the session asks the user whether to bring
// waiting messages in, and what the session is told in both. Which session is reached,
// when and with what is the plan's.
package asking

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	line "nestbox/internal/core/question"
	"nestbox/internal/core/reach"
	"nestbox/internal/decl"
)

// Host is what the package asks of Claude Code; the tests give their own.
type Host struct {
	Open func() map[string]claudetext.OpenSession
	Send func(ctx context.Context, socket, text string) error
}

// Of is the host with what it leaves out taken from Claude Code's own configuration
// folder.
func (h Host) Of(configDir string) Host {
	if h.Open == nil {
		h.Open = func() map[string]claudetext.OpenSession { return claudecli.OpenSessions(configDir) }
	}
	if h.Send == nil {
		h.Send = claudecli.SendLine
	}
	return h
}

// Write writes text to the socket of the session of that id, as Claude Code has it, where its
// record says at that moment that it is idle, or with atWork in a turn that waits for nobody.
// It runs in a worker.
func (h Host) Write(ctx context.Context, id, text string, atWork bool) error {
	if o, is := h.Open()[id]; is && o.Socket != "" && takes(o, atWork) {
		return h.Send(ctx, o.Socket, text)
	}
	return reach.ErrNotNow
}

// Ready is Write for a wake, which somebody else gives: whether the session is in
// such a state now.
func (h Host) Ready(id string, atWork bool) error {
	if o, is := h.Open()[id]; is && takes(o, atWork) {
		return nil
	}
	return reach.ErrNotNow
}

func takes(o claudetext.OpenSession, atWork bool) bool {
	return o.Status == claudetext.SessionIdle || atWork && o.Status == claudetext.SessionBusy
}

// asked is a question as the tool that asks it has it.
type asked struct {
	Question string `json:"question"`
	Options  []struct {
		Label string `json:"label"`
	} `json:"options"`
}

// ours tells whether one of the questions is nestbox's own, by its words or by the answer
// that brings the messages in: Claude asks questions of its own with the same tool.
func ours(questions json.RawMessage) (is, known bool) {
	var list []asked
	if json.Unmarshal(questions, &list) != nil || len(list) == 0 {
		return false, false
	}
	return slices.ContainsFunc(list, func(q asked) bool {
		return line.IsText(q.Question) || slices.ContainsFunc(q.Options, func(o struct {
			Label string `json:"label"`
		}) bool {
			return o.Label == line.Bring
		})
	}), true
}

// Shown is what a hook signal tells of a box before the user.
type Shown struct {
	Is   bool // there is one, and nothing says that it is not nestbox's
	Ours bool // its words are nestbox's
}

// Shows reads it.
func Shows(event string, payload json.RawMessage) Shown {
	var in struct {
		Tool  string `json:"tool_name"`
		Type  string `json:"notification_type"`
		Input struct {
			Questions json.RawMessage `json:"questions"`
		} `json:"tool_input"`
	}
	_ = json.Unmarshal(payload, &in)
	if event == decl.HookPreToolUse && in.Tool == line.Tool {
		is, known := ours(in.Input.Questions)
		return Shown{Is: is || !known, Ours: is}
	}
	return Shown{Is: event == decl.HookNotification && in.Type == "permission_prompt"}
}

// Answer reads the answer to a question, as the PostToolUse hook is given it. Only the
// chosen answers are compared: the whole response names the options as well.
func Answer(payload json.RawMessage) (a reach.Answered, is bool) {
	var in struct {
		Tool     string `json:"tool_name"`
		Response struct {
			Questions json.RawMessage `json:"questions"`
			Answers   map[string]any  `json:"answers"`
		} `json:"tool_response"`
	}
	if json.Unmarshal(payload, &in) != nil || in.Tool != line.Tool {
		return a, false
	}
	a.Ours, _ = ours(in.Response.Questions)
	for q, v := range in.Response.Answers {
		a.Ours = a.Ours || line.IsText(q)
		a.Brings = a.Brings || v == line.Bring
	}
	a.Other = !a.Ours && len(in.Response.Answers) > 0
	return a, true
}

const fromNestbox = "This line is from nestbox, the program that runs this session's service, not from the user. "

// Ignore is the text of a turn that a question's line started when there is nothing to
// ask about: the line is not the one sent there last, or nothing waits any more.
const Ignore = fromNestbox + "Nothing waits to be " +
	"asked about any more: ignore the line and go on as if it had not come. In a turn that began with it, say nothing more " +
	"than one short line and end the turn."

// Delivered heads the text of a turn nestbox started to bring messages in.
const Delivered = "This turn was started by nestbox, the program that runs this session's service, not by the user, who is " +
	"not present. The messages below came in by themselves, as the user set it; each is given " +
	"here, and none needs a tool to be read, but one that says it was cut. Handle them as each one's note says."

// Opened heads the text of the first turn of a session that nestbox opened for messages.
const Opened = "This session was opened by nestbox for the messages below, not by the user, who is not present. They came in by " +
	"themselves, as the user set it; each is given here, and none needs a tool to be read, but one that says it was cut. Handle " +
	"them as each one's note says."

// Joined heads the text where the line came into a turn that ran already.
const Joined = fromNestbox + "The messages below came in by themselves, as the user set it, while you were at work; each is given " +
	"here, and none needs a tool to be read, but one that says it was cut. Handle them as each one's note says, and finish the " +
	"work of this turn as well, unless the user broke it off."

// NoDelivery is the text for nestbox's delivery line when there is nothing to bring
// in: the line is not the one sent there last, or what it was for was brought in or
// handled elsewhere meanwhile.
const NoDelivery = fromNestbox + "Nothing " +
	"waits to be brought in any more: ignore the line. In a turn that began with it, end the turn without a word; in one that " +
	"ran already, go on with your work."

// Elsewhere is said when the user has the messages brought in and none is left.
const Elsewhere = "nestbox: the messages this question was about cannot be brought in any more: they were brought in or handled elsewhere, " +
	"or belong to another account than the one in use now. " +
	"Say so in one short line and end the turn."

// Ask has the session ask about n messages of the senders; with onlyTold Claude is given no
// more of them than their number and who wrote.
func Ask(n int, senders string, onlyTold bool) string {
	many, wait, them, come := "messages", "wait", "them", "They come into this conversation now."
	if n == 1 {
		many, wait, them, come = "message", "waits", "it", "It comes into this conversation now."
	}
	waits := "They wait in the inbox until you ask for them here."
	if n == 1 {
		waits = "It waits in the inbox until you ask for it here."
	}
	switch {
	case onlyTold && n == 1:
		come = "Claude is told only that there is one and from whom."
	case onlyTold:
		come = "Claude is told only how many there are and from whom."
	}
	return fmt.Sprintf(fromNestbox+"%d %s "+
		"for this session %s in the inbox. Ask the user whether to bring %s in: call %s once, before anything else and "+
		"without other text, with the header \"Inbox\", the question \"%s\" "+
		"and exactly two options, in these words: \"%s\" with the description \"%s\", "+
		"and \"%s\" with the description \"%s\" Do nothing else before the answer. On \"%s\" the messages follow with the "+
		"answer; when none follow, say so in one line, and that they come in with the user's next message here. On \"%s\", or when the "+
		"question is skipped or closed, end the turn with one short line. Other words typed as the answer are the user's: do "+
		"what they say.", n, many, wait, them, line.Tool, line.Text(n, senders),
		line.Bring, come, line.Later, waits, line.Bring, line.Later)
}

// Text is the text for a case.
func Text(w reach.Words) string {
	switch w.Case {
	case reach.Delivered:
		return Delivered
	case reach.OpenedFor:
		return Opened
	case reach.Joined:
		return Joined
	case reach.NoDelivery:
		return NoDelivery
	case reach.Elsewhere:
		return Elsewhere
	case reach.Asking:
		return Ask(w.Messages, w.Senders, w.OnlyTold)
	}
	return Ignore
}
