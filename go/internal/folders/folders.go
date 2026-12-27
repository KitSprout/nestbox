// Package folders is the folder list and the host entry: each listed
// folder's short name and path, adding a folder in recorded steps with its
// checks and its trust, disabling, enabling, removing, expiry, paths that go
// missing, the home directory as a folder like any other, the host entry
// with its working folder, and the host's and the folders' stable names.
//
// The list lives in folders.toml, which only a confirmed change writes. Every
// change of the list goes through the core's confirmation as a change kind;
// the module contributes the folder and its working directory to each
// service's launch spec, its fields to the status, and the events of a missing
// path, an expiry and a trust key that could not be revoked.
package folders

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// Options tune the module; the defaults are the real host's.
type Options struct {
	served func(path string) bool
	clock  clock.Clock
	trust  TrustQuery
}

// Option changes an Option of the module, for tests.
type Option func(*Options)

// WithServed replaces the check whether a Claude Code service already serves a
// folder.
func WithServed(f func(path string) bool) Option { return func(o *Options) { o.served = f } }

// Module is the folder list.
type Module struct {
	opts Options
	c    core.Core

	adding map[string]addingState // folders whose add is unfinished
	// trustSaid holds, by real path, what Claude Code just said of its trust,
	// while the add or the repair that asked goes on.
	trustSaid    map[string]string
	onlineWait   map[string]onlineWait // adds and enables waiting for their service to come online
	waiting      map[string]func()     // changes waiting for their folder to be idle, by change id
	ready        map[string]bool       // waits that ended before their change was applied again
	blocked      map[string]string     // folders whose passed expiry cannot be carried out, with why
	trustRetried map[string]bool       // folders whose service refused the trust, once rewritten
	trustMoved   map[string]bool       // those whose trust was then moved to where Claude Code said
	expiryTimer  *core.Timer
	missingTimer *core.Timer
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{opts: Options{served: serving(proc.System()), clock: clock.Real()}}
	m.opts.trust = func(ctx context.Context, exe string, env []string, dir string) (claudetext.Trust, error) {
		c, err := claudecli.New(exe, append(env[:len(env):len(env)], "DISABLE_TELEMETRY=1"), m.opts.clock, m.c.Log())
		if err != nil {
			return claudetext.Trust{}, err
		}
		return c.WorkspaceTrust(ctx, dir)
	}
	for _, o := range opts {
		o(&m.opts)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// holdMissing keeps a folder whose path is gone from being started.
const holdMissing = "path_missing"

// holdTrust keeps a service whose Claude Code refused the trust nestbox wrote.
const holdTrust = "trust_refused"

// Start registers the module's change kinds, handlers, contributors and
// timers, brings the entry's working folder and the list into the core and
// takes up what a previous warden left unfinished.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.trustSaid = map[string]string{}
	m.adding, m.onlineWait, m.waiting = map[string]addingState{}, map[string]onlineWait{}, map[string]func(){}
	m.ready, m.blocked, m.trustRetried = map[string]bool{}, map[string]string{}, map[string]bool{}
	m.trustMoved = map[string]bool{}

	c.Contribute(core.FolderReader(readRecords))
	c.Handle(OpList, m.listOp)
	c.Changes().Register(change.Kind{Name: KindAdd, Content: AddContent{}, Plan: m.planAdd, Prepare: m.prepareAdd, Apply: m.applyAdd, Ended: m.endedAdd, Outcome: m.addOutcome, Waiting: addWaiting})
	c.Changes().Register(change.Kind{Name: KindState, Content: StateContent{}, Plan: m.planState, Apply: m.applyState, Revert: revertState,
		Outcome: m.stateOutcome, Waiting: stateWaiting})
	c.Changes().Register(change.Kind{Name: KindRemove, Content: RemoveContent{}, Plan: m.planRemove, Apply: m.applyRemove, Outcome: removeOutcome, Waiting: removeWaiting})
	c.Changes().Register(change.Kind{Name: KindExpiry, Content: ExpireContent{}, Plan: m.planExpiry, Apply: m.applyExpiry, Revert: revertExpiry,
		Outcome: m.expiryOutcome})
	m.handle(OpAdd, KindAdd, func(c *core.Call) (any, error) {
		var a AddArgs
		if err := c.Args(&a); err != nil {
			return nil, err
		}
		content := AddContent{Path: a.Path, Short: a.Short, yes: a.Yes}
		if (a.Expires == "") != (a.ExpireAction == "") {
			return nil, usage("--expires and --expire-action go together.")
		}
		if a.Expires != "" {
			content.Expires = &ExpiryContent{At: a.Expires, Action: a.ExpireAction}
		}
		return content, nil
	})
	m.handle(OpDisable, KindState, func(c *core.Call) (any, error) {
		var a DisableArgs
		err := c.Args(&a)
		return StateContent{Short: a.Short, State: stateDisabled, Now: a.Now}, err
	})
	m.handle(OpEnable, KindState, func(c *core.Call) (any, error) {
		var a ShortArgs
		err := c.Args(&a)
		return StateContent{Short: a.Short, State: stateEnabled}, err
	})
	m.handle(OpRemove, KindRemove, func(c *core.Call) (any, error) {
		var a RemoveArgs
		err := c.Args(&a)
		return RemoveContent{Short: a.Short, Now: a.Now}, err
	})
	m.handle(OpExpire, KindExpiry, func(c *core.Call) (any, error) {
		var a ExpireArgs
		if err := c.Args(&a); err != nil {
			return nil, err
		}
		if a.Cancel == (a.At != "" || a.Action != "") || (!a.Cancel && (a.At == "" || a.Action == "")) {
			return nil, usage("Missing <time> <action> or --cancel.")
		}
		return ExpireContent{Short: a.Short, At: a.At, Action: a.Action, Cancel: a.Cancel}, nil
	})

	c.Contribute(core.SpecPart(m.specPart))
	c.Contribute(core.StatusPart(m.statusPart))
	c.On(core.OnIdle(callbackContinue, m.onContinue))
	c.On(core.OnIdle(callbackExpiry, m.runExpiry))
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Judge, m.onFactOnline))
	c.On(core.OnNotify(core.NotifySettings, core.Observe, func(any) {
		m.reconcileHostName()
		m.syncEnabled()
	}))
	c.On(core.OnNotify(core.NotifyTrustRefused, core.Act, m.onTrustRefused))
	c.On(core.OnNotify(core.NotifyRestartHeld, core.Act, m.onRestartHeld))

	if err := m.ensureEntry(); err != nil {
		c.Log().WarnErr("folders.entry", logx.Code(err, "entry_folder"), "the host entry's working folder could not be made")
	}
	if _, err := c.SettingsFiles().Reload(); err != nil {
		// A file that does not read leaves the settings as they are; the
		// module that keeps the confirmed copies says so.
		c.Log().WarnErr("folders.start", logx.Code(err, "settings_unreadable"), "the folder list could not be read")
	}
	c.Publish(facts.SetEnabled(core.EntryFolder, true))
	c.Publish(facts.SetPathPresent(core.EntryFolder, true))
	for _, e := range m.list() {
		c.Publish(facts.SetEnabled(e.Short, e.Enabled))
		if err := c.Tx(func(tx txn) error { return keepName(tx, e.Short, e.Path, c.Now()) }); err != nil {
			c.Log().WarnErr("folders.start", logx.Code(err, "db_write"), "a listed folder's short name could not be recorded", "folder", e.Short)
		}
	}
	m.reconcileHostName()
	m.closeRemovedEvents()
	m.retryRevokes()
	m.tickMissing()
	m.tickExpiry()
	return nil
}

