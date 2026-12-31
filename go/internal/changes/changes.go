// Package changes is the feature module of the kinds of nestbox change
// beyond the folder list: a nestbox setting or start option, confirmed or
// applied at once; a Claude Code setting written into the file it belongs in,
// with its record and its revert; start options applied when the folder is
// idle, falling back when the service does not come online with them; the
// confirmed copies of nestbox's settings files and the direct edits found by
// comparing with them; several settings saved together from the menu; and the
// settings queries. Its sub-packages hold the queries and the menu (view), the
// confirmed copies (confirmed), the reading and wording of values (values), the
// contents and details of its changes as they are recorded (stored) with their
// conversion from an earlier form (convert), and the words of a change of a Claude
// Code setting (wording).
package changes

import (
	"context"
	"runtime"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/confirmed"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/view"
	"nestbox/internal/changes/wording"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// Module is the changes module.
type Module struct {
	c       core.Core
	managed *string
	loc     ccsettings.Locator
	copies  *confirmed.Copies
	view    *view.Reader
	applies map[string]apply // folder -> the start-option change being watched
	// rolledBack is when each folder's start options fell back, for
	// status; rebuilt at start from the open settings_rolled_back events,
	// which are the lasting record.
	rolledBack map[string]time.Time
	// rolledBackUnread says that those of earlier wardens could not be read.
	rolledBackUnread bool
	// ran is the Claude Code version on which each folder's service was last seen
	// online.
	ran map[string]string
	// needs is what settings need of a Claude Code version, and without the
	// start options of a service without what one lacks.
	needs   func(*settings.Set) []claudecheck.Need
	former  func(decl.Conversion) (settings.Former, error)
	without func(set *settings.Set, folder string, lacking []claudecheck.Need) map[string]string
	// claude gives what runs the claude plugin commands of an executable.
	claude func(c core.Core, exe string) (func(context.Context, ...string) error, error)
}

// Option configures the module.
type Option func(*Module)

// WithManagedDir replaces the folder of Claude Code's managed settings
// ("" for none), for tests.
func WithManagedDir(dir string) Option { return func(m *Module) { m.managed = &dir } }

// WithNeeds sets how the settings' needs of a Claude Code version are told, and
// what a service's start options are without some of them; the default knows of
// none.
func WithNeeds(needs func(*settings.Set) []claudecheck.Need, without func(*settings.Set, string, []claudecheck.Need) map[string]string) Option {
	return func(m *Module) { m.needs, m.without = needs, without }
}

// WithFormer sets what tells of the host whose changes an earlier version made, for their
// conversion; the default knows nothing of it.
func WithFormer(former func(decl.Conversion) (settings.Former, error)) Option {
	return func(m *Module) { m.former = former }
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{former: func(decl.Conversion) (settings.Former, error) { return settings.Former{Form: 1}, nil }, claude: claudePlugin, applies: map[string]apply{}, rolledBack: map[string]time.Time{},
		needs:   func(*settings.Set) []claudecheck.Need { return nil },
		without: func(*settings.Set, string, []claudecheck.Need) map[string]string { return nil }}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (m *Module) Name() string { return Name }

// Start registers the module's kinds, operations and timers. The confirmed
// copies are read first, so the settings in force at start are the confirmed
// ones.
func (m *Module) Start(c core.Core) error {
	m.c = c
	m.applies, m.rolledBack, m.ran = map[string]apply{}, map[string]time.Time{}, map[string]string{}
	m.loc = ccsettings.NewLocator(c.Layout(), runtime.GOOS)
	if m.managed != nil {
		m.loc.ManagedDir = *m.managed
	}
	m.view = view.New(c, m.loc, m.claudeOwnOf, m.modes)
	m.copies = confirmed.New(c)
	if err := m.copies.Load(); err != nil {
		return err
	}
	c.SettingsFiles().Keep(m.copies)
	if _, err := c.SettingsFiles().Reload(); err != nil {
		// A copy, or a file without one, cannot be used at all: the settings
		// stay as they were, at a start the defaults. The compare reports it.
		c.Log().Warn("changes", "confirmed_unreadable", "the confirmed settings do not read", "err", err)
	}
	c.Changes().Register(change.Kind{Name: KindSetting, Plan: m.planSetting, Apply: m.applySetting, Revert: m.revertSetting,
		Outcome: m.settingOutcome, Unshown: m.unshownSays, More: m.listsMore})
	c.Changes().Register(change.Kind{Name: KindClaudeSetting, Plan: m.planClaude, Apply: m.applyClaude,
		Revert: revertClaude, Outcome: wording.Outcome, Stored: storedClaude})
	c.Changes().Register(change.Kind{Name: KindMany, Answers: true, Plan: m.planMany, Apply: m.applyMany, Revert: m.revertMany,
		Outcome: m.manyOutcome, Unshown: m.unshownSays, Waiting: manyWaiting, More: m.listsMore, Stored: storedMany})
	c.Changes().Register(change.Kind{Name: KindDirectEdit, Plan: m.planDirect, Apply: m.applyDirect,
		Revert: m.revertDirect, Ended: m.endedDirect, Outcome: m.directOutcome, Unshown: m.unshownSays, Instead: func(confirm.Record) string { return "That puts the file back as it was confirmed." }})
	c.On(core.OnIdle(stored.CallbackApplied, m.onApplied))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.copies.Sweep))
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Judge, m.onOnline))
	c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Judge, m.onService))
	c.On(core.OnNotify(core.NotifyFolderRemoved, core.Act, func(d any) {
		if r, ok := d.(core.FolderRemoved); ok {
			m.forget(r.Short)
		}
	}))
	c.Contribute(core.StatusPart(m.status))
	c.Handle(KindMany, m.save)
	c.Handle(OpShow, m.view.Show)
	c.Handle(OpMenu, m.view.Menu)
	c.Handle(OpLook, m.look)
	if err := m.loadApplies(); err != nil {
		return err
	}
	m.loadRolledBack()
	c.At(c.Now(), core.Act, "changes_removed", m.forgetRemoved) // the folders' records are not readable before
	newCompares(m).compare()
	return nil
}

// strings reads a list key declared by any module, by name.
func (m *Module) stringsOf(name string, set *settings.Set, short string) []string {
	k, ok := values.KeyNamed(m.c, name)
	if !ok {
		return nil
	}
	switch kk := k.(type) {
	case *settings.Key[[]string]:
		if k.Scope() == decl.Folder {
			return kk.For(set, short)
		}
		return kk.Get(set)
	}
	return nil
}
