package sessions

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/history"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// activity is what the session does as listed: unknown until the
// module has judged it after a start, and nothing for a session that is
// no longer active (ended, archived, of a removed folder).
func (m *Module) activity(cv *session) string {
	if cv.state != stateActive {
		return ""
	}
	if cv.kind == kindHand {
		return cv.tr.Activity // under no service
	}
	// While the folder's service is not running nothing can be continued:
	// the lists show no activity until it is back.
	if s, ok := m.c.Facts().Service(cv.folder); ok && s.State != ipc.StateRunning {
		return ""
	}
	if !m.spoolRead || !m.checked {
		return activity.Unknown
	}
	return cv.tr.Activity
}

// listTimeout bounds the transcript reads of a list or a search.
const listTimeout = 10 * time.Second

// query is what a list or a search was asked for, read from its arguments.
type query struct {
	one    string // an address or id: that one session
	search bool   // the search, not the list
	folder string
	states map[string]bool // the states a search keeps; none: every state
	since  time.Time
	until  time.Time
	words  []string // lower-cased title words
	limit  int      // 0: no cut (a command's rows are cut by the command line)
}

var searchStates = []string{stateActive, stateEnded, stateArchived, stateFolderRemoved}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// queryOf reads the arguments. search_sessions is always the search; the
// command is one when it has any search filter; list_sessions never is.
func (m *Module) queryOf(call *core.Call, a ListArgs) (query, error) {
	q := query{folder: a.Folder, one: a.AddressOrID}
	switch call.Tool {
	case ToolList:
		return q, nil
	case ToolSearch:
		q.search = true
	default:
		q.search = a.All || a.Since != "" || a.Until != "" || a.Title != "" || len(a.State) > 0
	}
	if q.one != "" {
		q.search = false // an address or id names one session
		return q, nil
	}
	if !q.search {
		return q, nil
	}
	now := m.c.Now()
	var err error
	if a.Since != "" {
		if q.since, err = when(a.Since, now); err != nil {
			return q, fmt.Errorf("since: %v", err)
		}
	}
	if a.Until != "" {
		if q.until, err = when(a.Until, now); err != nil {
			return q, fmt.Errorf("until: %v", err)
		}
	}
	for _, s := range a.State {
		if !slices.Contains(searchStates, s) {
			return q, fmt.Errorf("state: %q is not one of %s", s, strings.Join(searchStates, ", "))
		}
		if q.states == nil {
			q.states = map[string]bool{}
		}
		q.states[s] = true
	}
	q.words = strings.Fields(strings.ToLower(a.Title))
	if call.Tool != "" {
		q.limit = a.Limit
		if q.limit == 0 {
			q.limit = searchRows
		}
		if q.limit < 1 || q.limit > coredecl.ListMaxRows {
			return q, fmt.Errorf("limit: must be from 1 to %d", coredecl.ListMaxRows)
		}
	}
	return q, nil
}

