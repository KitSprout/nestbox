package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"sync/atomic"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core/change"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/keeperlink"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/core/refusal"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/services"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Options are what the warden is built with.
type Options struct {
	Layout  layout.Layout
	Version string // this program's version
	Reader  int    // this program's database reader version
	Host    string // the host's name when no module declares its setting
	Clock   clock.Clock
	Log     *logx.Logger
	// Keeper is the connection to the keeper (file descriptor 3 in the
	// warden); nil runs without one. KeeperLink replaces it in component
	// tests with a fake that speaks the same messages without a
	// goroutine.
	Keeper     io.ReadWriter
	KeeperLink KeeperLink
	// Proc reads processes for the socket's caller check and signals a hung
	// keeper (KeeperPID); nil uses the system's.
	Proc      proc.Proc
	KeeperPID int
	// ServerHolder holds the servers of some folders in the keeper's place; nil: of
	// none.
	ServerHolder serverholder.Other
	// Socket serves the local socket at the layout's path.
	Socket bool
	// Passed is called when the stored data can no longer go back to what it was
	// before a conversion: the new version has passed, or the switch has ended.
	// It may be called more than once.
	Passed func()
	// WaysOut says what the user can do about a database that a later version wrote; nil:
	// nothing is said.
	WaysOut func(*store.NewerError) string
	// BeforeSocket is called once with the settings in force, before the first
	// answer to anybody: the stored data stays as it is by then.
	BeforeSocket func(*settings.Set)
	// UID is the user the warden runs as; callers of another user are
	// refused.
	UID int
	// InlineWorkers runs workers as messages of the loop, for component
	// tests that run the loop until it is quiet.
	InlineWorkers bool
	// InlineTakes, with InlineWorkers, is how long the worker of a name takes on
	// the warden's clock; nil, or 0, is no time.
	InlineTakes func(name string) time.Duration
	// PluginProtocol is the current plugin protocol the warden serves; zero
	// takes the program's own (tests set a later one to see requests of an
	// older plugin).
	PluginProtocol int
	// Env is the kind of installation; zero takes the platform's plain
	// installation.
	Env layout.Env
	// AsRoot says whether nestbox runs as root, for the limits that hold
	// only then; nil asks the system.
	AsRoot func() bool
	// Settings is the reading of the settings files to start with; nil
	// starts with every default until the module keeping the confirmed
	// copies sets one.
	Settings *settings.Set
	// UnknownKeys holds the unknown settings keys already logged while
	// reading Settings, so a reload logs only new ones; nil logs none.
	UnknownKeys *settingsfile.UnknownKeys
	// TimerScale multiplies the waits the warden times itself (the health
	// request to the keeper, and the wait before a silent keeper is ended);
	// zero or less means 1. Only a test build sets it.
	TimerScale float64
	// Told, when set, hears of each change of a service's fact that a
	// subscriber is given, with the module that subscribed, for the tests.
	Told func(module string, c facts.Change)
}

// KeeperLink sends messages to the keeper.
type KeeperLink interface {
	Send(m ipc.Message) error
}

