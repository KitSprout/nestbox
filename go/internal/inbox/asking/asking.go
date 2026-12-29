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
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	line "nestbox/internal/core/question"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// kindQuestion is a question to the user, among the kinds of handover the
// table inbox_progress keeps: a row for each message the question named, with
// the asked session as receiver, when its line was sent and how far it is.
const kindQuestion = "question"

// Side is what the inbox gives: the messages of each folder that wait and that
// a subscription brings in full into a session at the user's next turn.
type Side interface {
	Waiting(tx *store.Tx) (map[string][]Message, error)
	// Senders names who sent the messages.
	Senders(tx *store.Tx, ids []string) (string, error)
}

// Host is what the package asks of Claude Code; the tests give their own.
type Host struct {
	Open func() map[string]claudetext.OpenSession
	Send func(ctx context.Context, socket, text string) error
	// Quick, when set, stands for the set time and for retry: the test build's
	// scenarios cannot wait an hour.
	Quick time.Duration
}

// Service asks the questions.
type Service struct {
	c     core.Core
	side  Side
	host  Host
	timer *core.Timer
	// from is when the first look is made: what the user said while no warden
	// ran is read by then.
	from time.Time
	// reading: the sessions' records are being read; the plan made with them
	// takes in what changed meanwhile.
	reading bool
	// open are the questions whose answer is still to come, by session.
	open map[string]*pending
	// runs are the turns that bring messages in by themselves, by folder,
	// and started their starts in the last hour. Both are kept in memory: a
	// restart of the warden forgets them.
	runs    map[string]*run
	started map[string][]time.Time
}

// run is a turn that brings messages in by itself.
type run struct {
	session string
	at      time.Time // when its line was sent
	taken   bool      // its hook took the line
}

// pending is a question whose answer is still to come.
type pending struct {
	at    time.Time // when its line was sent
	taken bool      // its hook took the line; after a restart of the warden, perhaps
}

// New is the service over the inbox's side.
func New(c core.Core, side Side, host Host) *Service {
	if host.Open == nil {
		dir := c.Layout().ConfigDir
		host.Open = func() map[string]claudetext.OpenSession { return claudecli.OpenSessions(dir) }
	}
	if host.Send == nil {
		host.Send = claudecli.SendLine
	}
	s := &Service{c: c, side: side, host: host, open: map[string]*pending{}, runs: map[string]*run{},
		started: map[string][]time.Time{}}
	s.from = c.Now().Add(s.retry())
	if err := c.Tx(func(tx *store.Tx) error {
		rows, err := readRows(tx)
		for _, r := range rows {
			if r.stage != stageAnswered {
				s.open[r.session] = &pending{at: r.at, taken: true}
			}
		}
		return err
	}); err != nil {
		c.Log().WarnErr("inbox.ask", logx.Code(err, "db_read"), "the questions asked before could not be read")
	}
	return s
}

// after is the set time; false while the setting is off.
func (s *Service) after() (time.Duration, bool) {
	v := line.After.Get(s.c.Settings())
	if s.host.Quick > 0 {
		v.V = s.host.Quick
	}
	return v.V, !v.Off
}

// wait is inbox.automatic_after.
func (s *Service) wait() time.Duration { return line.AutomaticAfter.Get(s.c.Settings()) }

func (s *Service) retry() time.Duration {
	if s.host.Quick > 0 {
		return s.host.Quick
	}
	return retry
}

// Look asks what is due and sets the time to look again. It is called whenever
// something changed that the plan rests on.
func (s *Service) Look() {
	s.timer.Stop()
	s.timer = nil
	if s.from.After(s.c.Now()) {
		s.at(s.from)
		return
	}
	if s.reading {
		return
	}
	if qs, ds, needs := s.plans(nil); !needs {
		s.ask(qs)
		s.deliver(ds)
		return
	}
	s.reading = true
	core.Go(s.c, "asking.sessions", coredecl.DeliveryAckWait, s.host.Open,
		func(_ context.Context, read func() map[string]claudetext.OpenSession) (map[string]claudetext.OpenSession, error) {
			return read(), nil
		},
		func(open map[string]claudetext.OpenSession, err error) {
			s.reading = false
			if open == nil {
				open = map[string]claudetext.OpenSession{}
			}
			if err != nil {
				s.at(s.c.Now().Add(s.retry()))
				return
			}
			qs, ds, _ := s.plans(open)
			s.ask(qs)
			s.deliver(ds)
		})
}