// when reads a time of the search filters: RFC 3339, a date, or a duration
// back from now ("24h", "7d").
func when(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 {
			return now.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time (RFC 3339 or a date) or a duration such as 24h or 7d", s)
}

// cand is a session a list or a search found: its row as far as the
// record tells it, where its transcript is, and what its record keeps of its
// context.
type cand struct {
	e    Entry
	path string
	last time.Time
	rec  *activity.ContextRecord
	live bool
	// follow: a live service session whose transcript the hooks named;
	// its stored title follows the transcript's latest one.
	follow bool
}

// lastOf is the time a search places a session at: its last hook signal,
// else its start.
func lastOf(cv *session) time.Time {
	if !cv.tr.LastSignalAt.IsZero() {
		return cv.tr.LastSignalAt
	}
	return cv.created
}

// candOf is the row of a recorded session; a live session's own
// state is used for the figures the record saves late.
func (m *Module) candOf(cv *session) cand {
	live := m.sessions[cv.id]
	if live != nil {
		cv = live
	}
	e := Entry{ID: cv.id, Address: cv.address, Title: cv.title, Folder: cv.folder, Kind: cv.kind,
		State: cv.state, Activity: m.activity(cv), LastSignalAt: utcOrZero(cv.tr.LastSignalAt), StartedAt: cv.created.UTC(),
		Turns: cv.tr.Turns}
	if !cv.endedAt.IsZero() {
		at := cv.endedAt.UTC()
		e.EndedAt = &at
	}
	c := cand{e: e, last: lastOf(cv), live: live != nil, follow: live != nil && cv.kind == kindService && cv.transcript != ""}
	if r := cv.tr.Context; r != nil {
		cp := *r
		c.rec = &cp
	}
	c.path = files.TranscriptOf(cv.transcript, cv.localID, cv.id, m.c.Layout().ConfigDir)
	return c
}

// selected picks the sessions a query asks for from the record, in the
// order it answers them: the list by folder and sequence, the search newest
// first.
func (m *Module) selected(q query) ([]cand, error) {
	state := stateActive
	if q.search || q.one != "" {
		state = ""
	}
	var cs []*session
	if err := m.c.Tx(func(tx *store.Tx) (err error) { cs, err = loadSessions(tx, state); return }); err != nil {
		return nil, err
	}
	var out []cand
	for _, cv := range cs {
		switch {
		case q.one != "":
			if cv.id != q.one && cv.address != q.one {
				continue
			}
		case q.folder != "" && cv.folder != q.folder:
			continue
		case q.search && len(q.states) > 0 && !q.states[cv.state]:
			continue
		case q.search && !q.since.IsZero() && lastOf(cv).Before(q.since):
			continue
		case q.search && !q.until.IsZero() && lastOf(cv).After(q.until):
			continue
		}
		out = append(out, m.candOf(cv))
	}
	if q.search {
		slices.SortStableFunc(out, func(a, b cand) int {
			if c := b.last.Compare(a.last); c != 0 {
				return c
			}
			return strings.Compare(a.e.ID, b.e.ID)
		})
	}
	return out, nil
}

// transcriptJob is what the worker reads of one session's transcript.
type transcriptJob struct {
	id, path           string
	title, ctx, latest bool
}

// transcriptRead is what it found.
type transcriptRead struct {
	title  string
	latest string // the newest title at the transcript's end
	ctx    bool   // the context was read
	fig    files.Figure
}

// readTranscripts reads the jobs' transcripts; it runs in a worker.
func readTranscripts(_ context.Context, jobs []transcriptJob) (map[string]transcriptRead, error) {
	out := map[string]transcriptRead{}
	for _, j := range jobs {
		var r transcriptRead
		if j.title {
			r.title = files.TitleOf(j.path)
		}
		if j.latest {
			r.latest = files.LatestTitle(j.path)
		}
		if j.ctx {
			r.ctx = true
			if fig, err := files.LastContext(j.path); err == nil {
				r.fig = fig
			}
		}
		out[j.id] = r
	}
	return out, nil
}

// list answers the list and the search. A transcript is read only for the
// title of a session the record has none for, for the latest title of a
// live service session, so a rename made while it is idle is seen, for the
// context of a query of one session, and for the context of a shown active
// service session whose record has no cache lifetime yet (no context read
// since this program was installed, or none at all): it is stored, so later
// lists and the history have it; nothing else of a transcript is read, and
// no model is called.
func (m *Module) list(call *core.Call) {
	var a ListArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	q, err := m.queryOf(call, a)
	if err != nil {
		badArgs(call, "%v", err)
		return
	}
	cands, err := m.selected(q)
	if err != nil {
		call.FailErr(err)
		return
	}
	if q.one != "" && len(cands) == 0 {
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("No session has the address or id %q.", q.one)})
		return
	}
	// The rows whose title must be known: every candidate when title words
	// filter, else the rows that are shown.
	shown := cands
	if q.limit > 0 && len(shown) > q.limit && len(q.words) == 0 {
		shown = shown[:q.limit]
	}
	var jobs []transcriptJob
	for i, c := range cands {
		needed := len(q.words) > 0 || i < len(shown)
		wantTitle := c.e.Title == "" && c.path != "" && needed
		latest := c.follow && needed
		ctx := c.path != "" && (q.one != "" || needed && m.noCacheRead(c))
		if wantTitle || latest || ctx {
			jobs = append(jobs, transcriptJob{id: c.e.ID, path: c.path, title: wantTitle, ctx: ctx, latest: latest})
		}
	}
	if len(jobs) == 0 {
		call.Reply(m.listAnswer(call, q, cands, nil))
		return
	}
	call.Later()
	core.Go(m.c, "sessions.list", listTimeout, jobs, readTranscripts, func(read map[string]transcriptRead, err error) {
		if err != nil {
			m.c.Log().WarnErr("sessions.list", logx.Code(err, "transcript_unreadable"),
				"transcripts could not be read for a list of sessions")
		}
		call.Reply(m.listAnswer(call, q, cands, read))
	})
}

