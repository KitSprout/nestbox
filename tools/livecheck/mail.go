package main

// The folder whose sessions get their messages, for the turn steps: added, given
// its delivery list, a session of it sent a message by one of the work folder (turn
// 5), and the message delivered at the start of a turn of one of its
// sessions (turn 6), then removed.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// deliverValue is the folder's delivery list as the settings command takes
// it: messages sent to a session, brought in at the start of a turn there.
const deliverValue = "[{way = 'next_turn'}]"

// mailSteps add the folder and give it its delivery list.
func (l *live) mailSteps() []step {
	return []step{
		{name: "add " + mailName, args: []string{"add", l.p.Mail}, terminal: true, long: true, stop: true,
			check: func(l *live, _ Result) []string { return l.waitState(mailName, "online") }},
		{name: "have " + mailName + "'s messages come in", args: []string{"settings", "set", "folder.deliver", deliverValue,
			"--folder", mailName}, terminal: true, stop: true, check: (*live).afterDeliver},
	}
}

// removeMail removes the folder once its turn is over.
func (l *live) removeMail() step {
	return step{name: "remove " + mailName, args: []string{"remove", mailName, "--now"}, terminal: true, long: true,
		check: func(l *live, _ Result) []string { return l.waitState(mailName, "") }}
}

// folderRow is one folder as folders --json gives it.
type folderRow struct {
	Short   string `json:"folder"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	Expires *struct {
		At     time.Time `json:"at"`
		Action string    `json:"action"`
	} `json:"expires"`
	Deliver []any `json:"deliver"`
}

type foldersDoc struct {
	Host    string      `json:"host"`
	Folders []folderRow `json:"rows"`
}

func parseFolders(s string) (foldersDoc, error) {
	var d foldersDoc
	err := json.Unmarshal([]byte(s), &d)
	return d, err
}

func (d foldersDoc) find(short string) (folderRow, bool) {
	for _, f := range d.Folders {
		if f.Short == short {
			return f, true
		}
	}
	return folderRow{}, false
}

// delivers says whether a folder's delivery list has an item for every message with the way.
func (f folderRow) delivers(way string) bool {
	for _, it := range f.Deliver {
		if t, ok := it.(map[string]any); ok && len(t) == 1 && t["way"] == way {
			return true
		}
	}
	return false
}

// afterDeliver: the folder list gives the folder's delivery list.
func (l *live) afterDeliver(Result) []string {
	out := l.pollFor(mailName+"'s messages come in", func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "folders", "--json")
		if !ended(r) {
			return false, "folders --json did not answer"
		}
		d, _ := parseFolders(r.Stdout)
		f, ok := d.find(mailName)
		return ok && f.delivers("next_turn"), fmt.Sprintf("listed %v, deliver %v", ok, f.Deliver)
	})
	r, p := l.call(false, "folders", "--json")
	if out = append(out, p...); ended(r) {
		d, err := parseFolders(r.Stdout)
		if f, ok := d.find(mailName); err != nil || !ok || !f.delivers("next_turn") {
			out = append(out, fmt.Sprintf("folders --json does not give %s with its delivery list: %v", mailName, f.Deliver))
		}
	}
	return out
}

// oneUnread: the folder's inbox holds one message of the text, unread, from
// the session given. A message already read by a session is taken too: the
// next turn, which reads it, was given before this check.
func oneUnread(d inboxDoc, text, from, folder string) (messageRow, []string) {
	var hits []messageRow
	for _, m := range d.Messages {
		if m.Text == text {
			hits = append(hits, m)
		}
	}
	if len(hits) != 1 {
		return messageRow{}, []string{fmt.Sprintf("the inbox of %s holds %d messages %s, not one", folder, len(hits), text)}
	}
	m := hits[0]
	var out []string
	if m.State != "unread" && !readEarly(m) {
		out = append(out, fmt.Sprintf("the message %s is %s, not unread", m.ID, m.State))
	}
	if m.From != from {
		out = append(out, fmt.Sprintf("the message %s is from %s, not %s", m.ID, orNone(m.From), from))
	}
	return m, out
}

// readEarly says whether a message was already read by a session: the turn
// that reads it was given before the check of the turn that wrote it.
func readEarly(m messageRow) bool { return m.State != "unread" && m.Session != "" }

// sayReadEarly notes in the capture a message the next turn already read.
func (l *live) sayReadEarly(m messageRow) {
	if readEarly(m) {
		l.printf("the message %s is already read, by %s: the next turn was given before this check\n", m.ID, m.Session)
	}
}

// --- turn 5

func (l *live) turnSendMail() []string {
	row, p := l.waitTurn(5, workName, l.workSession, l.messageFound([]string{"inbox", "--folder", mailName, "--all", "--verbose", "--json"},
		func(m messageRow) bool { return m.Text == mailText && m.From == l.workSession }, mailText+" from "+orNone(l.workSession)))
	if p != nil {
		return p
	}
	from := str(row.Address)
	r, out := l.call(false, "inbox", "--folder", mailName, "--all", "--verbose", "--json")
	if !ended(r) {
		return out
	}
	d, err := parseInbox(r.Stdout)
	if err != nil {
		return append(out, "inbox --json did not read: "+err.Error())
	}
	m, p := oneUnread(d, mailText, from, mailName)
	if out = append(out, p...); m.ID == "" {
		return append(out, l.saidLine(row, l.p.Work))
	}
	l.mailID = m.ID
	l.sayReadEarly(m)
	r, p = l.call(false, "inbox", "--folder", mailName, "--all")
	if out = append(out, p...); ended(r) && !strings.Contains(stripEscapes(r.Stdout), m.ID) {
		out = append(out, "inbox --folder "+mailName+" --all does not list "+m.ID)
	}
	return out
}

// --- turn 6

// deliveryMargin is how much earlier than the pause a delivered step may be
// stamped: the program's clock and the run's are the same, but a stamp is
// cut to the millisecond.
const deliveryMargin = time.Second

// deliveredTo: the message (by id, else by its text) is read, read by the
// session, and its history has a delivered step by the session at or after
// since and not before the message was written.
func deliveredTo(d inboxDoc, id, session string, since time.Time) []string {
	var m *messageRow
	for i, x := range d.Messages {
		if id != "" && x.ID == id || id == "" && x.Text == mailText {
			m = &d.Messages[i]
			break
		}
	}
	if m == nil {
		return []string{"inbox --all does not list the message " + orNone(id)}
	}
	var out []string
	if m.State != "read" {
		out = append(out, fmt.Sprintf("the message %s is %s, not read", m.ID, m.State))
	}
	if m.Session != session {
		out = append(out, fmt.Sprintf("the message %s was read by %s, not the session %s", m.ID, orNone(m.Session), session))
	}
	written := writtenAt(*m)
	if written.After(since) {
		since = written
	}
	delivered := false
	var steps []string
	for _, s := range m.History {
		steps = append(steps, s.What+" by "+orNone(s.By))
		if s.What == "delivered" && s.By == session && !s.At.Before(since.Add(-deliveryMargin)) {
			delivered = true
		}
	}
	if !delivered {
		out = append(out, fmt.Sprintf("the history of %s has no delivered step by %s after the message was written and the turn steps began: %s",
			m.ID, session, orNone(strings.Join(steps, "; "))))
	}
	return out
}

// writtenAt is when the message's history says it was written; zero when
// it says not.
func writtenAt(m messageRow) time.Time {
	for _, s := range m.History {
		if s.What == "written" {
			return s.At
		}
	}
	return time.Time{}
}

// deliveryFound is turn 6's outcome: the message's history has a delivered
// step, after it was written and after the turn steps began, by a session;
// the time is the delivery's, the turn's start.
func (l *live) deliveryFound() (string, time.Time, string, bool) {
	r := l.nestbox(l.context(), false, false, false, "inbox", "--all", "--verbose", "--json")
	d, err := parseInbox(r.Stdout)
	if !ended(r) || err != nil {
		return "", time.Time{}, "", false
	}
	for _, m := range d.Messages {
		if l.mailID != "" && m.ID != l.mailID || l.mailID == "" && m.Text != mailText {
			continue
		}
		since := l.since
		if w := writtenAt(m); w.After(since) {
			since = w
		}
		for _, s := range m.History {
			if s.What == "delivered" && s.By != "" && !s.At.Before(since.Add(-deliveryMargin)) {
				return s.By, s.At, "the message " + m.ID + " delivered to " + s.By, true
			}
		}
		return "", time.Time{}, "the message " + m.ID + " not delivered yet", false
	}
	return "", time.Time{}, "no message " + mailText, false
}

func (l *live) turnDelivered() []string {
	row, p := l.waitTurn(6, mailName, "", (*live).deliveryFound)
	if p != nil {
		return p
	}
	out := l.modelNow(row)
	r, p := l.call(false, "inbox", "--all", "--verbose", "--json")
	if out = append(out, p...); !ended(r) {
		return out
	}
	d, err := parseInbox(r.Stdout)
	if err != nil {
		return append(out, "inbox --all --verbose --json did not read: "+err.Error())
	}
	p = deliveredTo(d, l.mailID, str(row.Address), l.since)
	out = append(out, p...)
	path, note := l.transcriptOf(l.p.Mail, row.ID)
	if path == "" {
		out = append(out, "the session's transcript was not found: "+note)
	} else {
		l.printf("the session's transcript: %s%s\n", path, note)
		b, err := os.ReadFile(path)
		switch {
		case err != nil:
			out = append(out, "the session's transcript could not be read: "+err.Error())
		case !bytes.Contains(b, []byte(mailText)):
			out = append(out, "the session's transcript does not hold "+mailText+": the text did not reach Claude Code")
		}
		if t, err := lastTurn(path); err == nil && len(t.Tools) > 0 {
			l.printf("the session called these tools in its turn, though its prompt asked for none: %s\n", strings.Join(t.Tools, ", "))
		}
	}
	if len(p) > 0 {
		out = append(out, l.saidLine(row, l.p.Mail))
	}
	return out
}