// usage is the error of arguments that do not go together.
func usage(msg string) error {
	return &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: msg}
}

// handle serves an operation by proposing a change of a kind.
func (m *Module) handle(op, kind string, content func(c *core.Call) (any, error)) {
	m.c.Handle(op, func(call *core.Call) {
		v, err := content(call)
		if err != nil {
			call.FailErr(err)
			return
		}
		add, _ := v.(AddContent)
		call.Later()
		m.c.Changes().ProposeThen(change.Proposal{Kind: kind, Content: asJSON(v), Caller: call.Caller, TTY: call.TTY, Yes: add.yes},
			func(p change.Proposed, err error) {
				if err != nil {
					call.FailErr(err)
					return
				}
				call.Reply(p)
			})
	})
}

// ensureEntry makes the host entry's working folder, with a CLAUDE.md
// that says what the entry is; a CLAUDE.md that is there is the user's.
func (m *Module) ensureEntry() error {
	dir := m.c.Layout().Entry
	if err := os.MkdirAll(dir, layout.DirMode); err != nil {
		return err
	}
	f := filepath.Join(dir, "CLAUDE.md")
	if _, err := os.Stat(f); err == nil {
		return nil
	}
	return fsx.WriteFile(f, []byte(entryNote), layout.FileMode)
}

const entryNote = `# nestbox host entry

This is the working folder of the nestbox host entry, one per host. nestbox keeps this folder; do not keep
project files here.

The entry is where the user manages nestbox and this host from the phone: add, disable, enable and remove
folders; make nestbox changes and write Claude Code settings for any folder and for the entry; manage the host's
sessions; hand work to folders; renew the login; view status and events. A nestbox change is proposed with the
nestbox tools and takes effect only when the user confirms it.

The entry's own Claude Code settings are in .claude/settings.json in this folder.
`

