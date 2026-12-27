// Package history is the sessions history: at every sessions.history_interval
// each active service session whose turns, context use, state or activity,
// title or model changed since its last row gets a row with its stored
// figures, and a session that left active gets one last row with its new
// state. Only the record is read: no transcript, no model call, no usage.
//
// The sessions module declares the history's table, limits and settings and
// gives the History what it asks of the sessions through the functions of its
// Config; the History never imports the module. What the History keeps (the
// last rows, the timer, the times of the looks) belongs to the warden's loop,
// as every handler and timer it sets runs there; the token reader locks
// itself for the workers.
package history

import (
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/tokens"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// schema is the version of the history's reply.
const schema = 1

// Args select rows of the sessions history. AddressOrID names one
// session; Since and Until are a time (RFC 3339 or a date) or a duration
// back from now. Limit 0 is the default for a tool call and no cap for a
// command, whose command line sends its own cut.
type Args struct {
	AddressOrID string `json:"address_or_id,omitempty"`
	Folder      string `json:"folder,omitempty"`
	Since       string `json:"since,omitempty"`
	Until       string `json:"until,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// Record is one row: the session's figures at the look that wrote
// it. Context is null while the session had no model reply; its cache end
// is given only for a row of an active session.
type Record struct {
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

// Recording is the history's settings as a reply states them:
// whether it is on, its interval and how long rows are kept ("off" keeps
// them).
type Recording struct {
	On        bool   `json:"on" doc:"whether rows are written"`
	Interval  string `json:"interval" doc:"how often the active sessions are checked for changes"`
	Retention string `json:"retention" doc:"how long rows are kept; null when they are not deleted" is:"text or null" words:"off="`
}

// Reply is the sessions history, newest first.
type Reply struct {
	Schema    int       `json:"schema" doc:"the version of this answer's form"`
	Host      string    `json:"host" doc:"this host's name"`
	Truncated bool      `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int       `json:"total" doc:"how many rows match, those left out included"`
	Records   []Record  `json:"records" as:"rows" doc:"the rows, newest first"`
	Recording Recording `json:"recording" doc:"the settings of this record"`
}

// Mark is what a row is compared by: a new row is written only when one of
// these differs from the session's last row.
type Mark struct {
	Turns           int
	HasUsed         bool
	Used            int64
	State, Activity string
	Title, Model    string
}

// Row is one row as it is written.
type Row struct {
	At               time.Time
	Session, Address string
	Folder           string
	Mark             Mark
	Window           *int64
	WindowSource     string
	ResponseAt       time.Time
	CacheTTL         time.Duration
}

// Candidate is a service session as one look sees it: its mark, and its row,
// worked out only when the row is written.
type Candidate struct {
	ID   string
	Mark Mark
	Row  func() Row
}

// Looker is what the sessions module shows one look; the module makes one for
// each look, so what it reads for the look (the windows of the folders) is
// read once.
type Looker interface {
	// Live are the live service sessions, with their activity.
	Live() []Candidate
	// Left are the service sessions of the tracked ids that are no longer
	// active and need a last row, with those that ended since the time since
	// without a row. forget are tracked ids that are recorded no more: it is
	// returned also with an error, as what was found before it.
	Left(tx *store.Tx, tracked []string, since time.Time) (left []Candidate, forget []string, err error)
}

// Config is what the module declares and gives.
type Config struct {
	// Active is the state of an active session; Rows is how many rows a
	// tool's reply has without a limit and MaxRows the largest limit it takes.
	Active        string
	Rows, MaxRows int
	// The settings of the history, read when they are needed.
	On        func() bool
	Interval  func() time.Duration
	Retention func() settings.Cap[time.Duration]
	// Look starts one look at now.
	Look func(now time.Time) Looker
	// When reads a time or a duration back from now of a filter; BadArgs
	// answers a call that is wrong in its arguments.
	When    func(s string, now time.Time) (time.Time, error)
	BadArgs func(call *core.Call, format string, a ...any)
}

// History is the sessions history of one module.
type History struct {
	cfg Config
	c   core.Core
	// last holds each session's last row while it is of an active session;
	// timer is the next look, base the time the interval counts from and prev
	// the last look's time. The warden's loop owns them.
	last       map[string]Mark
	timer      *core.Timer
	base, prev time.Time
	// tokens counts for the report of the host; it locks itself, for workers.
	tokens tokens.Reader
}

// New returns the history of a module.
func New(cfg Config) *History { return &History{cfg: cfg} }

// Start reads each session's last row and arms the first look.
func (h *History) Start(c core.Core) {
	h.c = c
	h.last, h.timer = map[string]Mark{}, nil
	h.base, h.prev = clock.Calendar(h.c.Now()), h.c.Now()
	err := h.c.Tx(func(tx *store.Tx) error { return h.lastRows(tx, h.last) })
	if err != nil {
		h.c.Log().WarnErr("sessions.history", logx.Code(err, "db_read"), "the sessions history could not be read")
	}
	h.c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { h.arm() }))
	h.c.On(core.OnNotify(core.NotifySweep, core.Act, h.sweep))
	h.arm()
}