// noCacheRead reports a candidate whose cache lifetime the list reads: an
// active service session, not in a turn, whose record has no lifetime and
// whose context was not read since this start (its figures were stored by
// an earlier program, or never). Read once, it is not read again for this.
func (m *Module) noCacheRead(c cand) bool {
	cv := m.sessions[c.e.ID]
	return cv != nil && cv.state == stateActive && cv.kind == kindService && !cv.ctxRead &&
		!inTurn(cv.tr, m.c.Now()) && (c.rec == nil || c.rec.TTL == 0)
}

// listAnswer applies what the transcripts gave, the title words and the
// limit, and builds the reply: text for a session's tool call.
func (m *Module) listAnswer(call *core.Call, q query, cands []cand, read map[string]transcriptRead) any {
	var rows []cand
	for _, c := range cands {
		if cv := m.sessions[c.e.ID]; cv != nil && m.takeTitle(cv, read[c.e.ID].latest) {
			c.e.Title = cv.title
		}
		if t := read[c.e.ID].title; t != "" && c.e.Title == "" {
			c.e.Title = t
		}
		if !hasWords(c.e.Title, q.words) {
			continue
		}
		rows = append(rows, c)
	}
	rep := ListReply{Schema: IdentitySchema, Host: m.c.Host(), ObservedAt: m.c.Now().UTC(),
		Total: len(rows), Sessions: []Entry{}}
	if q.limit > 0 && len(rows) > q.limit {
		rows, rep.Truncated = rows[:q.limit], true
	}
	confs := windowConfs{}
	for _, c := range rows {
		e := c.e
		if cv := m.sessions[e.ID]; cv != nil && read[e.ID].ctx {
			cv.ctxRead = true
		}
		if r := read[e.ID].fig; r.Model != "" {
			rec := recordOf(r, c.rec)
			if c.live && (c.rec == nil || *c.rec != *rec) {
				if cv := m.sessions[e.ID]; cv != nil {
					cv.tr.Context = rec
					m.save(cv)
				}
			}
			c.rec = rec
		}
		if r := c.rec; r != nil {
			e.Model, e.Context = r.Model, contextUse(m.confOf(confs, e.Folder), r.Model, r.Used, r.At)
			if e.State == stateActive {
				e.Context.WithCache(r.TTL)
			}
		}
		rep.Sessions = append(rep.Sessions, e)
	}
	if call.Tool != "" {
		return listText(rep)
	}
	return rep
}

// hasWords says whether every word is in the title, case folded in Go since
// SQLite folds only ASCII letters.
func hasWords(title string, words []string) bool {
	title = strings.ToLower(title)
	for _, w := range words {
		if !strings.Contains(title, w) {
			return false
		}
	}
	return true
}

// whoamiTimeout bounds the transcript read of a whoami.
const whoamiTimeout = 5 * time.Second

// whoamiIn is what the transcript worker of a whoami is given.
type whoamiIn struct {
	transcript, localID, id, configDir string
	follow                             bool // read the latest title of the transcript the hooks named
}

