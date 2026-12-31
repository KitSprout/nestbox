package events

import (
	"strconv"
	"strings"
)

// Name is how every view writes an event's id, and how a command and a tool
// take it back.
func Name(id int64) string { return "evt-" + strconv.FormatInt(id, 10) }

// ID is the id that Name writes; false for a text that is none.
func ID(name string) (int64, bool) {
	digits, ok := strings.CutPrefix(name, "evt-")
	id, err := strconv.ParseInt(digits, 10, 64)
	return id, ok && err == nil
}

// lineTime is how a line writes an event's start: minutes, UTC.
const lineTime = "2006-01-02 15:04 UTC"

// Line is the event in one line of plain English, as the start of a new
// session and the inbox's notices show it: its id, whether the user
// must act, the host and folder, and its text. An event whose code this version does not know is shown with its
// code, time and text as stored.
func (e Event) Line() string {
	var b strings.Builder
	b.WriteString(Name(e.ID) + " ")
	if !e.Known {
		b.WriteString(e.Code + " at " + e.Started.Format(lineTime) + ": " + e.Text())
		return b.String()
	}
	switch e.Kind {
	case Action:
		b.WriteString("needs you")
	default:
		b.WriteString("recorded")
	}
	b.WriteString(" (" + e.Code + ", " + e.Host)
	if e.Folder != "" {
		b.WriteString("/" + e.Folder)
	}
	b.WriteString(", since " + e.Started.Format(lineTime) + "): " + e.Text())
	return b.String()
}