// lastRows reads the last row of each session whose last row is of an active
// session: those are compared at the next look, and one that is no longer
// active then gets its last row.
func (h *History) lastRows(tx *store.Tx, into map[string]Mark) error {
	rows, err := tx.Query(`SELECT h.session, h.turns, h.used, h.state, h.activity, h.title, h.model
		FROM sessions_history h JOIN (SELECT session, MAX(id) AS id FROM sessions_history GROUP BY session) l
		ON h.id = l.id WHERE h.state = ?`, h.cfg.Active)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var mk Mark
		var used sql.NullInt64
		if err := rows.Scan(&id, &mk.Turns, &used, &mk.State, &mk.Activity, &mk.Title, &mk.Model); err != nil {
			return err
		}
		mk.HasUsed, mk.Used = used.Valid, used.Int64
		into[id] = mk
	}
	return rows.Err()
}

// interval is the time between two looks.
func (h *History) interval() time.Duration {
	return max(h.cfg.Interval(), time.Minute)
}

// arm sets the timer of the next look from the settings and the time of the
// last one.
func (h *History) arm() {
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	if !h.cfg.On() {
		return
	}
	h.timer = h.c.At(h.base.Add(h.interval()), core.Observe, "sessions_history", h.tick)
}

func (h *History) tick() {
	h.timer = nil
	h.base = clock.Calendar(h.c.Now())
	if h.cfg.On() {
		h.record()
	}
	h.arm()
}

// record is one look: a row for each active service session whose figures
// changed, and a last row for each that left active since.
func (h *History) record() {
	now := h.c.Now()
	look := h.cfg.Look(now)
	var rows []Row
	for _, cd := range look.Live() {
		if last, ok := h.last[cd.ID]; ok && last == cd.Mark {
			continue
		}
		rows = append(rows, cd.Row())
	}
	err := h.c.Tx(func(tx *store.Tx) error {
		tracked := make([]string, 0, len(h.last))
		for id := range h.last {
			tracked = append(tracked, id)
		}
		left, forget, err := look.Left(tx, tracked, h.prev)
		for _, id := range forget {
			delete(h.last, id)
		}
		if err != nil {
			return err
		}
		for _, cd := range left {
			rows = append(rows, cd.Row())
		}
		slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Address+a.Session, b.Address+b.Session) })
		for _, r := range rows {
			if err := insertRow(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.c.Log().WarnErr("sessions.history", logx.Code(err, "db_write"), "the sessions history could not be written")
		return
	}
	for _, r := range rows {
		if r.Mark.State == h.cfg.Active {
			h.last[r.Session] = r.Mark
		} else {
			delete(h.last, r.Session)
		}
	}
	h.prev = now
}

func insertRow(tx *store.Tx, r Row) error {
	var used, window, responseAt any
	if r.Mark.HasUsed {
		used = r.Mark.Used
	}
	if r.Window != nil {
		window = *r.Window
	}
	responseAt = int64(0)
	if !r.ResponseAt.IsZero() {
		responseAt = r.ResponseAt.UnixMilli()
	}
	_, err := tx.Exec(`INSERT INTO sessions_history (at, session, address, folder, title, state, activity, turns, model,
		used, window, window_source, response_at, cache_ttl) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.At.UnixMilli(), r.Session, r.Address, r.Folder, r.Mark.Title, r.Mark.State, r.Mark.Activity, r.Mark.Turns,
		r.Mark.Model, used, window, r.WindowSource, responseAt, int64(r.CacheTTL/time.Second))
	return err
}

// sweep deletes the rows older than sessions.history_retention in the
// pass of the log sweep that sent the notification; nothing is deleted while
// the retention is off.
func (h *History) sweep(data any) {
	s, ok := data.(core.Sweep)
	ret := h.cfg.Retention()
	if !ok || ret.Off {
		return
	}
	err := h.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions_history WHERE at < ?`, s.At.Add(-ret.V).UnixMilli())
		return err
	})
	if err != nil {
		h.c.Log().WarnErr("sessions.sweep", logx.Code(err, "db_write"), "old sessions history rows could not be deleted")
	}
}

// recording is the history's settings as a reply states them.
func (h *History) recording() Recording {
	r := Recording{On: h.cfg.On(), Interval: textfmt.Duration(h.interval()), Retention: "off"}
	if ret := h.cfg.Retention(); !ret.Off {
		r.Retention = textfmt.Duration(ret.V)
	}
	return r
}

