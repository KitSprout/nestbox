package sessions

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// activity is what the session does as listed: unknown until the module has
// judged it after a start and while its folder's service is not running, since
// nothing can be continued until that is back; nothing for a session that is
// no longer active (ended, archived, of a removed folder) and for one opened by
// hand, which does not tell.
func (m *Module) activity(cv *session) string {
	switch {
	case cv.state != stateActive || cv.kind == kindHand:
		return ""
	case cv.kind != kindBackground && m.serviceDown(cv.folder) || !m.spoolRead || !m.checked || cv.tr.Activity == "":
		return activity.Unknown
	}
	return cv.tr.Activity
}

// serviceDown says whether the folder's service is known not to run.
func (m *Module) serviceDown(folder string) bool {
	s, ok := m.c.Servers().State(folder)
	return ok && s.State != ipc.StateRunning
}

// orNil is a text of an answer; one that is not there is null.
func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// timeOrNil is a time of an answer, in UTC; one that is not known is null.
func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

// listTimeout bounds the transcript reads of a list or a search.
const listTimeout = 10 * time.Second

// listSchema is the version of the reply of a list or a search.
const listSchema = 1

// query is what a list or a search was asked for, read from its arguments.
type query struct {
	one string // an address or id: that one session
	// addresses are those that one can mean.
	addresses []string
	search    bool // the search, not the list
	folder    string
	states    map[string]bool // the states a search keeps; none: every state
	since     time.Time
	until     time.Time
	words     []string // lower-cased title words
	limit     int      // 0: no cut (a command's rows are cut by the command line)
}

