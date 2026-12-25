package main

// The folder that subscribes to messages, for the turn steps: added, given
// the subscription, sent a message by a session of the work folder (turn
// 5), and the message delivered at the start of a turn of one of its
// sessions (turn 6), then removed.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// subscribeValue is the folder's subscription as the settings command takes
// it: messages sent to the folder or to its session, brought in at a turn's
// start.
const subscribeValue = "['messages']"

// mailSteps add the folder that subscribes and check its subscription.
func (l *live) mailSteps() []step {
	return []step{
		{name: "add " + mailName, args: []string{"add", l.p.Mail}, terminal: true, long: true, stop: true,
			check: func(l *live, _ Result) []string { return l.waitState(mailName, "online") }},
		{name: "subscribe " + mailName + " to messages", args: []string{"settings", "set", "folder.subscribe", subscribeValue,
			"--folder", mailName}, terminal: true, stop: true, check: (*live).afterSubscribe},
	}
}

// removeMail removes the folder that subscribes once its turn is over.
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
	Subscribe []any `json:"subscribe"`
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

// subscribes says whether a folder's subscription list holds the word.
func (f folderRow) subscribes(word string) bool {
	for _, it := range f.Subscribe {
		if s, ok := it.(string); ok && s == word {
			return true
		}
	}
	return false
}

// afterSubscribe: the folder list gives the folder's subscription.
func (l *live) afterSubscribe(Result) []string {
	out := l.pollFor(mailName+" subscribes to messages", func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "folders", "--json")
		if !ended(r) {
			return false, "folders --json did not answer"
		}
		d, _ := parseFolders(r.Stdout)
		f, ok := d.find(mailName)
		return ok && f.subscribes("messages"), fmt.Sprintf("listed %v, subscribe %v", ok, f.Subscribe)
	})
	r, p := l.call(false, "folders", "--json")
	if out = append(out, p...); ended(r) {
		d, err := parseFolders(r.Stdout)
		if f, ok := d.find(mailName); err != nil || !ok || !f.subscribes("messages") {
			out = append(out, fmt.Sprintf("folders --json does not give %s subscribing to messages: %v", mailName, f.Subscribe))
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
func readEarly(m messageRow) bool { return m.State == "read" && len(m.ReadBy) > 0 }

// sayReadEarly notes in the capture a message the next turn already read.
func (l *live) sayReadEarly(m messageRow) {
	if readEarly(m) {
		l.printf("the message %s is already read, by %s: the next turn was given before this check\n", m.ID, strings.Join(m.ReadBy, ", "))
	}
}

// --- turn 5

func (l *live) turnSendMail() []string {
	row, p := l.waitTurn(5, workName, l.workSession, l.messageFound([]string{"inbox", "--folder", mailName, "--verbose", "--json"},
		func(m messageRow) bool { return m.Text == mailText && m.From == l.workSession }, mailText+" from "+orNone(l.workSession)))
	if p != nil {
		return p
	}
	from := str(row.Address)
	r, out := l.call(false, "inbox", "--folder", mailName, "--verbose", "--json")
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
	r, p = l.call(false, "inbox", "--folder", mailName)
	if out = append(out, p...); ended(r) && !strings.Contains(stripEscapes(r.Stdout), m.ID) {
		out = append(out, "inbox --folder "+mailName+" does not list "+m.ID)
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
	if !slices.Contains(m.ReadBy, session) {
		out = append(out, fmt.Sprintf("the message %s was read by %s, not the session %s", m.ID, orNone(strings.Join(m.ReadBy, ", ")), session))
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
