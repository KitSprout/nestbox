package sessions

// The sessions history: at every sessions.history_interval each active
// service session whose turns, context use, state or activity, title or
// model changed since its last row gets a row with its stored figures, and a
// session that left active gets one last row with its new state. Only the
// record is read: no transcript, no model call, no usage.

import (
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// historySchema is the version of the history's reply.
const historySchema = 1

// HistoryArgs select rows of the sessions history. AddressOrID names one
// session; Since and Until are a time (RFC 3339 or a date) or a duration
// back from now. Limit 0 is the default for a tool call and no cap for a
// command, whose command line sends its own cut.
type HistoryArgs struct {
	AddressOrID string `json:"address_or_id,omitempty"`
	Folder      string `json:"folder,omitempty"`
	Since       string `json:"since,omitempty"`
	Until       string `json:"until,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// HistoryRecord is one row: the session's figures at the look that wrote
// it. Context is null while the session had no model reply; its cache end
// is given only for a row of an active session.
type HistoryRecord struct {
	ReadAt   time.Time   `json:"read_at" doc:"when the row was written"`
	ID       string      `json:"id" doc:"the session's id"`
	Address  *string     `json:"address" doc:"its address"`
	Title    *string     `json:"title" doc:"its title"`
	Folder   string      `json:"folder" doc:"its folder's short name"`
	State    string      `json:"state" doc:"as in nestbox sessions"`
	Activity string      `json:"activity" doc:"as in nestbox sessions" words:"turn=working"`
	Turns    int         `json:"turns" doc:"how many turns it had had"`
	Model    *string     `json:"model" doc:"the model of its last reply"`
	Context  *ContextUse `json:"context" doc:"its context use then"`
}

// HistoryRecording is the history's settings as a reply states them:
// whether it is on, its interval and how long rows are kept ("off" keeps
// them).
type HistoryRecording struct {
	On        bool   `json:"on" doc:"whether rows are written"`
	Interval  string `json:"interval" doc:"how often the active sessions are checked for changes"`
	Retention string `json:"retention" doc:"how long rows are kept; null when they are not deleted" is:"text or null" words:"off="`
}

// HistoryReply is the sessions history, newest first.
type HistoryReply struct {
	Schema    int              `json:"schema" doc:"the version of this answer's form"`
	Host      string           `json:"host" doc:"this host's name"`
	Truncated bool             `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int              `json:"total" doc:"how many rows match, those left out included"`
	Records   []HistoryRecord  `json:"records" as:"rows" doc:"the rows, newest first"`
	Recording HistoryRecording `json:"recording" doc:"the settings of this record"`
}

// histMark is what a row is compared by: a new row is written only when
// one of these differs from the session's last row.
type histMark struct {
	turns           int
	hasUsed         bool
	used            int64
	state, activity string
	title, model    string
}

// histRow is one row as it is written.
type histRow struct {
	at               time.Time
	session, address string
	folder           string
	mark             histMark
	window           *int64
	windowSource     string
	responseAt       time.Time
	cacheTTL         time.Duration
}

// startHistory reads each session's last row and arms the first look.
func (m *Module) startHistory() {
	m.histLast, m.histTimer = map[string]histMark{}, nil
	m.histBase, m.histPrev = clock.Calendar(m.c.Now()), m.c.Now()
	err := m.c.Tx(func(tx *store.Tx) error { return lastHistoryRows(tx, m.histLast) })
	if err != nil {
		m.c.Log().WarnErr("sessions.history", logx.Code(err, "db_read"), "the sessions history could not be read")
	}
	m.c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { m.armHistory() }))
	m.c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweepHistory))
	m.armHistory()
}