// specPart contributes a service's working folder; the launch module gives the
// role in the environment.
func (m *Module) specPart(folder string, d *core.SpecDraft) {
	switch e, ok := m.find(folder); {
	case folder == core.EntryFolder:
		d.Cwd = m.c.Layout().Entry
	case ok:
		d.Cwd = e.Path
	default:
		d.Missing = "the folder is not on the list"
	}
}

// statusPart gives the folder fields the module owns.
func (m *Module) statusPart(b *statusdoc.Builder) {
	const source = "folders.toml"
	// The name the warden uses; an edited setting takes effect at the next start.
	b.Host("name", m.c.Host(), "nestbox settings")
	b.Folder(core.EntryFolder, "short", core.EntryFolder, source)
	// The entry is never added and never expires: its members are there,
	// empty, as every folder's are.
	b.Folder(core.EntryFolder, "expires", nil, source)
	b.Folder(core.EntryFolder, "expiry_blocked", nil, "the folder's expiry")
	b.Folder(core.EntryFolder, "adding", nil, "the change that adds it")
	for _, e := range m.list() {
		b.Folder(e.Short, "short", e.Short, source)
		var exp, blocked, adding any
		if e.Expires != nil {
			exp = map[string]any{"at": e.Expires.At, "action": e.Expires.Action}
		}
		if why, ok := m.blocked[e.Short]; ok {
			blocked = why
		}
		if a, ok := m.adding[e.Short]; ok {
			adding = map[string]any{"step": a.Step, "since": a.Since.UTC()}
		}
		b.Folder(e.Short, "expires", exp, source)
		if expiredOff(e, m.c.Now()) {
			b.Folder(e.Short, "reason", reasonExpired, "the folder's expiry")
		}
		b.Folder(e.Short, "expiry_blocked", blocked, "the folder's expiry")
		b.Folder(e.Short, "adding", adding, "the change that adds it")
	}
}

// reasonExpired is the status reason of a folder its expiry disabled.
const reasonExpired = "expired"

// expiredOff reports whether a folder is disabled by its expiry: it stays
// disabled with the passed expiry kept until it is enabled again, which
// clears the expiry.
func expiredOff(e entry, now time.Time) bool {
	return !e.Enabled && e.Expires != nil && e.Expires.Action == actionDisable && !e.Expires.At.After(now)
}

// tickMissing looks at the path of each listed folder at start and every
// folders.missing_check: a path that is gone holds the folder with one event;
// when it returns the folder starts again.
func (m *Module) tickMissing() {
	for _, e := range m.list() {
		m.checkPath(e)
	}
	m.missingTimer = m.c.At(m.c.Now().Add(keyMissingCheck.Get(m.c.Settings())), core.Observe, "missing", m.tickMissing)
}

func (m *Module) checkPath(e entry) {
	present, was := pathExists(e.Path), m.c.Facts().PathPresent(e.Short)
	// The fact reads "present" after a restart, while the core kept the hold:
	// a hold of this module for the path counts as the path being gone.
	held := slices.ContainsFunc(m.c.Services().Holds(ipc.Folder(e.Short)), func(h core.Hold) bool {
		return h.Module == Name && h.Reason == holdMissing
	})
	switch {
	case !e.Enabled || present && was && !held:
		if !e.Enabled && (!was || len(m.c.Services().Holds(ipc.Folder(e.Short))) > 0) {
			m.c.Services().Release(ipc.Folder(e.Short), holdMissing)
			m.c.Resolve(codeFolderMissing, e.Short, "")
		}
	case !present && was:
		m.c.Publish(facts.SetPathPresent(e.Short, false))
		m.c.Services().Hold(ipc.Folder(e.Short), holdMissing)
		m.c.Emit(codeFolderMissing, events.Occurrence{Folder: e.Short, Fields: map[string]string{"path": e.Path}})
	case present && (!was || held):
		m.c.Publish(facts.SetPathPresent(e.Short, true))
		m.c.Services().Release(ipc.Folder(e.Short), holdMissing)
		m.c.Resolve(codeFolderMissing, e.Short, "")
	}
}

// syncEnabled makes the core's enabled fact of each listed folder follow the
// settings in force, so a state changed in the file (a confirmed direct edit)
// reaches the service. A folder whose add is unfinished is left alone.
func (m *Module) syncEnabled() {
	for _, e := range m.list() {
		if _, adding := m.adding[e.Short]; adding {
			continue
		}
		en, known := m.c.Facts().Enabled(e.Short)
		if known && en != e.Enabled || !known && m.cameBack(e) {
			m.c.Publish(facts.SetEnabled(e.Short, e.Enabled))
		}
	}
}

