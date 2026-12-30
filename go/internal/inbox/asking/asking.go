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
	"slices"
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
	// LostRetry is how long after a question that was lost it is asked again, at the
	// soonest.
	//
	//nestbox:fixed line_retry
	LostRetry = time.Hour
	// WakeWait is how long a session is without a hook that waits before a line goes to its
	// socket.
	//
	//nestbox:fixed wake_wait
	WakeWait = 30 * time.Second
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
// Write writes text to a session's socket, where Claude Code's record says at that moment
// that it is idle, or with atWork at work.
func (h Host) Write(ctx context.Context, socket, text string, atWork bool) error {
	for _, o := range h.Open() {
		if o.Socket == socket && takes(o, atWork) {
			return h.Send(ctx, socket, text)
		}
	}
	return errNotIdle
}

// Ready is Write for a wake, which somebody else gives: whether the session of that id, as
// Claude Code has it, is in such a state now.
func (h Host) Ready(id string, atWork bool) error {
	if o, is := h.Open()[id]; is && takes(o, atWork) {
		return nil
	}
	return errNotIdle
}

func takes(o claudetext.OpenSession, atWork bool) bool {
	return o.Status == claudetext.SessionIdle || atWork && o.Status == claudetext.SessionBusy
}

// ID is the id of the line that was written at t.
func ID(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 36) }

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

// Answered is the answer to a question of the session's.
type Answered struct {
	Is bool // it is one at all
	// Ours says that the question was nestbox's, Other that it was one of Claude's own;
	// neither where the answer does not tell.
	Ours, Other bool
	// Brings says that the messages are to come in. Any other answer puts them off: Later,
	// the button that skips, and words of the user's own.
	Brings bool
}

// Answer reads the answer to a question, as the PostToolUse hook is given it. Only the
// chosen answers are compared: the whole response names the options as well.
func Answer(payload json.RawMessage) (a Answered) {
	var in struct {
		Tool     string `json:"tool_name"`
		Response struct {
			Questions json.RawMessage `json:"questions"`
			Answers   map[string]any  `json:"answers"`
		} `json:"tool_response"`
	}
	if json.Unmarshal(payload, &in) != nil || in.Tool != line.Tool {
		return a
	}
	is, _ := ours(in.Response.Questions)
	a.Is, a.Ours = true, is
	for q, v := range in.Response.Answers {
		a.Ours = a.Ours || line.IsText(q)
		a.Brings = a.Brings || v == line.Bring
	}
	a.Other = !a.Ours && len(in.Response.Answers) > 0
	return a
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

// Ask has the session of the folder ask about n messages of the senders.
func Ask(folder string, n int, senders string) string {
	many, waits, them, they := "messages", "wait", "them", "they wait"
	if n == 1 {
		many, waits, them, they = "message", "waits", "it", "it waits"
	}
	return fmt.Sprintf(fromNestbox+"%d %s "+
		"for this session %s in the inbox. Ask the user whether to bring %s in: call %s once, before anything else and "+
		"without other text, with the header \"Inbox\", the question \"%s\" "+
		"and exactly two options: \"%s\" (the messages come into this conversation and are handled) "+
		"and \"%s\" (%s in the inbox until you ask for %s here). Do nothing else before the answer. On \"%s\" the messages follow with the "+
		"answer; when none follow, say so in one line, and that they come in at the user's next turn. On \"%s\", or when the "+
		"question is skipped or closed, end the turn with one short line. Other words typed as the answer are the user's: do "+
		"what they say.", n, many, waits, them, line.Tool, line.Text(folder, n, senders),
		line.Bring, line.Later, they, them, line.Bring, line.Later)
}