// whoamiOut is what it found: the path read (empty when there is none) and
// the figure of its last model reply.
type whoamiOut struct {
	path   string
	fig    files.Figure
	latest string // the newest title at the end of the transcript the hooks named
}

// whoami answers a session with its own identity and what the record
// and the host's clock add. The transcript is read now, in a worker, and
// the figure is kept in the record.
func (m *Module) whoami(call *core.Call) {
	folder, id := call.Caller.Folder, call.Caller.Session
	switch call.Caller.Class {
	case decl.ToolProcess, decl.Hook:
	default: // a command that a session runs asks as that session
		folder, id = call.Caller.RunFolder, call.Caller.RunSession
	}
	if id == "" {
		call.Fail(&api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
			Message: "Only a session of a folder's service has an identity to show."})
		return
	}
	cv := m.sessions[id]
	if cv == nil {
		_ = m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, id); return })
	}
	in := whoamiIn{id: id, configDir: m.c.Layout().ConfigDir}
	if cv != nil {
		in.transcript, in.localID = cv.transcript, cv.localID
		in.follow = cv.kind == kindService && cv.state == stateActive
	}
	call.Later()
	core.Go(m.c, "sessions.whoami", whoamiTimeout, in, readWhoami, func(out whoamiOut, err error) {
		if err != nil {
			m.c.Log().WarnErr("sessions.whoami", logx.Code(err, "transcript_unreadable"),
				"a transcript could not be read for a session's identity", "session", id)
		}
		if live := m.sessions[id]; live != nil {
			cv = live
		} else if cv != nil {
			// Not live: what was read before the worker started may be
			// out of date, and is saved back below, so read it again.
			_ = m.c.Tx(func(tx *store.Tx) (err error) {
				fresh, err := loadSession(tx, id)
				if fresh != nil {
					cv = fresh
				}
				return err
			})
		}
		call.Reply(m.identity(folder, id, cv, out))
	})
}

// readWhoami finds and reads the session's transcript; it runs in a
// worker.
func readWhoami(_ context.Context, in whoamiIn) (whoamiOut, error) {
	out := whoamiOut{path: files.TranscriptOf(in.transcript, in.localID, in.id, in.configDir)}
	if out.path == "" {
		return out, nil
	}
	if in.follow && in.transcript != "" {
		out.latest = files.LatestTitle(in.transcript)
	}
	fig, err := files.LastContext(out.path)
	out.fig = fig
	return out, err
}

// identity builds the answer and keeps a figure just read in the record.
func (m *Module) identity(folder, id string, cv *session, out whoamiOut) Identity {
	now := m.c.Now()
	local := now.In(time.Local)
	_, off := local.Zone()
	ident := Identity{Schema: IdentitySchema, Host: m.c.Host(), ID: id, Folder: folder,
		Now: local.Format(time.RFC3339), UTC: now.UTC().Round(time.Second).Format(time.RFC3339),
		TimeZone: clock.ZoneName(local), UTCOffset: clock.OffsetText(off)}
	if cv == nil {
		return ident
	}
	if live := m.sessions[cv.id]; live == cv {
		m.takeTitle(cv, out.latest)
	}
	if out.path != "" && m.sessions[cv.id] == cv {
		cv.ctxRead = true
	}
	if out.fig.Model != "" {
		r := recordOf(out.fig, cv.tr.Context)
		if old := cv.tr.Context; old == nil || *old != *r {
			cv.tr.Context = r
			m.save(cv)
		}
	}
	ident.Folder = cv.folder
	if cv.address != "" {
		ident.Address = &cv.address
	}
	if cv.title != "" {
		ident.Title = &cv.title
	}
	ident.StartedAt, ident.Turns = cv.created.UTC(), cv.tr.Turns
	if !cv.tr.FirstTurnAt.IsZero() {
		at := cv.tr.FirstTurnAt.UTC()
		ident.FirstTurnAt = &at
	}
	if out.path != "" {
		ident.TranscriptPath = &out.path
	}
	if r := cv.tr.Context; r != nil {
		model := r.Model
		ident.Model, ident.Context = &model, contextUse(m.confOf(windowConfs{}, cv.folder), r.Model, r.Used, r.At)
		if cv.state == stateActive {
			ident.Context.WithCache(r.TTL)
		}
	}
	return ident
}