// cameBack reports whether a listed folder nestbox does not serve is one of
// its own again: the settings that list it could not be used at the start.
func (m *Module) cameBack(e entry) bool {
	var own bool
	if err := m.c.Tx(func(tx txn) (err error) { own, err = nameOf(tx, e.Short, e.Path); return err }); err != nil {
		m.c.Log().WarnErr("folders.settings", logx.Code(err, "db_read"), "a listed folder's name could not be read", "folder", e.Short)
	}
	return own
}

// reconcileHostName records the host name in force as the current one;
// the earlier names stay and still resolve.
func (m *Module) reconcileHostName() {
	name := keyHostName.Get(m.c.Settings())
	var changed bool
	err := m.c.Tx(func(tx txn) error {
		cur, err := currentHostName(tx)
		if err != nil || cur == name {
			return err
		}
		changed = cur != ""
		return recordHostName(tx, name, m.c.Now())
	})
	if err != nil {
		m.c.Log().WarnErr("folders.host", logx.Code(err, "db_write"), "the host name could not be recorded")
		return
	}
	if changed {
		m.c.Log().Info("folders.host", "the host name changed", "name", name)
		m.c.Services().InvalidateSpecs() // each service takes the new name at its next start
	}
}

// onRestartHeld: a restart was asked for on a folder. One held for a refused
// trust, which only a start shows still to be so, is released for one start;
// refused again, the folder is held again.
func (m *Module) onRestartHeld(data any) {
	short, _ := data.(string)
	for _, h := range m.c.Services().Holds(ipc.Folder(short)) {
		if h.Module == Name && h.Reason == holdTrust {
			m.trustRetried[short] = true
			m.c.Services().Release(ipc.Folder(short), holdTrust)
			m.c.Resolve(events.CodeFolderNeedsAction, short, holdTrust)
			return
		}
	}
}

// onTrustRefused: a service's Claude Code refused the trust nestbox wrote in
// advance. The first time the trust is written again and the service tried
// again. The second time Claude Code is asked where the trust goes now: a
// place inside the one the user agreed to is taken in its stead, once; any
// other, and any further refusal, needs a person.
func (m *Module) onTrustRefused(data any) {
	short, _ := data.(string)
	path := m.c.Layout().Entry
	if short != core.EntryFolder {
		e, ok := m.find(short)
		if !ok {
			return
		}
		path = e.Path
	}
	real, err := realPath(path)
	if err != nil {
		return
	}
	if !m.trustRetried[short] {
		m.trustRetried[short] = true
		key, err := m.trustKeyOf(short, real)
		if err != nil {
			return
		}
		m.c.Log().Info("folders.trust", "the trust is written again and the service started again", "folder", short)
		g := m.global()
		worker(m.c, "trust_rewrite", func(ctx context.Context) (struct{}, error) { return struct{}{}, g.grant(ctx, key) },
			func(_ struct{}, err error) {
				if err != nil {
					m.c.Log().WarnErr("folders.trust", logx.Code(err, "trust_write"), "the trust could not be written again", "folder", short)
				}
			})
		return
	}
	m.c.Log().Info("folders.trust_refused", "the service refused the trust written for it", "folder", short)
	m.c.Services().Hold(ipc.Folder(short), holdTrust)
	person := func() {
		m.c.Emit(events.CodeFolderNeedsAction, events.Occurrence{Folder: short, Key: holdTrust, Form: holdTrust,
			Fields: map[string]string{"reason": holdTrust}})
	}
	if short == core.EntryFolder || m.trustMoved[short] {
		person()
		return
	}
	m.askTrust(real, func() {
		was, err := m.trustKeyOf(short, real)
		now, said := m.trustSaid[real]
		if _, listed := m.find(short); !listed {
			return
		}
		if err != nil || !said || now == was || !fsx.Holds(was, now) {
			person()
			return
		}
		m.trustMoved[short] = true
		m.c.Log().Info("folders.trust", "Claude Code records the folder's trust in another place now; it is moved there", "folder", short,
			"from", was, "to", now)
		m.revokeFor(short, func(string) {
			m.trustFor(short, now, func(err error) {
				if err != nil {
					person()
					return
				}
				m.c.Services().Release(ipc.Folder(short), holdTrust)
			})
		})
	})
}

// trustKeyOf is the key under which a listed folder's trust was recorded, else
// the one the documented rule gives.
func (m *Module) trustKeyOf(short, real string) (string, error) {
	var row trustRow
	var ok bool
	err := m.c.Tx(func(tx txn) error {
		var err error
		row, ok, err = trustOf(tx, short)
		return err
	})
	if err == nil && ok {
		return row.Key, nil
	}
	return fsx.TrustKey(real)
}

// keepName makes sure a listed folder's short name is recorded as used.
func keepName(tx txn, short, path string, now time.Time) error {
	st, err := nameState(tx, short)
	if err != nil || st == nameUsed {
		return err
	}
	return useName(tx, short, path, now)
}
