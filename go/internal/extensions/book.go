package extensions

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	servicelog "nestbox/internal/core/services"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/extensions/changes"
	"nestbox/internal/extensions/channel"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/fetching"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extensions/programs"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// files reads the extensions' files as they are, for the rows that the module keeps; it
// is asked in a worker, and in the loop at a change alone.
type files struct {
	lay     layout.Layout
	version string
	clk     clock.Clock
	// rows are the rows as they are now, also for a worker that looks later.
	rows *atomic.Pointer[map[string]extform.Row]
	use  *use
	// words are the first words of nestbox's own commands.
	words []string
}

func (f files) row(name string) (extform.Row, bool) {
	r, ok := (*f.rows.Load())[name]
	return r, ok
}

// host is this host to an extension that runs with the environment env. While
// that is not known no program is missing: what this process finds in its own
// PATH says nothing of it.
func (f files) host(env []string) manifest.Host {
	h := manifest.ThisHost(f.version)
	h.Words = f.words
	h.LookPath = func(name string) (string, error) { return name, nil }
	if env != nil {
		h.LookPath = manifest.LookPathIn(env)
	}
	return h
}

// read reads the extension name, every one for "", by their names.
func (f files) read(name string, env []string) []*extform.Installed {
	var out []*extform.Installed
	rows, h := *f.rows.Load(), f.host(env)
	for _, n := range slices.Sorted(maps.Keys(rows)) {
		if name == "" || n == name {
			out = append(out, disk.Look(f.lay, h, n, rows[n]))
		}
	}
	return out
}

func (f files) Hand(ctx context.Context, h extform.Handing, environ []string) extform.Outcome {
	mine := &run{what: "what nestbox hands to it"}
	if !f.use.begin(h.Extension, mine) {
		return extform.Outcome{End: extform.Later, Reason: "it is being updated", Unready: true}
	}
	defer f.use.end(h.Extension, func(r *run) bool { return r == mine })
	h.Words = f.words
	return programs.Hand(ctx, f.lay, h, f.row, f.version, f.clk, environ)
}

func (f files) Ready(h extform.Handing, environ []string) bool {
	h.Words = f.words
	return !f.use.isClosed(h.Extension) && programs.Ready(f.lay, h, f.row, f.version, environ)
}

func (f files) Clashes(words []string) []string {
	return Clashes(slices.Collect(maps.Keys(*f.rows.Load())), words)
}

func (f files) Found() []installed.Found {
	var out []installed.Found
	for _, x := range f.read("", nil) {
		out = append(out, installed.Found(x.Found()))
	}
	return out
}

// book is what the warden knows of the installed extensions: their rows, which it alone
// writes, and their manifests as they were read last. These are read when the warden starts, at each
// change that a command tells of, and in a worker before a question from outside
// is answered, which is how an extension changed by hand is seen.
type book struct {
	files
	c    core.Core
	list []*extform.Installed // by their names
	// reads counts the readings begun; whole is the one that list is of, and one
	// the later ones of a single extension, by its name. What an earlier reading
	// found never takes the place of a later one's. While whole is 0 their rows
	// could not be read yet, and nothing is known.
	reads, whole int
	stood        stood
	one          map[string]int
	// takes says what the service of an extension takes, and report how far the report of
	// the host is with one.
	takes  func(name string) (memoryMB, logsMB int64)
	report func(name string) extform.ReportNote
	// acks are those that take what an extension says of what it was handed.
	acks []func(name, id string, said ack.Said) (bool, error)
	// progress keeps how far a message has come that an extension carries.
	progress func(tx *store.Tx, name, id, state, note string) (bool, error)
	// polled gives what an extension's program asks for of the inbox.
	polled func(name string, asks installed.Poll, done func([]envelope.Envelope, error))
	// messages answers what the extensions ask about messages; nil without an inbox.
	messages installed.Messages
	// channels are the channels of the background services, and health the health checks;
	// nil until the module has started.
	channels *channel.Channels
	health   *health
	// fetches are the runs that look for messages; nil until the module has started.
	fetches *fetching.Service
	// after says what became of the extensions after a switch; nil until the module has started.
	after func() extform.AfterSwitch
	// said is what runs said of themselves and is not written yet.
	said map[string]extform.Says
}