// Warden is the warden's core: its loop and everything the loop owns.
type Warden struct {
	o      Options
	clk    clock.Clock
	log    *logx.Logger
	mods   []Module
	decls  []*decl.Decl
	reg    *settings.Registry
	inline bool
	env    layout.Env
	plugin int    // the current plugin protocol
	host   string // the host's name, read once at the start

	q *queue
	// exiting is set when a module asked the warden to end; exitCh wakes
	// Run. Only the loop writes exiting.
	exiting bool
	exitCh  chan struct{}
	// timers are the armed timers in no order: they are a few dozen, and which
	// comes first changes when the host sleeps, a time only some of them count.
	timers     []*Timer
	clockTimer clock.Timer
	seq        uint64
	started    bool
	closed     bool

	db      *store.DB
	ev      *events.Store
	newer   *store.NewerError // set: the database is for a newer reader; nothing is managed
	waysOut string            // beside newer: what the user can do
	older   *store.OlderError // set: the stored data is of an earlier form, or lost with copies that cannot be read; nothing is managed
	set     *settings.Set
	// read: the settings files gave a reading at some time; unread: they gave none
	// since the start, so set is the defaults and nothing is changed by them.
	read, unread bool
	files        settingsfile.Files // nestbox's settings files, read against reg
	facts        *facts.Table
	factOwner    map[facts.Fact]string // the module that writes each fact
	ops          map[string]decl.Op
	changeKinds  map[string]decl.ChangeKind // by name
	forms        map[string]decl.Command    // the commands whose answers have a public form, by operation
	tools        map[string]decl.Tool
	routes       map[string]Handler

	signalSubs     map[string][]subscriber[func(Signal)]
	handSubs       map[string][]subscriber[func(Signal)] // signals of sessions opened by hand
	signalIDs      *socket.SignalIDs
	factSubs       map[facts.Fact][]subscriber[func(facts.Change)]
	notifySubs     map[string][]subscriber[func(any)]
	keeperSubs     []func(ipc.Message)
	updateSubs     []subscriber[func(*UpdateRequest)]
	idleFns        map[string]func(ipc.Service, []byte)
	specs          launchspec.Builder
	startInputs    []func(done func()) bool
	jobs           jobs.Book
	statusParts    []statusdoc.Part
	textParts      []hooktext.Contributor
	gates          []helloGate
	hello          helloState
	impactParts    []ImpactContributor
	settingParts   []settingPart
	turnTeller     func(folder string, opened bool) bool
	nextSettings   []func(next *settings.Set, keys []string) (string, error)
	settingChecks  []func(key, folder, was, now string) error
	lists          change.Lists
	listsBy        string // the module that contributed it
	keepSink       KeepSink
	between        []betweenPart   // whether a restart has something to do while the service is stopped
	readers        records.Readers // of what one module keeps and others need
	extensions     installed.Extensions
	reportParts    []reportdoc.Contributor
	reportAccounts func() reportdoc.Accounts
	tokenCounter   func(from, to time.Time) reportdoc.Count

	kinds  decl.ServiceKinds
	holds  map[ipc.Service]map[holdKey]time.Time
	waits  map[ipc.Service][]whenidle.Wait
	keeper keeperState
	// servers is who holds the folders' servers, and how they are asked.
	servers *serverholder.Desk
	book    *services.Book // the record of each service
	// serviceLogs writes the log of each service.
	serviceLogs *services.Log

	changes *change.Service

	// openTx is the transaction the loop has open (tx), nil when none. The
	// events store reads it through joinTx from whichever goroutine calls
	// it.
	openTx atomic.Pointer[store.Tx]
	// servicesKnown is set once the keeper's hello said which services it
	// holds; the socket's connections read it.
	servicesKnown atomic.Bool
	// held is the services the keeper holds by pid, kept current by the loop
	// and read by the socket's connections and the spool's replay.
	held atomic.Pointer[map[int]heldService]
	// opened are the sessions that nestbox opened in Claude Code's background, which
	// the same two read; the module that opens them writes it.
	opened     *opened.Table
	opener     func(opened.Request, func(opened.Session, error))
	openedBook opened.Book

	sock       *socket.Server
	sockCancel context.CancelFunc
	refusals   map[string]time.Time // op|reason -> last logged
	stateDirty bool
}

