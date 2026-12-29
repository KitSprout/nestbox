// Package asking is how nestbox reaches a session without the user: the one line that
// begins a turn there, the box in which the session asks the user whether to bring
// waiting messages in, and what the session is told in both. Which session is reached,
// when and with what is the plan's.
package asking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	line "nestbox/internal/core/question"
	"nestbox/internal/decl"
)

const (
	// Retry is how soon what waits for a session is looked at again.
	//
	//nestbox:fixed question_retry
	Retry = time.Minute
	// DeliveryAckWait is how long what nestbox brings to a session waits for
	// the hook that reports it: a text without it may have been received, and a
	// line without its hook was not taken.
	//
	//nestbox:fixed delivery_ack_wait
	DeliveryAckWait = 30 * time.Second
	// LostRetry is how long after a question that was lost it is asked again, at the
	// soonest.
	//
	//nestbox:fixed line_retry
	LostRetry = time.Hour
	// PassOver is how long a session that did not take a line, or showed no box, is
	// passed over.
	//
	//nestbox:fixed inbox_pass_over
	PassOver = 24 * time.Hour
)

// Host is what the package asks of Claude Code; the tests give their own.
type Host struct {
	Open func() map[string]claudetext.OpenSession
	Send func(ctx context.Context, socket, text string) error
	// Quick, when set, stands for Retry and LostRetry: the test build's
	// scenarios cannot wait an hour.
	Quick time.Duration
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

// Waits are how long to wait before looking again, and before a lost question is asked
// again.
func (h Host) Waits() (retry, lost time.Duration) {
	if h.Quick > 0 {
		return h.Quick, h.Quick
	}
	return Retry, LostRetry
}

var errNotIdle = errors.New("the session is no longer in a state in which it takes the line")

// Write writes a line to the session at the socket while it is still idle, or, with
// atWork, in a turn that waits for nobody. It runs in a worker.
func (h Host) Write(ctx context.Context, socket, text string, atWork bool) error {
	for _, o := range h.Open() {
		if o.Socket == socket && (o.Status == claudetext.SessionIdle || atWork && o.Status == claudetext.SessionBusy) {
			return h.Send(ctx, socket, text)
		}
	}
	return errNotIdle
}

// ID is the id of the line that was written at t.
func ID(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 36) }

// Shows says whether a hook signal tells of a box before the user.
func Shows(event string, payload json.RawMessage) bool {
	var in struct {
		Tool string `json:"tool_name"`
		Type string `json:"notification_type"`
	}
	_ = json.Unmarshal(payload, &in)
	return event == decl.HookPreToolUse && in.Tool == line.Tool || event == decl.HookNotification && in.Type == "permission_prompt"
}

// Answer reads the answer to a question, as the PostToolUse hook is given it: whether
// it is one, and whether it is to bring the messages in. Only the chosen answers are
// compared: the whole response names the options as well.
func Answer(payload json.RawMessage) (brings, is bool) {
	var in struct {
		Tool     string `json:"tool_name"`
		Response struct {
			Answers map[string]any `json:"answers"`
		} `json:"tool_response"`
	}
	if json.Unmarshal(payload, &in) != nil || in.Tool != line.Tool {
		return false, false
	}
	for _, a := range in.Response.Answers {
		if a == line.Bring {
			return true, true
		}
	}
	return false, true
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
const Elsewhere = "nestbox: the messages this question was about were brought in or handled elsewhere meanwhile; none waits here. " +
	"Say so in one short line and end the turn."

// Ask has the session of the folder ask about n messages of the senders.
func Ask(folder string, n int, senders string) string {
	many, waits, them, they := "messages", "wait", "them", "they wait"
	if n == 1 {
		many, waits, them, they = "message", "waits", "it", "it waits"
	}
	return fmt.Sprintf(fromNestbox+"%d %s "+
		"for this session %s in the inbox. Ask the user whether to bring %s in: call %s once, before anything else and "+
		"without other text, with the header \"Inbox\", the question \"%s: %d %s waiting, from %s. Bring %s in now?\" "+
		"and exactly two options: \"%s\" (the messages come into this conversation and are handled) "+
		"and \"%s\" (%s in the inbox until you ask for %s here). Do nothing else before the answer. On \"%s\" the messages follow with the "+
		"answer; when none follow, say so in one line, and that they come in at the user's next turn. On \"%s\", or when the "+
		"question is skipped or closed, end the turn with one short line. Other words typed as the answer are the user's: do "+
		"what they say.", n, many, waits, them, line.Tool, folder, n, many, senders, them,
		line.Bring, line.Later, they, them, line.Bring, line.Later)
}
