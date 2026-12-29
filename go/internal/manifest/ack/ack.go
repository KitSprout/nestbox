// Package ack is what follows once an extension said, or did not say, what became of an
// item or of the report, whatever carried its word: the exit code of a program, a
// request of nestbox api, or a line on a channel.
package ack

import (
	"strings"
	"time"
	"unicode"

	"nestbox/internal/manifest/envelope"
)

// Said is what an extension said, or what counts as said: an outcome of the contract
// (envelope.OutcomeDone and the others) and why it was not taken.
type Said struct {
	Outcome string
	Reason  string
}

// reasonMax is how many characters are kept of the reason that an extension gives and
// of the note of a progress, the mark of a cut among them.
//
//nestbox:fixed ext_reason_max
const reasonMax = 300

// Reason is the first line of what an extension gave as its reason, cut.
func Reason(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return Cut(line)
}

// Line is the first line of a text from outside as it is kept.
func Line(text string) string { return Reason(Plain(text)) }

// Plain is a text from outside without what a terminal would act on.
func Plain(text string) string {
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

// SaidOf is what an acknowledgement says, with words of nestbox's own where it gives no
// reason for something that was not taken.
func SaidOf(a *envelope.Ack) Said {
	said := Said{Outcome: a.Outcome, Reason: Line(a.Reason)}
	if said.Reason == "" {
		said.Reason = map[string]string{envelope.OutcomeLater: "it asked to be tried again", envelope.OutcomeFailed: "it failed and gave no reason"}[a.Outcome]
	}
	return said
}

// Cut is a line as it is kept, ending in "..." where it was longer.
func Cut(line string) string {
	const mark = "..."
	if r := []rune(line); len(r) > reasonMax {
		return string(r[:reasonMax-len(mark)]) + mark
	}
	return line
}

// waits are the times before something is handed over again; the last repeats.
//
//nestbox:fixed ext_item_retry
var waits = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// Wait is the wait after the try numbered n, from 1.
func Wait(n int) time.Duration { return waits[min(max(n, 1), len(waits))-1] }

// Tries is how far something is that was handed over and not taken yet.
type Tries struct {
	Count  int       // the tries so far, those that could not begin included
	Failed int       // those of an item that failed
	Next   time.Time // when it is tried again
	Reason string    // why the last one did not end well
}

// Item is how an item goes on after a try that was not taken; over says that it has
// failed for good. One that failed is tried once more, after the first of the waits; one
// that the extension cannot take now again and again, until it expires.
func (t Tries) Item(said Said, now time.Time) (next Tries, over bool) {
	t = t.again(said, now)
	if said.Outcome != envelope.OutcomeFailed {
		return t, false
	}
	t.Failed++
	t.Next = now.Add(Wait(1))
	return t, t.Failed > 1
}

// Report is how the report goes on after a try that was not taken: it is made anew and
// handed over after the waits until one is taken, whatever the extension said.
func (t Tries) Report(said Said, now time.Time) Tries { return t.again(said, now) }

func (t Tries) again(said Said, now time.Time) Tries {
	t.Count++
	t.Next, t.Reason = now.Add(Wait(t.Count)), said.Reason
	return t
}