// New builds a warden over the modules. Nothing starts until Start or Run.
func New(o Options, mods ...Module) (*Warden, error) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	if o.Proc == nil {
		o.Proc = proc.System()
	}
	w := &Warden{o: o, clk: o.Clock, log: o.Log.WithComp("core"), mods: mods, inline: o.InlineWorkers,
		q: newQueue(), exitCh: make(chan struct{}), facts: facts.NewTable(), ops: map[string]decl.Op{}, changeKinds: map[string]decl.ChangeKind{}, tools: map[string]decl.Tool{},
		routes: map[string]Handler{}, signalSubs: map[string][]subscriber[func(Signal)]{},
		handSubs: map[string][]subscriber[func(Signal)]{},
		factSubs: map[facts.Fact][]subscriber[func(facts.Change)]{}, factOwner: map[facts.Fact]string{}, notifySubs: map[string][]subscriber[func(any)]{},
		idleFns: map[string]func(ipc.Service, []byte){}, holds: map[ipc.Service]map[holdKey]time.Time{},
		waits: map[ipc.Service][]whenidle.Wait{}, refusals: map[string]time.Time{}, signalIDs: socket.NewSignalIDs(signalIDsKept), opened: opened.NewTable()}
	w.plugin = o.PluginProtocol
	if w.plugin == 0 {
		w.plugin = api.PluginProtocol
	}
	w.env = o.Env
	if w.env == 0 {
		w.env, _ = layout.ForGOOS(runtime.GOOS)
	}
	w.decls = Decls(mods...)
	if errs := decl.Check(w.decls...); len(errs) > 0 {
		return nil, fmt.Errorf("declarations: %w", errors.Join(errs...))
	}
	var keys []decl.Key
	w.forms = decl.PublicForms(w.decls)
	w.kinds = decl.ServiceKindsOf(w.decls)
	for _, d := range w.decls {
		keys = append(keys, d.Keys()...)
		for _, op := range d.Ops() {
			w.ops[op.Name] = op
		}
		for _, k := range d.ChangeKinds() {
			w.changeKinds[k.Name] = k
		}
		for _, t := range d.Tools() {
			w.tools[t.Name] = t
		}
	}
	reg, err := settings.NewRegistry(keys...)
	if err != nil {
		return nil, fmt.Errorf("settings keys: %w", err)
	}
	w.reg = reg
	w.files = settingsfile.Files{Layout: o.Layout, Registry: reg, Log: w.log, Unknown: o.UnknownKeys}
	w.set, w.read = o.Settings, o.Settings != nil
	if w.set == nil {
		set, rep := reg.Parse(nil)
		if set == nil {
			return nil, fmt.Errorf("default settings: %v", rep.Problems)
		}
		w.set = set
	}
	w.host = hostName(o.Host, keys, w.set)
	w.changes = change.New(changeWarden{w})
	w.servers = serverholder.New(serverholder.Options{Facts: &w.facts.Facts, Other: o.ServerHolder,
		Keeper: serverholder.Keeper{Send: w.sendKeeper, PID: o.KeeperPID, Before: w.beforeStart},
		Held:   func(of ipc.Service) bool { return len(w.holds[of]) > 0 },
		First:  func() bool { return w.keeper.first != (ipc.Service{}) },
		Post:   func(f func()) { w.post(func() { w.handle("core.server", "output", f) }) }})
	w.book = services.NewBook(services.Options{Now: w.clk.Now,
		At: func(t time.Time, f func()) func() {
			tm := w.at(t, Observe, "service_steady", f)
			return func() { tm.Stop() }
		},
		Write: func(of ipc.Service, fn func(*store.Tx) error, after func()) {
			w.write("core.service", "a service's record could not be written", fn, after, of)
		},
		Listed: func(of ipc.Service) bool { return slices.Contains(w.services(), of) },
		Ended:  func(e services.End) { w.serviceLogs.Ended(e) }})
	w.serviceLogs = services.NewLog(services.LogOptions{Clock: w.clk,
		Path:   func(of ipc.Service) string { return o.Layout.ServiceLog(of.Parts()) },
		Output: w.servers.OutputOf,
		Work: func(fn func() error, done func(error)) {
			w.work("service_log", 0, func(context.Context) (any, error) { return nil, fn() }, func(_ any, err error) { done(err) })
		},
		Failed: func(of ipc.Service, err error) {
			w.logOf(of).WarnErr("core.service_log", err, "a service's output could not be kept")
		}})
	return w, nil
}

// hostNameKey is the settings key of the host's name, declared by the
// module of the folder list. It takes effect at the next start.
const hostNameKey = "host_name"

// hostName is the host's name: the setting's value (or its default)
// when a module declares it, else the name the warden was built with.
func hostName(given string, keys []decl.Key, s *settings.Set) string {
	for _, k := range keys {
		if g, ok := k.(interface{ Get(*settings.Set) string }); ok && k.Name() == hostNameKey {
			return g.Get(s)
		}
	}
	return given
}

