package online

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// The daily record keeps, for each enabled folder and local day, the number
// of restarts and the Claude Code versions the folder ran. How long it was not
// online, and how long nobody watched, is not kept: a query works it out from
// the state record. The rows are brought up to date at every change of what
// they or the state record hold, every dailyFlushInterval, and at local
// midnight. A stretch longer than unseenAfter between two looks is time the
// warden or the host was not running.

// Fixed values of the daily record.
const (
	// dailyFlushInterval is how often every folder is looked at, and the time
	// of the look written to its row.
	dailyFlushInterval = time.Minute
	// unseenAfter is the longest stretch between two looks that still counts
	// as time the warden watched.
	//
	//nestbox:fixed daily_unobserved_gap
	unseenAfter = 3 * time.Minute
	// historySchema is the version of the query's reply.
	historySchema = 1
)

// OpHistory is the query of the daily record; ToolHistory is its
// session tool.
const (
	OpHistory   = "folders_history"
	ToolHistory = "folders_history"
)

// HistoryArgs select rows. Since and Until are a time (RFC 3339 or a date)
// or a duration back from now; a row is in when its day overlaps the range.
// Limit nil is the default number of rows; 0 is no cap (a command only; a
// tool call takes 1 to the largest).
type HistoryArgs struct {
	Folder string `json:"folder,omitempty"`
	Since  string `json:"since,omitempty"`
	Until  string `json:"until,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

// HistoryReply is the daily record, newest day first.
type HistoryReply struct {
	Schema    int       `json:"schema" doc:"the version of this answer's form"`
	Host      string    `json:"host" doc:"this host's name"`
	Truncated bool      `json:"truncated" doc:"whether rows were left out at the limit"`
	Total     int       `json:"total" doc:"how many rows match, those left out included"`
	Recording Recording `json:"recording" doc:"the settings of this record"`
	Days      []DayRow  `json:"days" as:"rows" doc:"the rows, newest day first"`
}

// Recording is the record's settings: whether it is on and how long rows are
// kept ("off" keeps them).
type Recording struct {
	On        bool   `json:"on" doc:"whether the record is kept"`
	Retention string `json:"retention" doc:"how long rows are kept; null when they are not deleted" is:"text or null" words:"off="`
}

// DayRow is one folder's day. Unplanned restarts are those of a service that
// ended by itself (exited) or was restarted for being unreachable (offline),
// but not after a run Claude Code refused for now as already served.
type DayRow struct {
	Folder            string   `json:"folder" doc:"the folder's short name"`
	Day               string   `json:"day" doc:"the day in the host's time zone, as 2026-12-31"`
	Restarts          int      `json:"restarts" doc:"the service's restarts"`
	UnplannedRestarts int      `json:"unplanned_restarts" doc:"those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted"`
	OfflineSeconds    int64    `json:"offline_seconds" doc:"the time not online"`
	UnobservedSeconds int64    `json:"unobserved_seconds" doc:"the time nestbox or the host was not running, or the record was off, not in offline_seconds"`
	Versions          []string `json:"versions" doc:"the Claude Code versions that ran"`
}

// WithLocation sets the time zone whose midnight ends a day; the default is
// the host's local zone.
func WithLocation(loc *time.Location) Option {
	return func(m *Module) { m.loc = loc }
}

func (m *Module) location() *time.Location {
	if m.loc != nil {
		return m.loc
	}
	return time.Local
}

// daySpan is one local day: its name and bounds.
type daySpan struct {
	Day        string
	Start, End time.Time
}

// startOfDay is the first instant of a local day. In the few zones whose
// clocks jump at midnight the day has no 00:00 and Go resolves it to an hour
// before the day; the day then starts at 01:00.
func startOfDay(year int, month time.Month, day int, loc *time.Location) time.Time {
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	want := time.Date(year, month, day, 12, 0, 0, 0, loc).Day()
	if start.Day() != want || start.Hour() != 0 {
		start = time.Date(year, month, day, 1, 0, 0, 0, loc)
	}
	return start
}

// nextMidnight is the first local midnight after t.
func nextMidnight(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return startOfDay(t.Year(), t.Month(), t.Day()+1, loc)
}

// dayOf is the whole local day holding t.
func dayOf(t time.Time, loc *time.Location) daySpan {
	t = t.In(loc)
	start := startOfDay(t.Year(), t.Month(), t.Day(), loc)
	return daySpan{Day: start.Format("2006-01-02"), Start: start, End: nextMidnight(t, loc)}
}

// daySpans are the local days that from..to touches. A day's length follows
// the clock changes: 23 or 25 hours on the days zones change by an hour.
func daySpans(from, to time.Time, loc *time.Location) []daySpan {
	var out []daySpan
	for t := from; t.Before(to); {
		d := dayOf(t, loc)
		if !d.End.After(t) {
			break // whatever the zone data says, every day moves forward
		}
		out = append(out, d)
		t = d.End
	}
	return out
}

// unplannedRestart tells whether a restart of this reason was the service's
// own doing or a repair, not a change nestbox or the user chose.
func unplannedRestart(reason string) bool { return reason == restartExited || reason == restartOffline }

// dayTrack is what the record knows about one folder between two looks.
type dayTrack struct {
	open    bool      // last and en are known
	last    time.Time // the last look
	en      bool
	version string
	gapFrom time.Time // an earlier warden's last look, until this warden's first
	kept    stateKept // the state record's last row
	gone    bool      // with the record off: the folder was not listed at the last look
}

func (m *Module) track(folder string) *dayTrack {
	t := m.day[folder]
	if t == nil {
		t = &dayTrack{}
		m.day[folder] = t
	}
	return t
}

func (m *Module) recording() bool { return keyHistory.Get(m.c.Settings()) }

// startDaily reads where an earlier warden stopped looking and arms the
// timers of the record.
func (m *Module) startDaily() {
	m.day = map[string]*dayTrack{}
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder, MAX(flushed_at) FROM online_daily WHERE flushed_at > 0 GROUP BY folder`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var folder string
			var at int64
			if err := rows.Scan(&folder, &at); err != nil {
				return err
			}
			m.track(folder).gapFrom = time.UnixMilli(at)
			if t := time.UnixMilli(at); t.After(m.lookedTo) {
				m.lookedTo = t
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return m.loadStates(tx)
	})
	if err != nil {
		m.c.Log().WarnErr("online.daily", logx.Code(err, "db_read"), "the daily record could not be read")
	}
	changed := func(ch facts.Change) { m.settleIfChanged(ch.Service.Name) }
	m.c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Observe, changed))
	m.c.On(core.OnFact(facts.FactEnabled, core.Observe, func(ch facts.Change) { m.settleIfChanged(ch.Key) }))
	m.c.On(core.OnService(facts.FactClaudeVersion, decl.JudgedOnline, core.Observe, changed))
	m.c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) { m.settleAll() }))
	m.c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweepDaily))
	m.c.At(m.c.Now().Add(dailyFlushInterval), core.Observe, "online.daily", m.dailyTick)
	m.c.At(nextMidnight(m.c.Now(), m.location()), core.Observe, "online.day", m.dayTick)
}

