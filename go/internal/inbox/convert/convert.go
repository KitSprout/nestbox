// Package convert brings the messages of the first form of the database to the
// next one: the states, which session has a message, who looked at it, and why
// no session gets it by itself.
package convert

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

const formerForm = 1

// The words of the first form that the next one has no more.
const (
	wasInProgress = "in_progress"
	wasDone       = "done"
	wasSkipped    = "skipped"
	wasStatus     = "status"
	wasResolved   = "resolved"
	hadWhole      = "had whole"
	answeredWith  = "answered with "
)

// Messages converts the inbox's tables. What only moves is in the tables' own
// migrations; retention is the setting that says how long a read message is kept.
func Messages(retention *settings.Key[time.Duration]) decl.Converter {
	return decl.Converter{Format: store.FormatName, From: formerForm,
		Converts: []string{"inbox_messages.kind", "inbox_messages.event", "inbox_messages.ended",
			"inbox_messages.source_type", "inbox_messages.source_id", "inbox_messages.source_address",
			"inbox_messages.target_type", "inbox_messages.target_address", "inbox_messages.target_session",
			"inbox_history.state", "inbox_history.claimed_by", "inbox_history.claimed_at", "inbox_history.read_by", "inbox_progress", OwnTable},
		Run: func(c decl.Conversion) error {
			x := &run{c: c, tx: c.Tx(), now: c.Now()}
			for _, step := range []func() error{x.readSessions, x.messages, x.byHand, x.history} {
				if err := step(); err != nil {
					return fmt.Errorf("the inbox: %w", err)
				}
			}
			return x.tellKept(retention)
		}}
}

type run struct {
	c    decl.Conversion
	tx   *sql.Tx
	now  time.Time
	host string
	// sessions are the recorded sessions by their ids.
	sessions map[string]session
	kept     int // the messages kept for good until now that end from now on
}

type session struct {
	address, folder, state, activity string
	hand                             bool
}

// inTurn says whether the session's turn runs, or ended without a word of it: the
// switch then breaks it off.
func (s session) inTurn() bool { return s.activity != "idle" && s.activity != "background" }