// Start opens the database, migrates every module's tables, loads the core's
// state, starts the modules and connects to the keeper and the socket. A
// database written for a newer reader is not an error: the warden stays up,
// answers the keeper's hello and health and gives every caller the reason,
// and manages nothing.
func (w *Warden) Start(ctx context.Context) error {
	if w.started {
		return errStarted
	}
	w.started = true
	w.readSwitch(nil, "")
	db, err := store.Open(w.o.Layout, store.Options{Reader: w.o.Reader, Version: w.o.Version, Clock: w.clk,
		Log: w.log})
	var newer *store.NewerError
	var older *store.OlderError
	switch {
	case errors.As(err, &older):
		w.older = older
		if older.Copies != "" {
			w.copiesAgain()
		}
		w.log.Warn("core.start", older.Code(), "the stored data is not converted, nor begun anew, at a start; managing nothing",
			"written_by", older.WrittenBy, "form", older.Form, "reader", older.Reader)
		w.connect()
		w.unreadableIsNoStart(older.Code())
		return nil
	case errors.As(err, &newer):
		w.newer = newer
		w.log.Warn("core.start", "database_newer", "the database was written for a newer nestbox; managing nothing",
			"written_by", newer.WrittenBy, "min_reader", newer.MinReader, "reader", newer.Reader)
		w.connect()
		if w.o.WaysOut != nil { // it looks at the disk, and the keeper has its hello by now
			w.waysOut = w.o.WaysOut(newer)
		}
		w.movedAway()
		w.unreadableIsNoStart(refusal.CodeNewer)
		return nil
	case err != nil:
		return fmt.Errorf("database: %w", err)
	}
	w.db = db
	started := false
	defer func() {
		if !started { // a failed start leaves no database open
			db.Close()
			w.db, w.ev = nil, nil
		}
	}()
	var mods []store.Module
	var codes []decl.Code
	for _, d := range w.decls {
		codes = append(codes, d.Codes()...)
		if d.Module() != "store" && len(d.Migrations()) > 0 {
			mods = append(mods, store.Module{Name: d.Module(), Migrations: d.Migrations()})
		}
	}
	if err := db.Migrate(mods...); err != nil {
		return fmt.Errorf("database migration: %w", err)
	}
	w.ev, err = events.New(db, events.Options{Host: w.host, Codes: codes, Clock: w.clk, Log: w.log,
		Tx: w.joinTx, Home: w.o.Layout.Home})
	if err != nil {
		return fmt.Errorf("events: %w", err)
	}
	// The host may have got another name since the last start.
	if err := w.ev.SetHost(ctx, w.host); err != nil {
		w.log.WarnErr("core.event", logx.Code(err, "event_failed"), "the open events could not be moved to the host's name")
	}
	if rec := db.Recovery(); rec.Kind != store.NotRecovered {
		w.emitRestored(rec)
	}
	w.backupDaily()
	if err := w.loadHolds(); err != nil {
		return err
	}
	if err := w.loadWaits(); err != nil {
		return err
	}
	if err := w.tx(w.book.Load); err != nil {
		return err
	}
	w.registerOwn()
	if err := w.changes.Load(); err != nil { // a module can propose one in its start
		return err
	}
	for _, m := range w.mods {
		if a, ok := m.(Answering); ok {
			a.Answer(w.handleFor(m.Name()))
		}
	}
	for _, m := range w.mods {
		if err := m.Start(w.handleFor(m.Name())); err != nil {
			return fmt.Errorf("module %s: %w", m.Name(), err)
		}
	}
	for _, s := range w.notifySubs {
		sortSubs(s)
	}
	for _, s := range w.signalSubs {
		sortSubs(s)
	}
	for _, s := range w.handSubs {
		sortSubs(s)
	}
	for _, s := range w.factSubs {
		sortSubs(s)
	}
	sortSubs(w.updateSubs)
	w.changes.Begin()
	started = true
	w.stateDirty = true
	w.connect()
	w.log.Info("core.start", "the warden started", "version", w.o.Version, "modules", len(w.mods))
	return nil
}

// emitRestored records a recovery of the database. Each recovery is a
// matter of its own, keyed by when it happened: an earlier one the user
// acknowledged must not swallow a later one.
func (w *Warden) emitRestored(rec store.Recovery) {
	form := "missing"
	if rec.Cause == store.Corrupt {
		form = "damaged"
		if rec.Reason != "" {
			form = "damaged_reason"
		}
	}
	if rec.Kind == store.Restored {
		form = "restored"
	}
	w.Emit(codeStateRestored, events.Occurrence{Form: form, Key: w.clk.Now().UTC().Format(time.RFC3339Nano),
		Fields: map[string]string{"cause": rec.Cause.String(), "from": rec.From, "reason": rec.Reason}})
}

// backupDaily writes the database's daily copy at start and once a day.
func (w *Warden) backupDaily() {
	db := w.db
	w.work("backup_db", 0, func(context.Context) (any, error) { return nil, db.BackupIfDue() },
		func(_ any, err error) {
			if err != nil {
				w.log.WarnErr("core.backup", logx.Code(err, "db_backup_failed"), "the database copy failed")
			}
		})
	next := w.clk.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour + time.Minute)
	w.at(next, Report, "backup_db", w.backupDaily)
}

// connect starts the keeper connection and the socket.
func (w *Warden) connect() {
	if w.o.KeeperLink == nil && w.o.Keeper != nil {
		w.o.KeeperLink = keeperlink.NewConn(w.o.Keeper, w.KeeperMessage, func(err error) {
			w.post(func() {
				w.log.WarnErr("core.keeper", logx.Code(err, "keeper_read"), "the keeper connection failed")
			})
		})
	}
	w.connectServers()
	if w.o.KeeperLink != nil {
		w.sayHelloAfterGates()
		w.at(w.clk.Now().Add(w.scaled(healthInterval)), Observe, "keeper_health", w.healthCheck)
	}
	w.openSocket()
}