func (m *Module) dailyTick() {
	defer m.c.At(m.c.Now().Add(dailyFlushInterval), core.Observe, "online.daily", m.dailyTick)
	m.settleAll()
}

// dayTick runs at each local midnight: the old day is closed with its last
// moments and the new day gets its rows.
func (m *Module) dayTick() {
	defer m.c.At(nextMidnight(m.c.Now(), m.location()), core.Observe, "online.day", m.dayTick)
	m.settleAll()
}

// settleAll brings every folder's rows up to now.
func (m *Module) settleAll() {
	seen := map[string]bool{}
	for _, folder := range m.c.Facts().Folders() {
		seen[folder] = true
		m.settle(folder)
	}
	for folder, t := range m.day {
		if seen[folder] {
			continue
		}
		m.settle(folder)
		if !t.en && t.gapFrom.IsZero() && (t.kept.State == "" || t.kept.State == stateRemoved) {
			delete(m.day, folder) // closed and gone: nothing left to look at
		}
	}
}

// look is what the facts say about a folder now.
func (m *Module) look(folder string) (en bool, version string) {
	en, _ = m.c.Facts().Enabled(folder)
	return en, m.c.Facts().ClaudeVersion(ipc.Folder(folder))
}

// settleIfChanged looks at the folder when what the records hold changed; a
// fact written again with the same meaning costs nothing.
func (m *Module) settleIfChanged(folder string) {
	t := m.track(folder)
	en, version := m.look(folder)
	if s := m.stateNow(folder, t); t.open && recordingOn(m) && t.en == en && t.version == version &&
		(s == t.kept || s.State == "") {
		return
	}
	m.settle(folder)
}

func recordingOn(m *Module) bool { return m.recording() }

// delta is what is added to one day's row.
type delta struct {
	restarts, unplanned int
	version             string
	flushed             time.Time
}