// listText is the list as a session's tool call gets it.
func listText(r ListReply) string {
	if len(r.Sessions) == 0 {
		return "No sessions.\n"
	}
	var b strings.Builder
	for _, e := range r.Sessions {
		addr := e.Address
		if addr == "" {
			addr = "-"
		}
		fmt.Fprintf(&b, "%s  %s  %s  %s  %s", addr, e.Folder, e.State, e.Activity, e.ID)
		if !e.LastSignalAt.IsZero() {
			fmt.Fprintf(&b, "  last signal %s", e.LastSignalAt.Local().Format("2006-01-02 15:04"))
		}
		if c := e.Context; c != nil && c.Percent == nil && c.WindowSource == ccsettings.WindowUnknown {
			fmt.Fprintf(&b, "  context %s (unknown window)", textfmt.Count(c.UsedTokens))
		} else if c != nil {
			b.WriteString("  context " + history.ContextText(c))
		}
		if e.Title != "" {
			fmt.Fprintf(&b, "  %q", e.Title)
		}
		b.WriteString("\n")
	}
	if r.Truncated {
		fmt.Fprintf(&b, "%d of %d shown; narrow the search or raise the limit.\n", len(r.Sessions), r.Total)
	}
	return b.String()
}

// statusEntry is one session in a folder's status.
type statusEntry struct {
	ID           string     `json:"id"`
	Address      string     `json:"address"`
	Title        *string    `json:"title"`
	Activity     string     `json:"activity"`
	LastSignalAt *time.Time `json:"last_signal_at"`
}

// statusEntryOf is the status line of one session; a hook signal not
// seen yet is null.
func statusEntryOf(cv *session, activity string) statusEntry {
	e := statusEntry{ID: cv.id, Address: cv.address, Activity: activity}
	if t := cv.title; t != "" {
		e.Title = &t
	}
	if !cv.tr.LastSignalAt.IsZero() {
		at := cv.tr.LastSignalAt.UTC()
		e.LastSignalAt = &at
	}
	return e
}

// status gives each folder's active sessions.
func (m *Module) status(b *statusdoc.Builder) {
	per := map[string][]statusEntry{}
	for _, f := range m.c.Facts().Folders() {
		per[f] = []statusEntry{}
	}
	for _, cv := range m.sessions {
		per[cv.folder] = append(per[cv.folder], statusEntryOf(cv, m.activity(cv)))
	}
	for f, es := range per {
		slices.SortFunc(es, func(a, b statusEntry) int { return strings.Compare(a.Address, b.Address) })
		b.Folder(f, "sessions", es, "hook signals")
	}
}

// impact says which sessions a folder's disabling or removal affects.
func (m *Module) impact(folder string, kind core.ImpactKind) []string {
	if kind != core.ImpactDisable && kind != core.ImpactRemove {
		return nil
	}
	var addrs []string
	for _, cv := range m.sessions {
		if cv.folder == folder {
			addrs = append(addrs, cv.address)
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	slices.Sort(addrs)
	// A removed folder's sessions stay in the Claude app: Claude Code has no
	// command that archives a Remote Control session.
	if len(addrs) == 1 {
		s := "1 session ends (" + addrs[0] + ")"
		if kind == core.ImpactRemove {
			s += "; it stays in the Claude app, where it can be archived by hand"
		}
		return []string{s}
	}
	s := fmt.Sprintf("%d sessions end (%s)", len(addrs), strings.Join(addrs, ", "))
	if kind == core.ImpactRemove {
		s += "; they stay in the Claude app, where they can be archived by hand"
	}
	return []string{s}
}

// utcOrZero is a time as every JSON form writes it, in UTC; the zero time
// stays zero.
func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}
