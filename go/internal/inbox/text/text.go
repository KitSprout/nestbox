// Package text puts together what a session is given of the inbox: the lines that only
// tell of messages, then the messages themselves, as many as the room holds.
package text

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// PerMessage is the most of one message's body where those that come in together
	// do not all fit.
	//
	//nestbox:fixed turn_text_per_message
	PerMessage = 1500
	// minBody is the least of a body worth giving once it is cut to make room.
	minBody = 200
)

// Message is a message to be given. Present writes it with its body cut to max
// characters.
type Message struct {
	Body    string
	Present func(max int) string
	// Alone stands for a message of which nothing fits beside its own note.
	Alone string
}

// Fit puts the lines and the messages into room characters, one below the other, and
// says how many of the messages it took, from the first on. All are given whole where
// they fit; one alone is cut to what fits, and each of several to PerMessage. Only the
// first is cut further, since it would never come in. The rest
// is counted in a last line. A line that does not fit is left out, which fits says.
func Fit(room int, lines []string, messages []Message) (text string, took int, fits []bool) {
	var parts []string
	add := func(s string) bool {
		n := utf8.RuneCountInString(s) + 1
		if n > room+1 { // the last part has no line break after it
			return false
		}
		room -= n
		parts = append(parts, s)
		return true
	}
	// Room for the count of what waits goes before any line.
	reserve := 0
	if len(messages) > 0 {
		reserve = utf8.RuneCountInString(more(len(messages))) + 1
	}
	room -= reserve
	for _, l := range lines {
		fits = append(fits, add(l))
	}
	room += reserve
	whole, sum := make([]string, len(messages)), 0
	for i, m := range messages {
		whole[i] = m.Present(utf8.RuneCountInString(m.Body))
		sum += utf8.RuneCountInString(whole[i]) + 1
	}
	if sum <= room+1 {
		for _, s := range whole {
			add(s)
		}
		return strings.Join(parts, "\n"), len(messages), fits
	}
	for i, m := range messages {
		tail := 0
		if rest := len(messages) - i - 1; rest > 0 {
			tail = utf8.RuneCountInString(more(rest)) + 1
		}
		body := utf8.RuneCountInString(m.Body)
		most := min(body, PerMessage)
		if len(messages) == 1 {
			most = body
		}
		s := m.Present(most)
		if i == 0 {
			if s = cut(m, body, most, room-tail); s == "" {
				s = m.Alone
			}
		}
		if s == "" || utf8.RuneCountInString(s) > room-tail || !add(s) {
			add(more(len(messages) - i))
			break
		}
		took++
	}
	return strings.Join(parts, "\n"), took, fits
}

// cut is the message with as much of its body as fits into room, at most most
// characters; "" where too little of it would be left.
func cut(m Message, body, most, room int) string {
	fits := func(n int) bool { return utf8.RuneCountInString(m.Present(n)) <= room }
	if !fits(most) {
		// The marks before the lines and the line about the cut count too, so how much
		// of the body fits is tried.
		most = sort.Search(most, func(n int) bool { return !fits(n) }) - 1
	}
	if most < min(minBody, body) {
		return ""
	}
	return m.Present(most)
}

// more counts the messages that did not fit and wait.
func more(n int) string {
	if n == 1 {
		return "1 more message for this session waits in the inbox; inbox_list lists it."
	}
	return fmt.Sprintf("%d more messages for this session wait in the inbox; inbox_list lists them.", n)
}