// settle is one look at the folder: the days since the last one, in which it
// was not disabled throughout, have their rows, and the state record has the
// folder's state now.
func (m *Module) settle(folder string) {
	now := clock.Calendar(m.c.Now()) // so that a sleep of the host is a time nobody looked
	loc := m.location()
	t := m.track(folder)
	en, version := m.look(folder)
	srv, _ := m.c.Servers().State(folder)
	running := srv.State == ipc.StateRunning
	if !m.recording() {
		if t.open || !t.gapFrom.IsZero() || t.kept.State != "" && t.kept.State != stateUnobserved && t.kept.State != stateRemoved {
			m.closeRows(folder, t)
		}
		// A folder that left the list meanwhile ends its record too; at the
		// second look, since just after a start the list may not be read yet.
		_, known := m.c.Facts().Enabled(folder)
		if off := (stateKept{State: stateRemoved}); !known && t.gone && t.kept.State != "" && t.kept != off {
			m.endStates(folder, t, off, m.c.Now())
		}
		*t = dayTrack{kept: t.kept, gone: !known}
		return
	}
	from := t.gapFrom
	if t.open && t.en {
		from = t.last
	}
	today := dayOf(now, loc)
	var days []daySpan
	if !from.IsZero() {
		days = daySpans(from, now, loc)
	}
	closing := !en && (t.open && t.en || !t.gapFrom.IsZero())
	kept := t.kept
	changes := stateRows(kept, m.stateNow(folder, t), m.lastLook(t), now)
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := writeStates(tx, folder, changes); err != nil {
			return err
		}
		for _, d := range days {
			if en && d.Day == today.Day {
				continue // written below
			}
			if err := addToDay(tx, folder, d, delta{}); err != nil {
				return err
			}
		}
		if en {
			ran := version
			if !running {
				ran = "" // the day lists the versions its service ran
			}
			return addToDay(tx, folder, today, delta{version: ran, flushed: now})
		}
		if closing {
			return closeFolderRows(tx, folder)
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("online.daily", logx.Code(err, "db_write"), "the daily record could not be written",
			"folder", folder)
		return
	}
	if n := len(changes); n > 0 {
		kept = changes[n-1].stateKept
	}
	*t = dayTrack{open: true, last: now, en: en, version: version, kept: kept}
}

// lastLook is when the folder was last looked at, by an earlier warden when
// this one has not yet; zero when nobody did.
func (m *Module) lastLook(t *dayTrack) time.Time {
	switch {
	case t.open:
		return t.last
	case !t.gapFrom.IsZero():
		return t.gapFrom
	}
	return m.lookedTo // a disabled folder has no time of its own
}

// countRestart adds one restart to the day it happened in; refused says that
// Claude Code refused the run before it as already served.
func (m *Module) countRestart(folder, reason string, refused bool) {
	if !m.recording() {
		return
	}
	m.settle(folder)
	if !m.track(folder).en {
		return
	}
	now := m.c.Now()
	d := delta{restarts: 1}
	if unplannedRestart(reason) && !refused {
		d.unplanned = 1
	}
	err := m.c.Tx(func(tx *store.Tx) error { return addToDay(tx, folder, dayOf(now, m.location()), d) })
	if err != nil {
		m.c.Log().WarnErr("online.daily", logx.Code(err, "db_write"), "a restart could not be recorded", "folder", folder)
	}
}

// closeRows ends the folder's records when they are turned off: from now on
// nobody watches, or from the last look when that is long ago.
func (m *Module) closeRows(folder string, t *dayTrack) {
	if off := (stateKept{State: stateUnobserved}); t.kept.State != "" && t.kept != off {
		at := m.c.Now()
		if last := m.lastLook(t); !last.IsZero() && at.Sub(last) > unseenAfter {
			at = last
		}
		m.endStates(folder, t, off, at)
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return closeFolderRows(tx, folder) }); err != nil {
		m.c.Log().WarnErr("online.daily", logx.Code(err, "db_write"), "the daily record could not be closed", "folder", folder)
	}
}

// endStates writes the last row of a folder's state record for now, which
// begins at the time given.
func (m *Module) endStates(folder string, t *dayTrack, s stateKept, at time.Time) {
	err := m.c.Tx(func(tx *store.Tx) error { return writeStates(tx, folder, []stateChange{{at, s}}) })
	if err != nil {
		m.c.Log().WarnErr("online.states", logx.Code(err, "db_write"), "the state record could not be written", "folder", folder)
		return
	}
	t.kept = s
}