var searchStates = []string{stateActive, stateEnded, stateArchived, stateFolderRemoved}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// queryOf reads the arguments, which are a search when they have any search
// filter.
func (m *Module) queryOf(call *core.Call, a ListArgs) (query, error) {
	q := query{folder: a.Folder, one: a.AddressOrID, limit: a.Limit}
	if q.limit < 0 {
		return q, fmt.Errorf("limit: must be 0 or more")
	}
	q.search = a.All || a.Since != "" || a.Until != "" || a.Title != "" || len(a.State) > 0
	if q.one != "" {
		q.search = false // an address or id names one session
		_ = m.c.Tx(func(tx *store.Tx) error { q.addresses = records.Addresses(records.Hosts(m.c, tx), q.one); return nil })
		return q, nil
	}
	if !q.search {
		return q, nil
	}
	now := m.c.Now()
	var err error
	if a.Since != "" {
		if q.since, err = textfmt.ReadTime(a.Since, now, nil); err != nil {
			return q, fmt.Errorf("since: %v", err)
		}
	}
	if a.Until != "" {
		if q.until, err = textfmt.ReadTime(a.Until, now, nil); err != nil {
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
	return q, nil
}

// cand is a session a list or a search found: its row as far as the
// record tells it, where its transcript is, and what its record keeps of its
// context.
type cand struct {
	e     Entry
	title string
	path  string
	last  time.Time
	rec   *activity.ContextRecord
	live  bool
	// follow: a live service session whose transcript the hooks named;
	// its stored title follows the transcript's latest one.
	follow bool
	// unshown: it is of another account than the one in use, so that it is counted
	// alone.
	unshown bool
}

// shown reports whether a session is shown: it is of the account in use, or of which it
// is is not known.
func (m *Module) shown(cv *session) bool { return m.c.Facts().OfAccountInUse(cv.organization) }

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
	e := Entry{ID: cv.id, Address: orNil(cv.address), Folder: cv.folder, Kind: cv.kind, State: cv.state,
		Activity: orNil(m.activity(cv)), LastSignalAt: timeOrNil(cv.tr.LastSignalAt), StartedAt: cv.created.UTC(), EndedAt: timeOrNil(cv.endedAt)}
	if cv.kind != kindHand {
		turns := cv.tr.Turns
		e.Turns = &turns
	}
	c := cand{e: e, title: cv.title, last: lastOf(cv), live: live != nil, follow: live != nil && cv.kind != kindHand && cv.transcript != "",
		unshown: !m.shown(cv)}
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
			if cv.id != q.one && (cv.address == "" || !slices.Contains(q.addresses, cv.address)) {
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
	failed bool   // or could not be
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
			fig, err := files.LastContext(j.path)
			if r.failed = err != nil; !r.failed {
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
// lists and the history have it; and each time for the context of an active session
// opened by hand, which sends no signal that would tell of a turn; nothing else of a transcript is read, and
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
	records.WithLogin(m.c, call, func() { m.answerList(call, q) })
}

// answerList answers a list or a search by the account in use now.
func (m *Module) answerList(call *core.Call, q query) {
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
	if q.one != "" && cands[0].unshown {
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("The session %q belongs to another account than the one in use.", q.one)})
		return
	}
	var jobs []transcriptJob
	rows := 0 // those that are shown, before the title words filter
	for _, c := range cands {
		// The rows whose title must be known: every candidate when title words
		// filter, else the rows that are shown.
		shown := !c.unshown && (q.limit == 0 || rows < q.limit)
		needed := len(q.words) > 0 || shown
		if !c.unshown {
			rows++
		}
		wantTitle := c.title == "" && c.path != "" && needed
		latest := c.follow && needed
		ctx := c.path != "" && (q.one != "" || needed && m.noCacheRead(c) || shown && c.e.Kind == kindHand && c.e.State == stateActive)
		if wantTitle || latest || ctx {
			jobs = append(jobs, transcriptJob{id: c.e.ID, path: c.path, title: wantTitle, ctx: ctx, latest: latest})
		}
	}
	if len(jobs) == 0 {
		call.Reply(m.listAnswer(call, q, cands, nil))
		return
	}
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
	return cv != nil && cv.state == stateActive && cv.kind != kindHand && !cv.ctxRead &&
		!inTurn(cv.tr, m.c.Now()) && (c.rec == nil || c.rec.TTL == 0)
}

// listAnswer applies what the transcripts gave, the title words and the
// limit, and builds the reply: text for a session's tool call.
func (m *Module) listAnswer(call *core.Call, q query, cands []cand, read map[string]transcriptRead) any {
	var rows []cand
	unshown := 0
	for _, c := range cands {
		if cv := m.sessions[c.e.ID]; cv != nil && m.takeTitle(cv, read[c.e.ID].latest) {
			c.title = cv.title
		}
		if t := read[c.e.ID].title; t != "" && c.title == "" {
			c.title = t
		}
		if !hasWords(c.title, q.words) {
			continue
		}
		if c.unshown {
			unshown++
			continue
		}
		rows = append(rows, c)
	}
	rep := ListReply{Schema: listSchema, Host: m.c.Host(), ObservedAt: m.c.Now().UTC(),
		Total: len(rows), OfOtherAccounts: unshown, Sessions: []Entry{}}
	if q.limit > 0 && len(rows) > q.limit {
		rows, rep.Truncated = rows[:q.limit], true
	}
	confs := windowConfs{}
	for _, c := range rows {
		e := c.e
		e.Title = orNil(c.title)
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
			e.Model, e.Context = orNil(r.Model), contextUse(m.confOf(confs, e.Folder), r.Model, r.Used, r.At)
			if e.State == stateActive {
				e.Context.WithCache(r.TTL)
			}
		} else if read[e.ID].failed {
			e.Unread = []string{"model", "context"}
		}
		rep.Sessions = append(rep.Sessions, e)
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
	failed bool // the transcript could not be read
	fig    files.Figure
	latest string // the newest title at the end of the transcript the hooks named
}

// whoami answers a session with its own identity and what the record
// and the host's clock add. The transcript is read now, in a worker, and
// the figure is kept in the record.
func (m *Module) whoami(call *core.Call) {
	folder, id := call.Caller.Folder, call.Caller.Session
	switch {
	case call.Caller.Hand:
		rec := m.handRecord(id)
		if rec == nil {
			call.Reply(m.identity(folder, "", nil, whoamiOut{}))
			return
		}
		id = rec.id
	case call.Caller.Class != decl.ToolProcess && call.Caller.Class != decl.Hook: // a command that a session runs asks as that session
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
		in.follow = cv.kind != kindHand && cv.state == stateActive
	}
	call.Later()
	core.Go(m.c, "sessions.whoami", whoamiTimeout, in, readWhoami, func(out whoamiOut, err error) {
		if out.failed = err != nil; out.failed {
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
	ident := Identity{Schema: IdentitySchema, Host: m.c.Host(), ID: orNil(id), Folder: orNil(folder),
		Now: local.Format(time.RFC3339), TimeZone: clock.ZoneName(local), NotRead: []string{}}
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
	if cv.kind != kindHand { // which can go to another folder than it was opened in
		ident.Folder = orNil(cv.folder)
	}
	ident.Address, ident.Title, ident.TranscriptPath = orNil(cv.address), orNil(cv.title), orNil(out.path)
	ident.StartedAt = timeOrNil(cv.created)
	if r := cv.tr.Context; r != nil {
		u := contextUse(m.confOf(windowConfs{}, cv.folder), r.Model, r.Used, r.At)
		ident.Model, ident.Context = orNil(r.Model), &IdentityContext{u.UsedTokens, u.WindowTokens, u.Percent, []string{}}
		if u.WindowTokens == nil {
			ident.Context.NotRead = append(ident.Context.NotRead, "window_tokens", "percent")
		}
	} else if out.failed {
		ident.NotRead = append(ident.NotRead, "model", "context")
	}
	return ident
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

// status gives each folder's active sessions that are shown.
func (m *Module) status(b *statusdoc.Builder) {
	per := map[string][]statusEntry{}
	for _, f := range m.c.Facts().Folders() {
		per[f] = []statusEntry{}
	}
	for _, cv := range m.sessions {
		if !m.shown(cv) {
			continue
		}
		// The status counts the sessions that do something; its folder says why there is
		// none while the service is not running.
		does := m.activity(cv)
		if cv.kind != kindBackground && m.serviceDown(cv.folder) {
			does = ""
		}
		per[cv.folder] = append(per[cv.folder], statusEntryOf(cv, does))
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
	var named []string // the addresses, and without one those that are not shown
	unshown, own := 0, 0
	for _, cv := range m.sessions {
		switch {
		case cv.folder != folder:
		case cv.kind == kindBackground: // a disabled folder's go on
			own++
		case m.shown(cv):
			named = append(named, core.Address(m.c, cv.address))
		default:
			unshown++
		}
	}
	var out []string
	switch {
	case own == 0 || kind != core.ImpactRemove:
	case own == 1:
		out = []string{"1 session that nestbox opened ends and is archived"}
	default:
		out = []string{fmt.Sprintf("%d sessions that nestbox opened end and are archived", own)}
	}
	all := len(named) + unshown
	if all == 0 {
		return out
	}
	slices.Sort(named)
	if unshown > 0 {
		named = append(named, fmt.Sprintf("%d of another account", unshown))
	}
	// A removed folder's sessions stay in the Claude app: Claude Code has no
	// command that archives a Remote Control session.
	if all == 1 {
		s := "1 session ends (" + named[0] + ")"
		if kind == core.ImpactRemove {
			s += "; it stays in the Claude app, where it can be archived by hand"
		}
		return append([]string{s}, out...)
	}
	s := fmt.Sprintf("%d sessions end (%s)", all, strings.Join(named, ", "))
	if kind == core.ImpactRemove {
		s += "; they stay in the Claude app, where they can be archived by hand"
	}
	return append([]string{s}, out...)
}