// lastHistoryRows reads the last row of each session whose last row is of
// an active session: those are compared at the next look, and one that is
// no longer active then gets its last row.
func lastHistoryRows(tx *store.Tx, into map[string]histMark) error {
	rows, err := tx.Query(`SELECT h.session, h.turns, h.used, h.state, h.activity, h.title, h.model
		FROM sessions_history h JOIN (SELECT session, MAX(id) AS id FROM sessions_history GROUP BY session) l
		ON h.id = l.id WHERE h.state = ?`, stateActive)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var mk histMark
		var used sql.NullInt64
		if err := rows.Scan(&id, &mk.turns, &used, &mk.state, &mk.activity, &mk.title, &mk.model); err != nil {
			return err
		}
		mk.hasUsed, mk.used = used.Valid, used.Int64
		into[id] = mk
	}
	return rows.Err()
}

// historyInterval is the time between two looks.
func (m *Module) historyInterval() time.Duration {
	return max(keyHistoryInterval.Get(m.c.Settings()), time.Minute)
}

// armHistory sets the timer of the next look from the settings and the time
// of the last one.
func (m *Module) armHistory() {
	if m.histTimer != nil {
		m.histTimer.Stop()
		m.histTimer = nil
	}
	if !keyHistory.Get(m.c.Settings()) {
		return
	}
	m.histTimer = m.c.At(m.histBase.Add(m.historyInterval()), core.Observe, "sessions_history", m.historyTick)
}

func (m *Module) historyTick() {
	m.histTimer = nil
	m.histBase = clock.Calendar(m.c.Now())
	if keyHistory.Get(m.c.Settings()) {
		m.recordHistory()
	}
	m.armHistory()
}

// markOf is what a session's row would be compared by now.
func markOf(cv *session, activity string) histMark {
	mk := histMark{turns: cv.tr.Turns, state: cv.state, activity: activity, title: cv.title}
	if r := cv.tr.Context; r != nil {
		mk.hasUsed, mk.used, mk.model = true, r.Used, r.Model
	}
	return mk
}

// rowOf is a session's row at now; the window is the one in effect now.
func (m *Module) rowOf(cv *session, mk histMark, now time.Time, confs windowConfs) histRow {
	r := histRow{at: now, session: cv.id, address: cv.address, folder: cv.folder, mark: mk}
	if c := cv.tr.Context; c != nil {
		u := contextUse(m.confOf(confs, cv.folder), c.Model, c.Used, c.At)
		r.window, r.windowSource, r.responseAt = u.WindowTokens, u.WindowSource, c.At
		if cv.state == stateActive {
			r.cacheTTL = c.TTL
		}
	}
	return r
}

