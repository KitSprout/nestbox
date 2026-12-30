// Package question is what the modules share of nestbox's own question: the
// box in which an idle conversation asks the user whether to bring waiting
// messages in, and of its delivery, which brings them in by itself. nestbox starts
// such a turn with one line written to the session; the inbox sends it and answers
// its hook, the sessions module tells the turn from one of the user's, and the
// launch module lets the line in where permission questions are skipped.
package question

import (
	"fmt"
	"regexp"
)

// The tool that shows the box, and its two options.
const (
	Tool  = "AskUserQuestion"
	Bring = "Bring it in"
	Later = "Later"
)

// alone is what the line says to a session whose hook does not answer: without
// it Claude acts on the line.
const alone = "Without a note from nestbox, do nothing."

var (
	line     = regexp.MustCompile(`^\s*nestbox: \d+ messages? waits? for this session; question (\S+)\. ` + regexp.QuoteMeta(alone) + `\s*$`)
	delivery = regexp.MustCompile(`^\s*nestbox: \d+ messages? for this session; delivery (\S+)\. ` + regexp.QuoteMeta(alone) + `\s*$`)
	notice   = regexp.MustCompile(`^\s*nestbox: notice (\S+)\. ` + regexp.QuoteMeta(alone) + `\s*$`)
)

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

// Text is what the box asks: about n messages of the senders, in a session of the folder.
func Text(folder string, n int, senders string) string {
	if n == 1 {
		return fmt.Sprintf("%s: 1 message waiting, from %s. Bring it in now?", folder, senders)
	}
	return fmt.Sprintf("%s: %d messages waiting, from %s. Bring them in now?", folder, n, senders)
}

var text = regexp.MustCompile(`^\s*\S+: \d+ messages? waiting, from .+\. Bring (it|them) in now\?\s*$`)

// IsText tells whether a question is nestbox's own, by its words.
func IsText(s string) bool { return text.MatchString(s) }

// DeliveryLine is the line that starts the turn of the delivery id, in which n
// messages come in by themselves.
func DeliveryLine(n int, id string) string {
	what := "messages"
	if n == 1 {
		what = "message"
	}
	return fmt.Sprintf("nestbox: %d %s for this session; delivery %s. %s", n, what, id, alone)
}

// Delivery is the delivery a prompt starts, when it is nestbox's line for
// messages that come in by themselves.
func Delivery(prompt string) (string, bool) {
	m := delivery.FindStringSubmatch(prompt)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// NoticeLine is the line that starts the turn of the notice id, in which the session tells
// the user of what nobody has.
func NoticeLine(id string) string { return fmt.Sprintf("nestbox: notice %s. %s", id, alone) }

// Notice is the notice a prompt starts, when it is nestbox's line for one.
func Notice(prompt string) (string, bool) {
	m := notice.FindStringSubmatch(prompt)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// Own tells whether a prompt is one of nestbox's own lines: a question's, a delivery's
// or a notice's. None is the user speaking.
func Own(prompt string) bool {
	_, q := ID(prompt)
	_, d := Delivery(prompt)
	_, n := Notice(prompt)
	return q || d || n
}