func closeFolderRows(tx *store.Tx, folder string) error {
	_, err := tx.Exec(`UPDATE online_daily SET flushed_at = 0 WHERE folder = ? AND flushed_at > 0`, folder)
	return err
}

// addToDay adds d to the folder's row of the day, making the row. The row's day
// ends as the host's time zone now has it.
func addToDay(tx *store.Tx, folder string, s daySpan, d delta) error {
	var versions string
	start, end, had := s.Start.UnixMilli(), s.End.UnixMilli(), int64(0)
	err := tx.QueryRow(`SELECT versions, day_start, day_end FROM online_daily WHERE folder = ? AND day = ?`, folder, s.Day).
		Scan(&versions, &start, &had)
	list := []string{}
	if err == nil {
		_ = json.Unmarshal([]byte(versions), &list)
	}
	if d.version != "" && !slices.Contains(list, d.version) {
		list = append(list, d.version)
		slices.Sort(list)
	}
	b, _ := json.Marshal(list)
	var flushed int64
	if !d.flushed.IsZero() {
		flushed = d.flushed.UnixMilli()
	}
	_, err = tx.Exec(`INSERT INTO online_daily (folder, day, day_start, day_end, restarts, unplanned, versions, flushed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (folder, day) DO UPDATE SET day_end = excluded.day_end, restarts = restarts + excluded.restarts,
		unplanned = unplanned + excluded.unplanned, versions = excluded.versions,
		flushed_at = CASE WHEN excluded.flushed_at > 0 THEN excluded.flushed_at ELSE flushed_at END`,
		folder, s.Day, start, end, d.restarts, d.unplanned, string(b), flushed)
	if err != nil || had == end {
		return err
	}
	return joinDays(tx, folder, s.Day, start, end)
}

