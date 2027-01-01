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
	"slices"
	"strings"

	"nestbox/internal/claudetext"
	"nestbox/internal/pattern"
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

// aWake is what stands before that in a wake, which Claude Code calls the error of a hook.
const aWake = "This hook is how nestbox begins a turn here; nothing is stuck. "

// ForWake is a line in the words with which a hook of nestbox's wakes its session.
func ForWake(line string) string {
	head, is := strings.CutSuffix(line, alone)
	if !is {
		return line
	}
	return head + aWake + alone
}

var (
	line     = pattern.Late(`^\s*nestbox: \d+ messages? waits? for this session; question (\S+)\. (?:` + regexp.QuoteMeta(aWake) + `)?` + regexp.QuoteMeta(alone) + `\s*$`)
	delivery = pattern.Late(`^\s*nestbox: \d+ messages? for this session; delivery (\S+)\. (?:` + regexp.QuoteMeta(aWake) + `)?` + regexp.QuoteMeta(alone) + `\s*$`)
	notice   = pattern.Late(`^\s*nestbox: notice (\S+)\. (?:` + regexp.QuoteMeta(aWake) + `)?` + regexp.QuoteMeta(alone) + `\s*$`)
)

// Line is the line that starts the turn of the question id, about n messages.
func Line(n int, id string) string {
	what := "messages wait"
	if n == 1 {
		what = "message waits"
	}
	return fmt.Sprintf("nestbox: %d %s for this session; question %s. %s", n, what, id, alone)
}

// Text is what the box asks: about n messages of the senders.
func Text(n int, senders string) string {
	if n == 1 {
		return fmt.Sprintf("1 message from %s is waiting. Bring it in now?", senders)
	}
	return fmt.Sprintf("%d messages from %s are waiting. Bring them in now?", n, senders)
}

// texts are the box's words, and those of the versions up to 0.4.1: a box that such a one
// asked can be answered after the update.
var texts = []func() *regexp.Regexp{
	pattern.Late(`^\s*\d+ messages? from .+ (?:is|are) waiting\. Bring (?:it|them) in now\?\s*$`),
	pattern.Late(`^\s*\S+: \d+ messages? waiting, from .+\. Bring (?:it|them) in now\?\s*$`),
}

// IsText tells whether a question is nestbox's own, by its words.
func IsText(s string) bool {
	return slices.ContainsFunc(texts, func(t func() *regexp.Regexp) bool { return t().MatchString(s) })
}

// DeliveryLine is the line that starts the turn of the delivery id, in which n
// messages come in by themselves.
func DeliveryLine(n int, id string) string {
	what := "messages"
	if n == 1 {
		what = "message"
	}
	return fmt.Sprintf("nestbox: %d %s for this session; delivery %s. %s", n, what, id, alone)
}

// NoticeLine is the line that starts the turn of the notice id, in which the session tells
// the user of what nobody has.
func NoticeLine(id string) string { return fmt.Sprintf("nestbox: notice %s. %s", id, alone) }

// Kind is which of nestbox's own lines a prompt is.
type Kind string

// The kinds of line.
const (
	Asks     Kind = "question" // the session is to ask whether messages come in
	Delivers Kind = "delivery" // messages come in by themselves
	Tells    Kind = "notice"   // the session is to tell of what nobody has
)

// Of is the line of nestbox's that a prompt is, with its id: the line alone, as it is
// written to the session, or all that a hook wrote which woke it. A prompt that only holds
// such a line, as one of the user's can, is none.
func Of(prompt string) (kind Kind, id string, ok bool) {
	if said, is := claudetext.Woken(prompt); is {
		prompt = said
	}
	for _, l := range []struct {
		kind Kind
		is   func() *regexp.Regexp
	}{{Asks, line}, {Delivers, delivery}, {Tells, notice}} {
		if m := l.is().FindStringSubmatch(prompt); m != nil {
			return l.kind, m[1], true
		}
	}
	return "", "", false
}

// Own tells whether a prompt is one of nestbox's own lines. None is the user speaking.
func Own(prompt string) bool {
	_, _, ok := Of(prompt)
	return ok
}