// Reader reads the installed extensions and gives the answers about them.
func Reader(c core.Core) installed.Extensions { return newBook(c) }

func newBook(c core.Core) *book {
	b := &book{files: files{c.Layout(), c.Version(), c.Clock(), &atomic.Pointer[map[string]extform.Row]{}, newUse(), ownWords(c)}, c: c, one: map[string]int{}, said: map[string]extform.Says{}}
	b.rows.Store(&map[string]extform.Row{})
	b.readNow()
	return b
}

// ownWords are the first words of the commands that nestbox has.
func ownWords(c core.Core) []string {
	var out []string
	for _, d := range c.Declarations() {
		for _, x := range d.Commands() {
			if w, _, _ := strings.Cut(x.Name, " "); !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// loadRows reads the rows. Where they cannot be read what was known before stays.
func (b *book) loadRows() error {
	err := b.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Load(tx)
		if err == nil {
			b.rows.Store(&rows)
		}
		return err
	})
	if err != nil {
		err = logx.Code(err, "db_read")
		b.c.Log().WarnErr("extensions.read", err, "the installed extensions could not be read")
	}
	return err
}

// readNow reads every extension at once, in the loop.
func (b *book) readNow() {
	b.reads++
	if b.loadRows() == nil {
		b.take("", b.reads, b.read("", nil))
	}
}

// keep writes the row of the extension name as change makes it, and nothing where none
// is installed.
func (b *book) keep(name string, change func(*extform.Row)) error {
	r, ok := b.row(name)
	if !ok {
		return nil
	}
	change(&r)
	if err := b.c.Tx(func(tx *store.Tx) error { return tables.Save(tx, name, r) }); err != nil {
		return logx.Code(err, "db_write")
	}
	b.put(name, &r)
	return nil
}

// put has the row of the extension name in place of the one before, nil for none any
// more, and what is known of it by its manifest as it was read last.
func (b *book) put(name string, r *extform.Row) {
	rows := maps.Clone(*b.rows.Load())
	if delete(rows, name); r != nil {
		rows[name] = *r
	}
	b.rows.Store(&rows)
	if x := b.of(name); x != nil && r != nil {
		next := *x
		next.Failure = r.Failure
		b.list = slices.Clone(b.list)
		b.list[slices.Index(b.list, x)] = &next
	}
}

// take takes what the reading n found: of the extension name, of every one for "".
func (b *book) take(name string, n int, found []*extform.Installed) {
	if name == "" {
		if n < b.whole {
			return
		}
		b.whole = n
	} else {
		if n < b.whole || n < b.one[name] {
			return
		}
		b.one[name] = n
	}
	read := func(x *extform.Installed) bool { return (name == "" || x.Name == name) && b.one[x.Name] <= n }
	next := slices.DeleteFunc(slices.Clone(b.list), read)
	for _, x := range found {
		if read(x) {
			next = append(next, x)
		}
	}
	slices.SortFunc(next, func(x, y *extform.Installed) int {
		if x.Name < y.Name {
			return -1
		}
		return 1
	})
	b.list = next
	if b.channels != nil {
		b.channels.ChangedAll()
	}
}

// asked is a reading for a worker.
type asked struct {
	files
	name string
	env  []string
}

func (b *book) Fresh(name string, then func()) {
	reading(b, name, nil, nil, func([]*extform.Installed, manifest.Host) struct{} { return struct{}{} }, func(struct{}, error) { then() })
}

// Listed adds to what the files say what the warden knows beside them.
func (b *book) Listed(name string, then func([]extform.Listed, error)) {
	env, _ := b.c.Facts().Environ()
	asked := b.reads + 1
	reading(b, name, env, b.stands(), func(found []*extform.Installed, h manifest.Host) []extform.Listed {
		return listing.ListAll(found, h).Rows
	}, func(rows []extform.Listed, err error) {
		b.figures(rows)
		b.registered(rows)
		for _, r := range rows {
			if x := b.of(r.Name); x != nil {
				b.delivers(r.Name, x.Manifest, r.Choices)
			}
		}
		if name == "" && asked > b.stood.asked {
			b.stood = stood{asked, b.c.Now(), rows, err}
		}
		then(rows, err)
	})
}

// stood is how the extensions stood when somebody asked last.
type stood struct {
	asked int       // which reading it was
	at    time.Time // zero before the first time
	rows  []extform.Listed
	err   error
}

// status names the extensions whose state is problem. Whoever makes a status that is
// waited for has them looked at first (Listed).
func (b *book) status(d *statusdoc.Builder) {
	const field, source = "extensions.problem", "the installed extensions"
	if !b.Read() { // which services there are is not known either
		d.UnreadHost("extensions.services", source, d.Now())
	}
	switch {
	case b.stood.at.IsZero():
		d.Host(field, nil, source) // not known yet
		return
	case b.stood.err != nil:
		d.UnreadHost(field, source, b.stood.at)
		return
	}
	names := []string{}
	for _, x := range b.stood.rows {
		if _, there := b.row(x.Name); there && x.State == "problem" {
			names = append(names, x.Name)
		}
	}
	d.HostAt(field, names, source, b.stood.at)
}

// stands is how each extension stands by what the keeper, the record of its service and
// the module of the reports say.
func (b *book) stands() map[string]extform.Stand {
	out := map[string]extform.Stand{}
	for name := range *b.rows.Load() {
		of, st := ipc.Extension(name), extform.Stand{}
		run := 0
		if sp, ok := b.c.Facts().Service(of); ok && sp.State == ipc.StateRunning {
			run = sp.PID
		}
		if state, reason, since := core.ServiceState(b.c, of); state != core.ServiceUnknown {
			st.Service.State, st.Service.Reason, st.Service.Since = state, reason, since
		}
		if record, ok := b.c.Services().Record(of); ok {
			st.Service.Ends = record.ShortEnds
			if !record.Ended.IsZero() {
				st.Service.LastEnd = &extform.RunEnd{At: record.Ended, ExitCode: record.ExitCode}
			}
			if st.Service.State == ipc.StateRunning && !record.Started.IsZero() {
				st.Service.Since = record.Started
			}
		}
		if b.channels != nil {
			st.Service.Mute, st.Service.Loud = b.channels.Mute(name), b.channels.Loud(name)
		}
		if x := b.of(name); x != nil {
			r, _ := b.row(name)
			record, _ := b.c.Services().Record(of)
			says := listing.CountsOf(x, b.saidBy(name, r), run, record.Started)
			st.Page, st.Health.Last = says.Page, says.Health
		}
		st.Health.Checking = b.health != nil && b.health.checks(name)
		if b.report != nil {
			st.Report = b.report(name)
		}
		if x := b.of(name); x != nil && b.fetches != nil {
			st.Fetch = b.fetches.Note(x)
		}
		out[name] = st
	}
	return out
}

// figures adds how a background service did and what it takes.
func (b *book) figures(rows []extform.Listed) {
	for _, x := range rows {
		s, of := x.Service, ipc.Extension(x.Name)
		if s == nil {
			continue
		}
		record, _ := b.c.Services().Record(of)
		s.Restarts, s.Log = record.Restarts, b.lay.ServiceLog(of.Parts())
		memory, logs := int64(-1), int64(-1)
		if b.takes != nil {
			memory, logs = b.takes(x.Name)
		}
		s.MemoryMB, s.LogsMB = known(memory), known(logs)
		if s.MemoryMB == nil {
			s.NotRead = append(s.NotRead, "memory_mb")
		}
		if s.LogsMB == nil {
			s.NotRead = append(s.NotRead, "logs_mb")
		}
	}
}

// known is a figure; nil for one that could not be read.
func known(mb int64) *int64 {
	if mb < 0 {
		return nil
	}
	return &mb
}

// registered adds how many targets each inbox extension has.
func (b *book) registered(rows []extform.Listed) {
	if !slices.ContainsFunc(rows, func(x extform.Listed) bool { return x.Inbox != nil }) {
		return
	}
	of := map[string][]extform.Target{}
	if err := b.c.Tx(func(tx *store.Tx) (err error) { of, err = b.Targets(tx); return }); err != nil {
		b.c.Log().WarnErr("extensions.targets", logx.Code(err, "db_read"), "the targets of the extensions could not be counted")
	}
	for _, x := range rows {
		if x.Inbox == nil {
			continue
		}
		for i := range x.Inbox.Schemes {
			for _, t := range of[x.Name] {
				if t.Scheme == x.Inbox.Schemes[i].Scheme {
					x.Inbox.Schemes[i].Targets++
				}
			}
		}
	}
}

func (b *book) Targets(tx *store.Tx) (map[string][]extform.Target, error) {
	return tables.Targets(tx)
}

func (b *book) SetTargets(tx *store.Tx, name, scheme string, targets []extform.Target) error {
	return tables.SetTargets(tx, name, scheme, targets)
}

func (b *book) ServicesTake(of func(name string) (memoryMB, logsMB int64)) { b.takes = of }

func (b *book) ReportsStand(of func(name string) extform.ReportNote) { b.report = of }

func (b *book) AcknowledgedBy(take func(name, id string, said ack.Said) (bool, error)) {
	b.acks = append(b.acks, take)
}

func (b *book) ProgressedBy(take func(tx *store.Tx, name, id, state, note string) (bool, error)) {
	b.progress = take
}

// delivers adds to what was chosen for the extension name how its messages come in: that
// stands in the delivery lists alone.
func (b *book) delivers(name string, m *manifest.Manifest, c *extform.Choices) *extform.Choices {
	if b.messages != nil && c != nil && c.Messages != nil && m != nil && m.Messages != nil && m.Messages.Send != "" {
		c.Messages.Deliver = extform.WaysOf(b.messages.Ways(name, c.Messages.Folders))
	}
	return c
}

func (b *book) MessagesBy(m installed.Messages) { b.messages = m }

func (b *book) Messages() installed.Messages { return b.messages }

func (b *book) Progressed(tx *store.Tx, name, id, state, note string) (handed bool, err error) {
	if b.progress == nil {
		return false, nil
	}
	return b.progress(tx, name, id, state, note)
}

// Acknowledged gives what the extension name says of the id to who handed it over; false
// where nobody did. The error says that it could not be kept.
func (b *book) Acknowledged(name, id string, said ack.Said) (known bool, err error) {
	for _, take := range b.acks {
		if known, err = take(name, id, said); known {
			break
		}
	}
	if b.channels != nil {
		b.channels.Said(name, id, said)
	}
	return known, err
}

// linesMax bounds what is read of the end of a service's log for its last lines.
const linesMax = 16 << 10

// reading reads the extension name, or every one, in a worker, for programs that
// run with env, each with how it stands, makes something of what it found there, and
// gives that to then in the loop once the book has what was read. The error says that
// the rows could not be read, and what was known before stays.
func reading[T any](b *book, name string, env []string, stands map[string]extform.Stand, make func([]*extform.Installed, manifest.Host) T, then func(T, error)) {
	type read struct {
		found []*extform.Installed
		made  T
	}
	err := b.loadRows()
	b.reads++
	n := b.reads
	core.Go(b.c, "extensions.read", 0, asked{b.files, name, env}, func(_ context.Context, a asked) (read, error) {
		found := a.read(a.name, a.env)
		for _, x := range found {
			if x.Stand = stands[x.Name]; listing.KeepsEnding(x) {
				x.Stand.Service.Lines = Lines(servicelog.LastRun(a.lay.ServiceLog(ipc.Extension(x.Name).Parts()), linesMax))
			}
		}
		return read{found, make(found, a.host(a.env))}, nil
	}, func(r read, failed error) {
		if err == nil {
			err = failed // what was known before stays
		}
		if err == nil {
			b.take(name, n, r.found)
		}
		then(r.made, err)
	})
}

func (b *book) Changed(name string) {
	b.readNow()
	b.c.Notify(installed.NotifyChanged, name)
}

// of is the extension name as it was read last; nil when none is installed.
func (b *book) of(name string) *extform.Installed {
	if i := slices.IndexFunc(b.list, func(x *extform.Installed) bool { return x.Name == name }); i >= 0 {
		return b.list[i]
	}
	return nil
}

func (b *book) Sending(name string) (extform.Sending, bool) {
	if x := b.of(name); x != nil {
		return programs.Sends(x)
	}
	return extform.Sending{}, false
}

func (b *book) Inboxes() []extform.InboxExtension {
	var out []extform.InboxExtension
	for _, x := range b.list {
		if s, ok := programs.Sends(x); ok && s.Inbox != nil {
			out = append(out, extform.InboxExtension{Name: x.Name, Inbox: *s.Inbox, Sending: s})
		}
	}
	return out
}

// Versions are the versions that each extension has, as the rows are now.
func (b *book) Versions() []installed.Versions {
	var out []installed.Versions
	rows := *b.rows.Load()
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		r := rows[name]
		out = append(out, installed.Versions{Name: name, InUse: r.Version, Previous: r.Previous, Unread: r.Unread != "", Folder: b.lay.ExtensionVersion(name, ""),
			Lock: func() (func(), bool, error) { return b.sweeps(name) }})
	}
	return out
}