// Close stops the socket and closes the database.
func (w *Warden) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.sockCancel != nil {
		w.sockCancel()
	}
	if w.sock != nil {
		w.sock.Close()
	}
	if w.clockTimer != nil {
		w.clockTimer.Stop()
	}
	if w.db != nil {
		return w.db.Close()
	}
	return nil
}

// Facts reads the facts.
func (w *Warden) Facts() *facts.Facts { return &w.facts.Facts }

// Events is the events store; nil while the database is for a newer reader.
func (w *Warden) Events() *events.Store { return w.ev }

// Declarations are every module's declarations, the core's included.
func (w *Warden) Declarations() []*decl.Decl { return w.decls }

// Newer is the reason the warden manages nothing, or nil.
func (w *Warden) Newer() *store.NewerError { return w.newer }

// dbRefused says the database is not read: written for a newer reader, of an
// earlier form, or lost.
func (w *Warden) dbRefused() bool { return w.newer != nil || w.older != nil }

// copiesAgain ends a warden without its database once the copies can be read: the
// next one takes the newest.
func (w *Warden) copiesAgain() {
	w.at(w.clk.Now().Add(w.scaled(healthInterval)), Observe, "copies_unread", func() {
		w.work("copies_unread", 0, func(context.Context) (any, error) { return nil, store.CopiesUnread(w.o.Layout) },
			func(_ any, err error) {
				if err == nil {
					w.exit()
				} else {
					w.copiesAgain()
				}
			})
	})
}

// movedAway ends a warden over a database that a later version wrote once the user has
// moved that away: the next one goes on without it.
func (w *Warden) movedAway() {
	w.at(w.clk.Now().Add(w.scaled(healthInterval)), Observe, "database_moved", func() {
		w.work("database_moved", 0, func(context.Context) (any, error) {
			_, err := os.Stat(w.o.Layout.DB())
			return errors.Is(err, fs.ErrNotExist), nil
		}, func(gone any, _ error) {
			if gone == true {
				w.exit()
			} else {
				w.movedAway()
			}
		})
	})
}

// tx runs fn in the transaction the loop has open, or in one of its own,
// which stays the loop's open transaction while fn runs: every write of the
// core, every core service a module calls and the events store's own forms
// join it instead of waiting for it (the database has one connection). Work
// added with AfterCommit runs once the outermost transaction has committed.
func (w *Warden) tx(fn func(*store.Tx) error) error {
	if w.db == nil {
		return errors.New("no database")
	}
	return w.joinTx(context.Background(), fn)
}

// joinTx is tx for the events store, which passes its own context.
func (w *Warden) joinTx(ctx context.Context, fn func(*store.Tx) error) error {
	if tx := w.openTx.Load(); tx != nil {
		return fn(tx)
	}
	return w.db.Tx(ctx, func(tx *store.Tx) error {
		w.openTx.Store(tx)
		defer w.openTx.Store(nil)
		return fn(tx)
	})
}

// write runs one write of the core about one service through tx and applies after, its change
// of the core's memory, once that is committed: with the caller's transaction
// at its commit (never on a rollback), else at once. A failed write is logged
// and applied all the same, so the keeper and the loop still follow it.
func (w *Warden) write(op, what string, fn func(*store.Tx) error, after func(), of ipc.Service) {
	if tx := w.openTx.Load(); tx != nil {
		if err := fn(tx); err != nil {
			w.logOf(of).WarnErr(op, logx.Code(err, "db_write"), what)
		}
		tx.AfterCommit(after)
		return
	}
	if err := w.tx(fn); err != nil {
		w.logOf(of).WarnErr(op, logx.Code(err, "db_write"), what)
	}
	after()
}

// Emit records an event, logging a failure; nothing is recorded while the
// database is for a newer reader.
func (w *Warden) Emit(code *events.Code, o events.Occurrence) {
	if w.ev == nil {
		return
	}
	if _, err := w.ev.Emit(context.Background(), code, o); err != nil {
		w.log.WarnErr("core.event", logx.Code(err, "event_failed"), "an event could not be recorded",
			"code", code.Name())
	} else if code.Kind() == events.Action {
		w.notify(NotifyEventOpened, nil)
	}
}

func (w *Warden) resolve(code *events.Code, folder, key string) {
	if w.ev == nil {
		return
	}
	if _, err := w.ev.Resolve(context.Background(), code, folder, key); err != nil {
		w.log.WarnErr("core.event", logx.Code(err, "event_failed"), "an event could not be closed",
			"code", code.Name())
	}
}

// scaled returns d at the warden's timer scale.
func (w *Warden) scaled(d time.Duration) time.Duration {
	if s := w.o.TimerScale; s > 0 {
		return time.Duration(float64(d) * s)
	}
	return d
}