// joinDays ends the folder's days before this one where it starts and starts
// those after it where it ends. They lie so already, unless the host's time
// zone changed: then a day written in the former one would share hours with
// this one.
func joinDays(tx *store.Tx, folder, day string, start, end int64) error {
	if _, err := tx.Exec(`UPDATE online_daily SET day_start = MIN(day_start, ?3), day_end = ?3
		WHERE folder = ?1 AND day < ?2 AND day_end > ?3`, folder, day, start); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE online_daily SET day_start = ?3, day_end = MAX(day_end, ?3)
		WHERE folder = ?1 AND day > ?2 AND day_start < ?3`, folder, day, end)
	return err
}

// sweepDaily deletes the rows whose day ended before the retention in the
// pass of the log sweep that sent the notification; nothing is deleted while
// the retention is off.
func (m *Module) sweepDaily(data any) {
	s, ok := data.(core.Sweep)
	ret := keyHistoryRetention.Get(m.c.Settings())
	if !ok || ret.Off {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		before := s.At.Add(-ret.V).UnixMilli()
		if _, err := tx.Exec(`DELETE FROM online_daily WHERE day_end < ?`, before); err != nil {
			return err
		}
		return sweepStates(tx, before)
	})
	if err != nil {
		m.c.Log().WarnErr("online.sweep", logx.Code(err, "db_write"), "old daily rows could not be deleted")
	}
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// historyTime reads a time of the query's filters: RFC 3339, a date (local
// midnight), or a duration back from now such as 24h or 7d.
func historyTime(s string, now time.Time, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		if _, err := fmt.Sscanf(days, "%d", &n); err == nil && n >= 0 && fmt.Sprint(n) == days {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time (RFC 3339 or a date) or a duration such as 24h or 7d", s)
}

// historyOp answers the daily record.
func (m *Module) historyOp(call *core.Call) {
	var a HistoryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now, loc := clock.Calendar(m.c.Now()), m.location()
	where, args := []string{"1 = 1"}, []any{}
	if a.Folder != "" {
		where, args = append(where, "folder = ?"), append(args, a.Folder)
	}
	if a.Since != "" {
		t, err := historyTime(a.Since, now, loc)
		if err != nil {
			badArgs(call, "since: %v", err)
			return
		}
		where, args = append(where, "day_end > ?"), append(args, t.UnixMilli())
	}
	if a.Until != "" {
		t, err := historyTime(a.Until, now, loc)
		if err != nil {
			badArgs(call, "until: %v", err)
			return
		}
		where, args = append(where, "day_start <= ?"), append(args, t.UnixMilli())
	}
	// The limit is the cut that is asked for; without one, or 0, every row.
	limit := 0
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 0 {
		badArgs(call, "limit: must be 0 or more")
		return
	}
	m.settleAll() // today's row is up to date
	rep := HistoryReply{Schema: historySchema, Host: m.c.Host(), Days: []DayRow{}, Recording: m.recordingState()}
	cond := strings.Join(where, " AND ")
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		if err := tx.QueryRow(`SELECT count(*) FROM online_daily WHERE `+cond, args...).Scan(&rep.Total); err != nil {
			return err
		}
		order := ` ORDER BY day_start DESC, folder ASC, day DESC`
		if limit > 0 {
			order, args = order+` LIMIT ?`, append(slices.Clone(args), limit)
		}
		rep.Days, err = queryDays(tx, now, cond+order, args...)
		return err
	})
	if err != nil {
		call.FailErr(err)
		return
	}
	rep.Truncated = limit > 0 && rep.Total > len(rep.Days)
	call.Reply(rep)
}

// dayTime is how long a folder was not online on a day and how long nobody
// watched it, in milliseconds.
type dayTime struct{ offline, unobserved int64 }

// storedDay is a day's row with its bounds, in milliseconds, and the times that
// an earlier version added up in it.
type storedDay struct {
	DayRow
	start, end int64
	former     dayTime
}

// queryDays reads the rows that match where, an order after it, each with its
// times by the state record up to now.
func queryDays(tx *store.Tx, now time.Time, where string, args ...any) ([]DayRow, error) {
	days, err := storedDays(tx, where, args...)
	if err != nil {
		return nil, err
	}
	of := map[string][]*storedDay{}
	for i, d := range days {
		of[d.Folder] = append(of[d.Folder], &days[i])
	}
	for folder, ds := range of {
		from, to := ds[0].start, ds[0].end
		for _, d := range ds {
			from, to = min(from, d.start), max(to, d.end)
		}
		rec, err := stretches(tx, folder, from, min(to, now.UnixMilli()))
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			t := d.times(rec)
			d.OfflineSeconds, d.UnobservedSeconds = t.offline/1000, t.unobserved/1000
		}
	}
	out := make([]DayRow, len(days))
	for i, d := range days {
		out[i] = d.DayRow
	}
	return out, nil
}

// times are the day's by the folder's state record: each stretch counts with
// the part of it that lies in the day. A day that began before the record did
// has the times an earlier version added up in its row, where those tell of
// more: that version counted the day whole, or up to the change of versions.
func (d *storedDay) times(rec []stretch) dayTime {
	var t dayTime
	first := sort.Search(len(rec), func(i int) bool { return rec[i].until > d.start })
	for _, s := range rec[first:] {
		if s.from >= d.end {
			break
		}
		ms := min(s.until, d.end) - max(s.from, d.start)
		switch s.state {
		case StateOnline, stateDisabled, stateRemoved:
		case stateUnobserved:
			t.unobserved += ms
		default:
			t.offline += ms
		}
	}
	began := len(rec) > 0 && rec[0].from <= d.start
	if !began && d.former.offline+d.former.unobserved > t.offline+t.unobserved {
		return d.former
	}
	return t
}

// storedDays reads the rows that match where, an order after it.
func storedDays(tx *store.Tx, where string, args ...any) ([]storedDay, error) {
	rows, err := tx.Query(`SELECT folder, day, day_start, day_end, restarts, unplanned, offline_ms, unobserved_ms, versions
		FROM online_daily WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedDay
	for rows.Next() {
		var d storedDay
		var versions string
		if err := rows.Scan(&d.Folder, &d.Day, &d.start, &d.end, &d.Restarts, &d.UnplannedRestarts, &d.former.offline,
			&d.former.unobserved, &versions); err != nil {
			return nil, err
		}
		d.Versions = []string{}
		_ = json.Unmarshal([]byte(versions), &d.Versions)
		out = append(out, d)
	}
	return out, rows.Err()
}

// recordingState is the record's settings as a reply states them.
func (m *Module) recordingState() Recording {
	s := m.c.Settings()
	r := Recording{On: keyHistory.Get(s), Retention: "off"}
	if ret := keyHistoryRetention.Get(s); !ret.Off {
		r.Retention = textfmt.Duration(ret.V)
	}
	return r
}

// recordingLine says whether the record is kept, as the reply's recording
// member does.
func recordingLine(r Recording) string {
	if !r.On {
		return "Recording is off."
	}
	return fmt.Sprintf("Recording is on (kept %s).", r.Retention)
}

// secondsText writes measured seconds as a person reads a span.
func secondsText(s int64) string { return textfmt.Measured(time.Duration(s) * time.Second) }