func (s *Service) at(t time.Time) {
	if s.timer != nil && !t.Before(s.timer.Due()) {
		return
	}
	s.timer.Stop()
	s.timer = s.c.At(t, core.Act, "asking", s.Look)
}

// world is what a plan rests on now.
func (s *Service) world(open map[string]claudetext.OpenSession) world {
	after, on := s.after()
	// Whether a line is let in is read from files: once for a plan.
	takes := map[[2]string]bool{}
	return world{now: s.c.Now(), on: on, after: after, wait: s.wait(), retry: s.retry(), open: open, takes: func(folder, mode string) bool {
		k := [2]string{folder, mode}
		if _, known := takes[k]; !known {
			takes[k] = core.TakesLine(s.c, folder, mode)
		}
		return takes[k]
	}}
}

// plans makes every folder's plan and sets the time to look again: a turn
// that brings messages in by itself first, else a question.
func (s *Service) plans(open map[string]claudetext.OpenSession) (qs []question, ds []delivery, needs bool) {
	w := s.world(open)
	err := s.c.Tx(func(tx *store.Tx) error {
		fs, err := s.folders(tx)
		for _, f := range fs {
			d, look, n := w.automatic(f, s.runsOf(f))
			needs = needs || n
			if !look.IsZero() {
				s.at(look)
			}
			if d != nil {
				ds = append(ds, *d)
				continue
			}
			q, look, n := w.plan(f)
			needs = needs || n
			if q != nil {
				qs = append(qs, *q)
			}
			if !look.IsZero() {
				s.at(look)
			}
		}
		return err
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_read"), "the messages to ask about could not be read")
		return nil, nil, false
	}
	return qs, ds, needs
}

// runsOf is what the plan knows of the folder's turns that bring messages in
// by themselves. One whose session is no longer open, or that has run for
// standingLook, no longer counts.
func (s *Service) runsOf(f folderPlan) runs {
	now := s.c.Now()
	s.started[f.name] = slices.DeleteFunc(s.started[f.name], func(t time.Time) bool { return !t.Add(hour).After(now) })
	r := runs{started: s.started[f.name]}
	if p := s.runs[f.name]; p != nil {
		t, known := f.talk(p.session)
		if end := p.at.Add(standingLook); known && t.Open && end.After(now) {
			r.busy, r.until = true, end
		} else {
			delete(s.runs, f.name)
		}
	}
	return r
}

// Limited tells until when the limit of turns in an hour keeps the folder's
// messages from coming in by themselves; zero when it does not.
func (s *Service) Limited(folder string) time.Time { return Limited(s.started[folder], s.c.Now()) }

// deliver sends the lines of the turns that bring messages in by themselves.
func (s *Service) deliver(ds []delivery) {
	for _, d := range ds {
		at := s.c.Now().Truncate(time.Millisecond)
		s.runs[d.folder] = &run{session: d.session, at: at}
		s.started[d.folder] = append(s.started[d.folder], at)
		q := question{folder: d.folder, session: d.session, socket: d.socket}
		core.Go(s.c, "asking.delivery", coredecl.DeliveryAckWait, q, func(ctx context.Context, q question) (struct{}, error) {
			return struct{}{}, s.send(ctx, q, line.DeliveryLine(len(d.messages), idOf(at)))
		}, func(_ struct{}, err error) { s.delivered(d, at, err) })
	}
}

func (s *Service) delivered(d delivery, at time.Time, err error) {
	if err != nil {
		if r := s.runs[d.folder]; r != nil && r.at.Equal(at) {
			delete(s.runs, d.folder)
		}
		// A line not written started no turn.
		s.started[d.folder] = slices.DeleteFunc(s.started[d.folder], func(t time.Time) bool { return t.Equal(at) })
		s.c.Log().Info("inbox.ask", "a session took no delivery line; it is tried again", "session", d.session, "reason", err.Error())
		s.at(s.c.Now().Add(s.retry()))
		return
	}
	s.c.Log().Info("inbox.ask", "a session was given a turn to bring messages in", "session", d.session, "folder", d.folder, "messages", len(d.messages))
	s.c.At(at.Add(coredecl.DeliveryAckWait), core.Act, "asking.undelivered", func() {
		if r := s.runs[d.folder]; r != nil && r.at.Equal(at) && !r.taken {
			s.c.Log().Info("inbox.ask", "a session's hook did not take nestbox's delivery line; the folder's messages wait for a turn", "session", d.session)
		}
	})
}

// Delivering tells whether the line of delivery id is the one nestbox sent to
// the session last, and notes that its hook took it.
func (s *Service) Delivering(session, id string) bool {
	for _, r := range s.runs {
		if r.session == session && idOf(r.at) == id {
			r.taken = true
			return true
		}
	}
	return false
}

func (s *Service) folders(tx *store.Tx) ([]folderPlan, error) {
	waiting, err := s.side.Waiting(tx)
	if err != nil || len(waiting) == 0 {
		return nil, err
	}
	rows, err := readRows(tx)
	if err != nil {
		return nil, err
	}
	var out []folderPlan
	for name, ms := range waiting {
		f := folderPlan{name: name, messages: ms}
		if f.talks, err = core.Talks(s.c, tx, name); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if slices.ContainsFunc(ms, func(m Message) bool { return m.ID == r.message }) {
				f.rows = append(f.rows, r)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// ask sends the questions' lines. Their rows are written first, so a restart
// in between sends none twice, and taken back when a line cannot be sent.
func (s *Service) ask(qs []question) {
	for _, q := range qs {
		at := s.c.Now().Truncate(time.Millisecond)
		if err := s.c.Tx(func(tx *store.Tx) error { return name(tx, q.session, at, q.messages) }); err != nil {
			s.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_write"), "a question could not be recorded, so it is not asked")
			s.at(s.c.Now().Add(s.retry()))
			continue
		}
		s.open[q.session] = &pending{at: at}
		core.Go(s.c, "asking.line", coredecl.DeliveryAckWait, q, func(ctx context.Context, q question) (struct{}, error) {
			return struct{}{}, s.send(ctx, q, line.Line(len(q.messages), idOf(at)))
		}, func(_ struct{}, err error) { s.sent(q, at, err) })
	}
}

var errNotIdle = errors.New("the session is no longer idle")

// send writes the line while the session is still idle. It runs in a worker.
func (s *Service) send(ctx context.Context, q question, text string) error {
	for _, o := range s.host.Open() {
		if o.Socket == q.socket && o.Status == claudetext.SessionIdle {
			return s.host.Send(ctx, q.socket, text)
		}
	}
	return errNotIdle
}

func (s *Service) sent(q question, at time.Time, err error) {
	if err != nil {
		s.drop(q.session)
		s.c.Log().Info("inbox.ask", "a session took no question; it is tried again", "session", q.session, "reason", err.Error())
		s.at(s.c.Now().Add(s.retry()))
		return
	}
	s.c.Log().Info("inbox.ask", "a session was given a question", "session", q.session, "folder", q.folder, "messages", len(q.messages))
	s.c.At(at.Add(coredecl.DeliveryAckWait), core.Act, "asking.untaken", func() {
		if p := s.open[q.session]; p != nil && p.at.Equal(at) && !p.taken {
			s.c.Log().Info("inbox.ask", "a session's hook did not take nestbox's line; the question is asked again later", "session", q.session)
		}
	})
	s.Look() // when it is asked again, should no answer come
}

// Asked is the text for the turn that the line of question id started in the
// session: the one that has it ask, or one that says to ignore the line, when
// it is not the question sent there last, nothing waits any more or the user
// has spoken meanwhile.
func (s *Service) Asked(tx *store.Tx, folder, session, id string) (string, error) {
	rows, err := readRows(tx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(rows, func(r row) bool {
		return r.session == session && r.stage == stageSent && idOf(r.at) == id
	})
	if i < 0 {
		return ignore, nil
	}
	if err := s.forget(tx, session); err != nil {
		return "", err
	}
	fs, err := s.folders(tx)
	if err != nil {
		return "", err
	}
	w := s.world(nil)
	now := w.now
	var silence time.Duration
	var named []string
	for _, f := range fs {
		if f.name == folder {
			if since, due := w.due(f, session); due {
				silence = now.Sub(since)
				named = f.comesIn(session, now)
			}
		}
	}
	if len(named) == 0 {
		delete(s.open, session)
		s.at(now.Add(s.retry()))
		return ignore, nil
	}
	if err := name(tx, session, rows[i].at, named); err != nil {
		return "", err
	}
	s.open[session] = &pending{at: rows[i].at, taken: true}
	senders, err := s.side.Senders(tx, named)
	return askText(folder, len(named), senders, silence), err
}

// Signal follows a hook signal of a session with an open question: the box
// is seen, or the question ends by an answer or by the end of its turn.
func (s *Service) Signal(sig core.Signal) {
	if sig.Event == "Stop" || sig.Event == "StopFailure" || sig.Event == "Interrupt" {
		for f, r := range s.runs {
			if r.session == sig.Session && r.taken && !sig.At.Before(r.at) {
				delete(s.runs, f)
				defer s.Look()
			}
		}
	}
	// A signal from before the line, spooled meanwhile, or in a session whose
	// hook did not take it is of another turn.
	if p := s.open[sig.Session]; p == nil || !p.taken || sig.At.Before(p.at) {
		return
	}
	var in struct {
		Tool string `json:"tool_name"`
		Type string `json:"notification_type"`
	}
	_ = json.Unmarshal(sig.Payload, &in)
	var stages []string
	to := stageAnswered
	switch sig.Event {
	case "PreToolUse", "Notification":
		if in.Tool != line.Tool && in.Type != "permission_prompt" {
			return
		}
		stages, to = []string{stageSent}, stageShown
	case "PostToolUse", "Interrupt":
		stages = []string{stageSent, stageShown}
	case "Stop", "StopFailure":
		stages = []string{stageShown} // a turn without the box answered nothing
	default:
		return
	}
	var n int64
	err := s.c.Tx(func(tx *store.Tx) error {
		for _, st := range stages {
			res, err := tx.Exec(`UPDATE inbox_progress SET result = ? WHERE kind = ? AND receiver = ? AND result = ?`,
				to, kindQuestion, sig.Session, st)
			if err != nil {
				return err
			}
			k, err := res.RowsAffected()
			if n += k; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_write"), "how far a question is could not be recorded", "session", sig.Session)
		return
	}
	if to == stageShown {
		return
	}
	delete(s.open, sig.Session)
	if n == 0 && to == stageAnswered && len(stages) == 1 {
		s.c.Log().Info("inbox.ask", "a turn that was to ask showed no question; it is asked again later", "session", sig.Session)
	}
	s.Look()
}

// Open tells whether a question to the user is open in the session.
func (s *Service) Open(session string) bool {
	p := s.open[session]
	return p != nil && p.taken
}

// forget drops the session's question that shows no box yet.
func (s *Service) forget(tx *store.Tx, session string) error {
	_, err := tx.Exec(`DELETE FROM inbox_progress WHERE kind = ? AND receiver = ? AND result = ?`, kindQuestion, session, stageSent)
	return err
}

// drop takes back a question whose line was not sent.
func (s *Service) drop(session string) {
	delete(s.open, session)
	if err := s.c.Tx(func(tx *store.Tx) error { return s.forget(tx, session) }); err != nil {
		s.c.Log().WarnErr("inbox.ask", logx.Code(err, "db_write"), "a question that was not sent could not be taken back", "session", session)
	}
}

// idOf is the id of the question whose line was sent at t.
func idOf(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 36) }

// name records that the question of the session names the messages; one a
// question there was answered for keeps that.
func name(tx *store.Tx, session string, at time.Time, messages []string) error {
	for _, id := range messages {
		_, err := tx.Exec(`INSERT INTO inbox_progress (msg_id, receiver, kind, last_at, result) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (msg_id, receiver, kind) DO UPDATE SET last_at = excluded.last_at, result = excluded.result WHERE result <> ?`,
			id, session, kindQuestion, at.UnixMilli(), stageSent, stageAnswered)
		if err != nil {
			return err
		}
	}
	return nil
}

func readRows(tx *store.Tx) (out []row, err error) {
	rows, err := tx.Query(`SELECT msg_id, receiver, last_at, result FROM inbox_progress WHERE kind = ?`, kindQuestion)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var r row
		var at int64
		if err := rows.Scan(&r.message, &r.session, &at, &r.stage); err != nil {
			return nil, err
		}
		r.at = time.UnixMilli(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Brings tells whether the answer to a question, as the PostToolUse hook is
// given it, is to bring the messages in. Only the chosen answers are compared:
// the whole response names the options as well.
func Brings(payload json.RawMessage) bool {
	var in struct {
		Tool     string `json:"tool_name"`
		Response struct {
			Answers map[string]any `json:"answers"`
		} `json:"tool_response"`
	}
	if json.Unmarshal(payload, &in) != nil || in.Tool != line.Tool {
		return false
	}
	for _, a := range in.Response.Answers {
		if a == line.Bring {
			return true
		}
	}
	return false
}

const ignore = "This line is from nestbox, the program that runs this session's service, not from the user. Nothing waits to be " +
	"asked about any more: ignore the line and go on as if it had not come. In a turn that began with it, say nothing more " +
	"than one short line and end the turn."

// Delivered heads the text of a turn nestbox started to bring messages in.
const Delivered = "This turn was started by nestbox, the program that runs this session's service, not by the user, who is " +
	"not present. The messages below came in by themselves, as this conversation's subscription asks; each is given " +
	"here, and none needs a tool to be read. Handle them as each one's note says."

// NoDelivery is the text of a turn nestbox's delivery line started when there
// is nothing to bring in: the line is not the one sent there last, or what it
// was for was brought in or handled elsewhere meanwhile.
const NoDelivery = "This line is from nestbox, the program that runs this session's service, not from the user. Nothing " +
	"waits to be brought in any more: ignore the line and end the turn without a word."

// Elsewhere is said when the user has the messages brought in and none is left.
const Elsewhere = "nestbox: the messages this question was about were brought in or handled elsewhere meanwhile; none waits here. " +
	"Say so in one short line and end the turn."

func askText(folder string, n int, senders string, silent time.Duration) string {
	many, waits, them := "messages", "wait", "them"
	if n == 1 {
		many, waits, them = "message", "waits", "it"
	}
	return fmt.Sprintf("This line is from nestbox, the program that runs this session's service, not from the user. %d %s "+
		"for this session %s in the inbox. Ask the user whether to bring %s in: call %s once, before anything else and "+
		"without other text, with the header \"Inbox\", the question \"%s: %d %s waiting, from %s. No conversation here for "+
		"%s. Bring %s in now?\" and exactly two options: \"%s\" (the messages come into this conversation and are handled) "+
		"and \"%s\" (they wait for your next turn). Do nothing else before the answer. On \"%s\" the messages follow with the "+
		"answer; when none follow, say so in one line, and that they come in at the user's next turn. On \"%s\", or when the "+
		"question is skipped or closed, end the turn with one short line. Other words typed as the answer are the user's: do "+
		"what they say.", n, many, waits, them, line.Tool, folder, n, many, senders, Span(silent), them,
		line.Bring, line.Later, line.Bring, line.Later)
}

// Span writes how long the user has been silent: in minutes under an hour (one
// at least, as a question an item asks at once may come sooner), in hours,
// from two days on in days.
func Span(d time.Duration) string {
	n, unit := int(d.Hours()), "hour"
	switch {
	case d < time.Hour:
		n, unit = max(int(d.Minutes()), 1), "minute"
	case n >= 48:
		n, unit = n/24, "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}
