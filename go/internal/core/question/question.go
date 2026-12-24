// Package question is what the modules share of nestbox's own question: the
// box in which an idle conversation asks the user whether to bring waiting
// messages in. nestbox starts the turn that asks with one line written to the
// session; the inbox sends it and answers its hook, the sessions module tells
// the turn from one of the user's, and the launch module lets the line in
// where permission questions are skipped.
package question

import (
	"fmt"
	"regexp"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// The tool that shows the box, and its two options.
const (
	Tool  = "AskUserQuestion"
	Bring = "Bring it in"
	Later = "Later"
)

// After is how long the user has been silent before a conversation asks.
var After = settings.DurationOrOff("inbox.waiting_notice_after", "off", decl.Host, settings.Confirm(decl.AtOnce),
	settings.Min(time.Hour),
	settings.Doc("When a subscribed message waits and you have not spoken there for this long, an open conversation asks whether to bring it in; off: never."),
	settings.Details("An idle conversation shows a question with the number of messages, their senders and how long you have "+
		"been silent, never their text, and does nothing before you answer. `Bring it in` brings them into that "+
		"conversation, where they are handled. `Later` leaves them for your next turn, and you are not asked about them "+
		"again. The question goes to the conversation the message is for, otherwise to the idle one of the folder with "+
		"the smallest context, one question for a folder at a time. With no conversation open nothing is asked.\n\n"+
		"It asks only about messages that `folder.subscribe` or `entry.subscribe` brings in in full at your next turn. A "+
		"message held by `at` counts from its time on: with `1h` you are asked at 18:00 if you have not spoken in that "+
		"folder for an hour. The setting counts for every folder that subscribes, day and night. Each question costs a "+
		"turn that usually reads the conversation's whole context anew.\n\n"+
		"In a folder whose permission mode is `bypassPermissions` Claude Code takes nestbox's line only with its setting "+
		"`crossSessionInbound` at `accept`. nestbox sets that for such a service from its next start, as long as you have "+
		"not set it yourself; messages that other sessions send there with Claude Code's own tools are then delivered too."),
	settings.Example("12h", "Be asked about messages that wait once you have been silent for twelve hours."))

// alone is what the line says to a session whose hook does not answer: without
// it Claude acts on the line.
const alone = "Without a note from nestbox, do nothing."

var line = regexp.MustCompile(`^\s*nestbox: \d+ messages? waits? for this session; question (\S+)\. ` + regexp.QuoteMeta(alone) + `\s*$`)

// Line is the line that starts the turn of the question id, about n messages.
func Line(n int, id string) string {
	what := "messages wait"
	if n == 1 {
		what = "message waits"
	}
	return fmt.Sprintf("nestbox: %d %s for this session; question %s. %s", n, what, id, alone)
}

// ID is the question a prompt starts, when it is nestbox's line.
func ID(prompt string) (string, bool) {
	m := line.FindStringSubmatch(prompt)
	if m == nil {
		return "", false
	}
	return m[1], true
}
