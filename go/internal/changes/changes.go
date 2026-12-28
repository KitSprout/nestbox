// Package changes is the feature module of the kinds of nestbox change
// beyond the folder list: a nestbox setting or start option, confirmed or
// applied at once; a Claude Code setting written into the file it belongs in,
// with its record and its revert; start options applied when the folder is
// idle, falling back when the service does not come online with them; the
// confirmed copies of nestbox's settings files and the direct edits found by
// comparing with them; several settings saved together from the menu; and the
// settings queries. Its sub-packages hold the queries and the menu (view), the
// confirmed copies (confirmed), and the reading and wording of values (values).
package changes

import (
	"encoding/json"
	"runtime"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/confirmed"
	"nestbox/internal/changes/values"
	"nestbox/internal/changes/view"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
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
	// ran is the Claude Code version on which each folder's service was last seen
	// online.
	ran map[string]string
	// needs is what settings need of a Claude Code version, and without the
	// start options of a service without what one lacks.
	needs   func(*settings.Set) []claudecheck.Need
	without func(set *settings.Set, folder string, lacking []claudecheck.Need) map[string]string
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

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{applies: map[string]apply{}, rolledBack: map[string]time.Time{},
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
	c.Changes().Register(change.Kind{Name: KindSetting, Content: settingContent{}, Plan: m.planSetting, Apply: m.applySetting, Revert: revertSetting,
		Outcome: m.settingOutcome})
	c.Changes().Register(change.Kind{Name: KindClaudeSetting, Content: claudeContent{}, Plan: m.planClaude, Apply: m.applyClaude,
		Revert: revertClaude, Outcome: claudeOutcome})
	c.Changes().Register(change.Kind{Name: KindMany, Content: SaveArgs{}, Plan: m.planMany, Apply: m.applyMany, Revert: m.revertMany,
		Outcome: m.manyOutcome, Waiting: manyWaiting})
	c.Changes().Register(change.Kind{Name: KindDirectEdit, Plan: m.planDirect, Apply: m.applyDirect,
		Revert: m.revertDirect, Ended: m.endedDirect})
	c.On(core.OnIdle(callbackApplied, m.onApplied))
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.copies.Sweep))
	c.On(core.OnService(facts.FactOnline, decl.JudgedOnline, core.Judge, m.onOnline))
	c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Judge, m.onService))
	c.Contribute(core.StatusPart(m.status))
	m.handle(OpSet, KindSetting, func(call *core.Call) (any, error) {
		var a SetArgs
		if err := call.Args(&a); err != nil {
			return nil, err
		}
		return setContent(a), nil
	})
	m.handle(OpClaudeSet, KindClaudeSetting, func(call *core.Call) (any, error) {
		var a ClaudeSetArgs
		if err := call.Args(&a); err != nil {
			return nil, err
		}
		return claudeContentOf(a)
	})
	c.Handle(OpSave, m.save)
	c.Handle(OpShow, m.view.Show)
	c.Handle(OpMenu, m.view.Menu)
	if err := m.loadApplies(); err != nil {
		return err
	}
	m.loadRolledBack()
	newCompares(m).compare()
	return nil
}

// handle serves an operation by proposing a change of a kind.
func (m *Module) handle(op, kind string, content func(c *core.Call) (any, error)) {
	m.c.Handle(op, func(call *core.Call) {
		v, err := content(call)
		if err != nil {
			call.FailErr(err)
			return
		}
		b, _ := json.Marshal(v)
		p, err := m.c.Changes().Propose(change.Proposal{Kind: kind, Content: b, Caller: call.Caller, TTY: call.TTY})
		if err != nil {
			call.FailErr(err)
			return
		}
		call.Reply(p)
	})
}

// usage is the error of arguments that cannot be carried out as given.
func usage(msg string) error {
	return &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: msg}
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