func (x *run) readSessions() error {
	x.sessions = map[string]session{}
	err := x.tx.QueryRow(`SELECT name FROM folders_host_names WHERE current = 1`).Scan(&x.host)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	rows, err := x.tx.Query(`SELECT id, address, folder, state, activity, kind IN ('manual', 'by_hand') FROM sessions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var s session
		if err := rows.Scan(&id, &s.address, &s.folder, &s.state, &s.activity, &s.hand); err != nil {
			return err
		}
		x.sessions[id] = s
	}
	return rows.Err()
}

// named is who the session was, as the next form keeps it: the folder stands for
// a session opened by hand, which has no address.
func (x *run) named(id string) string {
	if s, ok := x.sessions[id]; ok && s.hand && s.address == "" && s.folder != "" && x.host != "" {
		return x.host + "/" + s.folder
	}
	return id
}

// messages gives the messages their words of now: what became of an extension's
// message is of the kind state, and the copy of an event has the event's state.
func (x *run) messages() error {
	if _, err := x.tx.Exec(`UPDATE inbox_messages SET kind = 'state' WHERE kind = ?`, wasStatus); err != nil {
		return err
	}
	if _, err := x.tx.Exec(`UPDATE inbox_messages SET ended = json_set(ended, '$.state', 'read')
		WHERE CASE WHEN json_valid(ended) THEN json_extract(ended, '$.state') END IN (?, ?)`, wasDone, wasSkipped); err != nil {
		return err
	}
	_, err := x.tx.Exec(`UPDATE inbox_messages SET event = json_set(event, '$.state', CASE WHEN EXISTS
			(SELECT 1 FROM events e WHERE 'evt-' || e.id = json_extract(event, '$.id') AND e.kind = 'record') THEN 'record' ELSE 'closed' END)
		WHERE CASE WHEN json_valid(event) THEN json_extract(event, '$.state') END = ?`, wasResolved)
	return err
}

// byHand has the folder stand for a session opened by hand, as the sender and as
// the receiver. Such a session had no address and no messages of its own.
func (x *run) byHand() error {
	if x.host == "" {
		return nil
	}
	if _, err := x.tx.Exec(`UPDATE inbox_messages SET source_type = 'folder', source_id = ? || '/' || source_folder,
			source_address = ? || '/' || source_folder
		WHERE source_type = 'session' AND source_address = '' AND source_folder != '' AND source_msg_id = ''
			AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = source_id AND s.address != '')`, x.host, x.host); err != nil {
		return err
	}
	_, err := x.tx.Exec(`UPDATE inbox_messages SET target_type = 'folder', target_address = ? || '/' || target_folder, target_session = ''
		WHERE target_type = 'session' AND target_address = '' AND target_folder != ''`, x.host)
	return err
}

// was is the status of a message in the first form.
type was struct {
	id, state, claimedBy string
	changed, unreadSince int64
	readBy               []string
	steps                []form.Step
}

// becomes is what the next form keeps of it.
type becomes struct {
	state, session              string
	ended                       int64
	unclaimed, unclaimedSession string
	unclaimedSince              int64
	looked                      []form.Look
	answered                    bool
}

func (x *run) history() error {
	rows, err := x.tx.Query(`SELECT msg_id, state, claimed_by, state_changed_at, unread_since, read_by, steps FROM inbox_history ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var all []was
	for rows.Next() {
		var w was
		var readBy, steps string
		if err := rows.Scan(&w.id, &w.state, &w.claimedBy, &w.changed, &w.unreadSince, &readBy, &steps); err != nil {
			return err
		}
		// What does not read says nothing; the row is converted all the same.
		_ = json.Unmarshal([]byte(readBy), &w.readBy)
		_ = json.Unmarshal([]byte(steps), &w.steps)
		all = append(all, w)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	replied, err := x.replies()
	if err != nil {
		return err
	}
	asked, err := x.questions(all)
	if err != nil {
		return err
	}
	for _, w := range all {
		b := x.status(w, replied[w.id], asked[w.id])
		if _, err := x.tx.Exec(`UPDATE inbox_history SET state = ?, session = ?, ended_at = ?, unclaimed = ?, unclaimed_session = ?,
			unclaimed_since = ?, looked = ?, answered = ? WHERE msg_id = ?`, b.state, b.session, b.ended, b.unclaimed,
			b.unclaimedSession, b.unclaimedSince, tables.JSONText(b.looked), b.answered, w.id); err != nil {
			return err
		}
	}
	return nil
}

// status is what becomes of one message's status, with the time of its last
// reply and the last question about it that was answered.
func (x *run) status(w was, replied int64, asked answer) becomes {
	b := becomes{state: w.state}
	ended := false
	switch w.state {
	case form.StateUnread:
		// Marked unread after the answer, it waits as if it had just arrived.
		if asked.session != "" && asked.at >= w.unreadSince {
			b.unclaimed, b.unclaimedSession, b.unclaimedSince = messaging.PutOff, asked.session, asked.at
		}
	case wasInProgress:
		b.answered = replied >= w.unreadSince
		s, known := x.sessions[w.claimedBy]
		if !b.answered && (!known || s.state != "active" || s.inTurn()) {
			b.state = form.StateUnread
			b.unclaimed, b.unclaimedSession, b.unclaimedSince = messaging.BrokenOff, x.named(w.claimedBy), x.now.UnixMilli()
			break
		}
		b.state, b.session, b.ended = form.StateRead, x.named(w.claimedBy), x.now.UnixMilli()
		x.kept++
	case form.StateRead:
		b.session, b.ended = x.named(w.haver()), x.now.UnixMilli()
		b.answered = replied >= w.unreadSince
		x.kept++
	case wasDone, wasSkipped:
		ended = true
		b.state, b.session = form.StateRead, x.named(w.haver())
		b.answered = replied >= w.unreadSince || w.answered()
	default:
		ended = true
	}
	if ended {
		b.ended = w.changed
	}
	for _, id := range w.readBy {
		id = x.named(id)
		if id != b.session && id != b.unclaimedSession && !slices.ContainsFunc(b.looked, func(l form.Look) bool { return l.Session == id }) {
			b.looked = append(b.looked, form.Look{Session: id, At: time.UnixMilli(w.changed).UTC()})
		}
	}
	return b
}

// last are the steps since the message last became unread, the newest first.
func (w was) last() []form.Step {
	var out []form.Step
	for _, s := range slices.Backward(w.steps) {
		if s.State == form.StateUnread {
			break
		}
		out = append(out, s)
	}
	return out
}

// haver is the session that had the message, "" for none: the last that was
// given it, read it or claimed it, else one that marked it done.
func (w was) haver() string {
	marked := ""
	for _, s := range w.last() {
		if s.By == "" || s.By == "terminal" || s.By == "nestbox" || strings.HasPrefix(s.By, "extension:") {
			continue
		}
		switch {
		case s.What == form.StepDelivered, s.State == form.StateRead, s.State == wasInProgress,
			s.State == wasDone && (s.Note == hadWhole || strings.HasPrefix(s.Note, answeredWith)):
			return s.By
		case s.State == wasDone && marked == "":
			marked = s.By
		}
	}
	return marked
}

func (w was) answered() bool {
	return slices.ContainsFunc(w.last(), func(s form.Step) bool { return strings.HasPrefix(s.Note, answeredWith) })
}

// replies are when each message was last replied to.
func (x *run) replies() (map[string]int64, error) {
	rows, err := x.tx.Query(`SELECT reply_to, max(created_at) FROM inbox_messages WHERE kind = 'reply' AND reply_to != '' GROUP BY reply_to`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// answer is a question about a message that the user answered.
type answer struct {
	session string
	at      int64
}

// questions are the last answered question of each message, but for one after whose
// answer the session was given another message of the same question: then they were
// to come in, and what is still unread did not fit. Else a message that is still
// unread after the answer was put off.
func (x *run) questions(all []was) (map[string]answer, error) {
	rows, err := x.tx.Query(`SELECT msg_id, receiver, last_at FROM inbox_progress WHERE kind = 'question' AND result = 'answered' ORDER BY last_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, brought := map[string]answer{}, map[answer]bool{}
	steps := map[string][]form.Step{}
	for _, w := range all {
		steps[w.id] = w.steps
	}
	for rows.Next() {
		var id string
		var a answer
		if err := rows.Scan(&id, &a.session, &a.at); err != nil {
			return nil, err
		}
		out[id] = a
		if slices.ContainsFunc(steps[id], func(s form.Step) bool {
			return s.What == form.StepDelivered && s.By == a.session && s.At.UnixMilli() >= a.at
		}) {
			brought[a] = true
		}
	}
	for id, a := range out {
		if brought[a] {
			delete(out, id)
		}
	}
	return out, rows.Err()
}

// tellKept records how many messages were kept for good until now, and when they
// go.
func (x *run) tellKept(retention *settings.Key[time.Duration]) error {
	if x.kept == 0 {
		return nil
	}
	set, err := x.settings(retention)
	if err != nil {
		return err
	}
	keep := retention.Get(set)
	what := fmt.Sprintf("%d messages that sessions had read or claimed were", x.kept)
	if x.kept == 1 {
		what = "One message that a session had read or claimed was"
	}
	x.c.Changed("inbox_history", "", fmt.Sprintf("%s kept until you marked them done. Read messages are deleted after %s now "+
		"(%s): these on %s.", what, spanText(keep), retention.Name(), x.now.Add(keep).Local().Format("2006-01-02")), true)
	return nil
}

// settings are the host's settings in force, as far as the key needs them.
func (x *run) settings(key decl.Key) (*settings.Set, error) {
	reg, err := settings.NewRegistry(append(settings.Keys(), key)...)
	if err != nil {
		return nil, err
	}
	raw := map[settings.File][]byte{}
	for _, path := range []string{"state/confirmed/host.toml", "config/host.toml"} {
		b, ok, err := x.c.Read(path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if f, ferr := settings.FormatOf(b); ferr == nil && f == formerForm {
			b, _, err = settings.Convert(settings.HostFile, b, formerForm)
		}
		if err == nil {
			raw[settings.HostFile] = b
			break
		}
	}
	if set, _ := reg.Parse(raw); set != nil {
		return set, nil
	}
	set, _ := reg.Parse(nil) // what does not read has the defaults
	return set, nil
}

// spanText writes a retention in days, or in hours where it is shorter than two.
func spanText(d time.Duration) string {
	n, unit := int(d.Hours()), "hour"
	if n >= 48 {
		n, unit = n/24, "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}