// sweeps lets the versions of the extension name be deleted until release; busy while a
// change of it is being applied, which places a version before the row names it, also
// between two tries.
func (b *book) sweeps(name string) (release func(), busy bool, err error) {
	all, err := b.c.Changes().Records()
	if err != nil {
		return nil, false, err
	}
	if changes.Applying(all, name) || !b.use.sweep(name) {
		return nil, true, nil
	}
	return func() { b.use.swept(name) }, false, nil
}

// sweptAgain is how often it is looked whether a sweep of versions is through.
const sweptAgain = 100 * time.Millisecond

// Swept calls then once no version of the extension name is being deleted.
func (b *book) Swept(name string, then func()) {
	if !b.use.sweeping(name) {
		then()
		return
	}
	b.c.At(b.c.Now().Add(sweptAgain), core.Act, "extensions.swept", func() { b.Swept(name, then) })
}

func (b *book) Gone(name string) bool {
	if b.whole == 0 {
		return false
	}
	x := b.of(name)
	return x == nil || !x.Unread && x.Record.Messages == nil
}

// Unusable is why nothing of the extension can be run.
func (b *book) Unusable(name string) string {
	if x := b.of(name); x != nil {
		return x.Unusable()
	}
	return ""
}

func (b *book) Schemes(name string) (schemes []manifest.Scheme, known bool) {
	x := b.of(name)
	if x == nil || x.Unread {
		return nil, x == nil && b.whole > 0
	}
	m := x.Manifest
	if m == nil {
		m = x.Asks
	}
	if m == nil || slices.Contains(m.Skipped, manifest.InboxCapability.Name) {
		return nil, false
	}
	return schemesOf(m.Inbox), true
}

func schemesOf(in *manifest.Inbox) []manifest.Scheme {
	if in == nil {
		return nil
	}
	return in.Schemes
}

// Read says whether the rows could be read since the start.
func (b *book) Read() bool { return b.whole > 0 }

func (b *book) Reporters() (on map[string]manifest.ReportChoice, unread []string) {
	on = map[string]manifest.ReportChoice{}
	for _, x := range b.list {
		if x.Unread {
			unread = append(unread, x.Name)
		} else if r := x.Record.Report; r != nil && r.On {
			on[x.Name] = *r
		}
	}
	return on, unread
}

func (b *book) NoteFailure(name, reason string) error {
	if r, ok := b.row(name); !ok || r.Failure == reason {
		return nil
	}
	return b.keep(name, func(r *extform.Row) { r.Failure = reason })
}

func (b *book) Failing() []string {
	var out []string
	for name, r := range *b.rows.Load() {
		if r.Failure != "" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (b *book) AfterSwitch() extform.AfterSwitch {
	if b.after == nil {
		return extform.AfterSwitch{}
	}
	return b.after()
}