// Answer answers the sessions history.
func (h *History) Answer(call *core.Call) {
	var a Args
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now := h.c.Now()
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
		t, err := h.cfg.When(f.value, now)
		if err != nil {
			h.cfg.BadArgs(call, "%s: %v", f.name, err)
			return
		}
		where, args = append(where, f.cond), append(args, t.UnixMilli())
	}
	// A session's tool call is cut at the default; a command's limit is the
	// cut its command line sends (0: every row).
	limit := a.Limit
	switch {
	case limit == 0 && call.Tool != "":
		limit = h.cfg.Rows
	case limit < 0 || call.Tool != "" && limit > h.cfg.MaxRows:
		h.cfg.BadArgs(call, "limit: must be from 1 to %d", h.cfg.MaxRows)
		return
	}
	rep := Reply{Schema: schema, Host: h.c.Host(), Records: []Record{}, Recording: h.recording()}
	cond := strings.Join(where, " AND ")
	err := h.c.Tx(func(tx *store.Tx) error {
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
			rec, err := scanRecord(rows)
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
		call.Reply(h.text(rep))
		return
	}
	call.Reply(rep)
}

func scanRecord(sc interface{ Scan(...any) error }) (Record, error) {
	var r Record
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
		r.Context = u.WithCache(time.Duration(ttl) * time.Second)
	}
	return r, nil
}

// text is the history as a session's tool call gets it: whether it
// is kept, a table of the rows, and a line when more match than are shown.
func (h *History) text(r Reply) string {
	var b strings.Builder
	out := textfmt.New(&b, textfmt.Plain, 0)
	out.Line(0, 0, recordingLine(r.Recording))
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
			context = ContextText(c)
		}
		if c := rec.Context; c != nil && c.CacheUntil != nil {
			cache = leftAt(c.CacheUntil.Sub(rec.ReadAt))
		}
		rows[i] = []string{rec.ReadAt.Local().Format("2006-01-02 15:04"), orDash(rec.Address), rec.ID, state,
			orDash(rec.Model), context, cache, orDash(rec.Title)}
	}
	out.Grid([]string{"READ AT", "ADDRESS", "ID", "STATE", "MODEL", "CONTEXT", "CACHE", "TITLE"}, rows)
	if r.Truncated {
		out.Line(0, 0, fmt.Sprintf("... %d more (raise limit, up to %d)", r.Total-len(r.Records), h.cfg.MaxRows))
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

// recordingLine says whether the history is kept, as the reply's
// recording member does.
func recordingLine(r Recording) string {
	if !r.On {
		return "Recording is off."
	}
	return fmt.Sprintf("Recording is on (every %s, kept %s).", r.Interval, r.Retention)
}

// ContextUse is a session's context at its last model reply. The window
// is null with the source "unknown" when the model is not in the table.
type ContextUse struct {
	UsedTokens   int64     `json:"used_tokens" doc:"the tokens in use at the last reply"`
	WindowTokens *int64    `json:"window_tokens" doc:"the size of the window it is compacted at; null when not known"`
	WindowSource string    `json:"window_source" doc:"where that size comes from: env, model_setting, setting, default, raised or unknown"`
	Percent      *float64  `json:"percent" doc:"used_tokens as a percentage of the window; above 100 when more is in use than the window set"`
	ResponseAt   time.Time `json:"response_at" doc:"when the last reply came"`
	// CacheUntil is when the prompt cache runs out, estimated from the
	// local records: the last reply's time and the lifetime in use
	// (CacheTTL, in seconds). Null when the lifetime is unknown or the
	// session is not active.
	CacheUntil *time.Time `json:"cache_until" as:"cache_expires_at" doc:"when the prompt cache runs out, estimated"`
	CacheTTL   *int64     `json:"cache_ttl" as:"cache_ttl_seconds" doc:"the cache's lifetime in seconds"`
}

// ContextText is the context as the sessions tables write it: the tokens in
// use and, when the window is known, their share of it (102k (51.1%)).
func ContextText(u *ContextUse) string {
	s := textfmt.Count(u.UsedTokens)
	if u.Percent != nil {
		s += " (" + strconv.FormatFloat(*u.Percent, 'f', -1, 64) + "%)"
	}
	return s
}

// WithCache adds the cache's end for a lifetime ttl; 0 leaves it unknown.
func (u *ContextUse) WithCache(ttl time.Duration) *ContextUse {
	if ttl > 0 {
		until, secs := u.ResponseAt.Add(ttl), int64(ttl/time.Second)
		u.CacheUntil, u.CacheTTL = &until, &secs
	}
	return u
}