// recordHistory is one look: a row for each active service session whose
// figures changed, and a last row for each that left active since.
func (m *Module) recordHistory() {
	now := m.c.Now()
	confs := windowConfs{}
	var rows []histRow
	for _, cv := range m.sessions {
		if cv.kind != kindService {
			continue
		}
		mk := markOf(cv, m.activity(cv))
		if last, ok := m.histLast[cv.id]; ok && last == mk {
			continue
		}
		rows = append(rows, m.rowOf(cv, mk, now, confs))
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		left, err := m.leftActive(tx)
		if err != nil {
			return err
		}
		for _, cv := range left {
			rows = append(rows, m.rowOf(cv, markOf(cv, ""), now, confs))
		}
		slices.SortFunc(rows, func(a, b histRow) int { return strings.Compare(a.address+a.session, b.address+b.session) })
		for _, r := range rows {
			if err := insertHistoryRow(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.history", logx.Code(err, "db_write"), "the sessions history could not be written")
		return
	}
	for _, r := range rows {
		if r.mark.state == stateActive {
			m.histLast[r.session] = r.mark
		} else {
			delete(m.histLast, r.session)
		}
	}
	m.histPrev = now
}

// leftActive are the service sessions that are no longer active and need a
// last row: those whose last row is of an active session, and those that
// ended since the last look without a row.
func (m *Module) leftActive(tx *store.Tx) ([]*session, error) {
	var out []*session
	seen := map[string]bool{}
	for id := range m.histLast {
		if m.sessions[id] != nil {
			continue
		}
		cv, err := loadSession(tx, id)
		if err != nil {
			return nil, err
		}
		seen[id] = true
		if cv == nil || cv.state == stateActive {
			// Not recorded any more, or active but not live (a session the
			// warden has not taken up): nothing to write.
			if cv == nil {
				delete(m.histLast, id)
			}
			continue
		}
		out = append(out, cv)
	}
	rows, err := tx.Query(`SELECT `+sessionColumns+` FROM sessions WHERE kind = ? AND state <> ? AND ended >= ?`,
		kindService, stateActive, m.histPrev.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		cv, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		if !seen[cv.id] && m.sessions[cv.id] == nil {
			out = append(out, cv)
		}
	}
	return out, rows.Err()
}

func insertHistoryRow(tx *store.Tx, r histRow) error {
	var used, window, responseAt any
	if r.mark.hasUsed {
		used = r.mark.used
	}
	if r.window != nil {
		window = *r.window
	}
	responseAt = int64(0)
	if !r.responseAt.IsZero() {
		responseAt = r.responseAt.UnixMilli()
	}
	_, err := tx.Exec(`INSERT INTO sessions_history (at, session, address, folder, title, state, activity, turns, model,
		used, window, window_source, response_at, cache_ttl) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.at.UnixMilli(), r.session, r.address, r.folder, r.mark.title, r.mark.state, r.mark.activity, r.mark.turns,
		r.mark.model, used, window, r.windowSource, responseAt, int64(r.cacheTTL/time.Second))
	return err
}

// sweepHistory deletes the rows older than sessions.history_retention in the
// pass of the log sweep that sent the notification; nothing is deleted while
// the retention is off.
func (m *Module) sweepHistory(data any) {
	s, ok := data.(core.Sweep)
	ret := keyHistoryRetention.Get(m.c.Settings())
	if !ok || ret.Off {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions_history WHERE at < ?`, s.At.Add(-ret.V).UnixMilli())
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.sweep", logx.Code(err, "db_write"), "old sessions history rows could not be deleted")
	}
}

// historyRecording is the history's settings as a reply states them.
func (m *Module) historyRecording() HistoryRecording {
	s := m.c.Settings()
	r := HistoryRecording{On: keyHistory.Get(s), Interval: textfmt.Duration(m.historyInterval()), Retention: "off"}
	if ret := keyHistoryRetention.Get(s); !ret.Off {
		r.Retention = textfmt.Duration(ret.V)
	}
	return r
}

// history answers the sessions history.
func (m *Module) history(call *core.Call) {
	var a HistoryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now := m.c.Now()
	where, args := []string{"1 = 1"}, []any{}
	if a.AddressOrID != "" {
		where, args = append(where, "(session = ? OR address = ?)"), append(args, a.AddressOrID, a.AddressOrID)
	}
	if a.Folder != "" {
		where, args = append(where, "folder = ?"), append(args, a.Folder)
	}
	for _, f := range []struct {
		name, value, cond string
	}{{"since", a.Since, "at >= ?"}, {"until", a.Until, "at <= ?"}} {
		if f.value == "" {
			continue
		}
		t, err := when(f.value, now)
		if err != nil {
			badArgs(call, "%s: %v", f.name, err)
			return
		}
		where, args = append(where, f.cond), append(args, t.UnixMilli())
	}
	// A session's tool call is cut at the default; a command's limit is the
	// cut its command line sends (0: every row).
	limit := a.Limit
	switch {
	case limit == 0 && call.Tool != "":
		limit = historyRows
	case limit < 0 || call.Tool != "" && limit > historyMaxRows:
		badArgs(call, "limit: must be from 1 to %d", historyMaxRows)
		return
	}
	rep := HistoryReply{Schema: historySchema, Host: m.c.Host(), Records: []HistoryRecord{}, Recording: m.historyRecording()}
	cond := strings.Join(where, " AND ")
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := tx.QueryRow(`SELECT count(*) FROM sessions_history WHERE `+cond, args...).Scan(&rep.Total); err != nil {
			return err
		}
		q, qargs := `SELECT at, session, address, folder, title, state, activity, turns, model, used, window, window_source,
			response_at, cache_ttl FROM sessions_history WHERE `+cond+` ORDER BY at DESC, address ASC, id DESC`, args
		if limit > 0 {
			q, qargs = q+` LIMIT ?`, append(slices.Clone(args), limit)
		}
		rows, err := tx.Query(q, qargs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			rec, err := scanHistoryRecord(rows)
			if err != nil {
				return err
			}
			rep.Records = append(rep.Records, rec)
		}
		return rows.Err()
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	rep.Truncated = rep.Total > len(rep.Records)
	if call.Tool != "" {
		call.Reply(historyText(rep))
		return
	}
	call.Reply(rep)
}

func scanHistoryRecord(sc interface{ Scan(...any) error }) (HistoryRecord, error) {
	var r HistoryRecord
	var at, responseAt, ttl int64
	var address, title, model, source string
	var used, window sql.NullInt64
	if err := sc.Scan(&at, &r.ID, &address, &r.Folder, &title, &r.State, &r.Activity, &r.Turns, &model, &used, &window,
		&source, &responseAt, &ttl); err != nil {
		return r, err
	}
	r.ReadAt = time.UnixMilli(at).UTC()
	null := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	r.Address, r.Title, r.Model = null(address), null(title), null(model)
	if used.Valid {
		u := &ContextUse{UsedTokens: used.Int64, WindowSource: source, ResponseAt: time.UnixMilli(responseAt).UTC()}
		if window.Valid && window.Int64 > 0 {
			w := window.Int64
			p := math.Round(float64(used.Int64)*1000/float64(w)) / 10
			u.WindowTokens, u.Percent = &w, &p
		}
		r.Context = u.withCache(time.Duration(ttl) * time.Second)
	}
	return r, nil
}

// historyText is the history as a session's tool call gets it: whether it
// is kept, a table of the rows, and a line when more match than are shown.
func historyText(r HistoryReply) string {
	var b strings.Builder
	out := textfmt.New(&b, textfmt.Plain, 0)
	out.Line(0, 0, historyRecordingLine(r.Recording))
	if len(r.Records) == 0 {
		out.Line(0, 0, "No sessions history matches.")
		return b.String()
	}
	rows := make([][]string, len(r.Records))
	for i, rec := range r.Records {
		state := rec.State
		if rec.Activity != "" {
			state = rec.Activity
		}
		context, cache := "-", "-"
		if c := rec.Context; c != nil {
			context = contextText(c)
		}
		if c := rec.Context; c != nil && c.CacheUntil != nil {
			cache = leftAt(c.CacheUntil.Sub(rec.ReadAt))
		}
		rows[i] = []string{rec.ReadAt.Local().Format("2006-01-02 15:04"), orDash(rec.Address), rec.ID, state,
			orDash(rec.Model), context, cache, orDash(rec.Title)}
	}
	out.Grid([]string{"READ AT", "ADDRESS", "ID", "STATE", "MODEL", "CONTEXT", "CACHE", "TITLE"}, rows)
	if r.Truncated {
		out.Line(0, 0, fmt.Sprintf("... %d more (raise limit, up to %d)", r.Total-len(r.Records), historyMaxRows))
	}
	return b.String()
}

// leftAt is the time a cache had left, in its largest whole unit, or cold.
func leftAt(d time.Duration) string {
	switch {
	case d < time.Second:
		return "cold"
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%dh", d/time.Hour)
}

func orDash(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// historyRecordingLine says whether the history is kept, as the reply's
// recording member does.
func historyRecordingLine(r HistoryRecording) string {
	if !r.On {
		return "Recording is off."
	}
	return fmt.Sprintf("Recording is on (every %s, kept %s).", r.Interval, r.Retention)
}
