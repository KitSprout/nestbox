// Package changes is the feature module of the kinds of nestbox change
// beyond the folder list: a nestbox setting or start option, confirmed or
// applied at once; a Claude Code setting written into the file it belongs in,
// with its record and its revert; start options applied when the folder is
// idle, falling back when the service does not come online with them; the
// confirmed copies of nestbox's settings files and the direct edits found by
// comparing with them; and the settings query, by file and in effect.
package changes

import (
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecli"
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
	copies  *copies
	applies map[string]apply // folder -> the start-option change being watched
	// rolledBack is when each folder's start options fell back, for
	// status; rebuilt at start from the open settings_rolled_back events,
	// which are the lasting record.
	rolledBack map[string]time.Time
	readHelp   func(ctx context.Context, version string) (claudecli.Help, error)
	helps      map[string]*claudecli.Help // by Claude Code version
	reading    map[string]bool
}

// Option configures the module.
type Option func(*Module)

// WithManagedDir replaces the folder of Claude Code's managed settings
// ("" for none), for tests.
func WithManagedDir(dir string) Option { return func(m *Module) { m.managed = &dir } }

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{applies: map[string]apply{}, rolledBack: map[string]time.Time{},
		helps: map[string]*claudecli.Help{}, reading: map[string]bool{}}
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
	m.applies, m.rolledBack = map[string]apply{}, map[string]time.Time{}
	m.loc = ccsettings.NewLocator(c.Layout(), runtime.GOOS)
	if m.managed != nil {
		m.loc.ManagedDir = *m.managed
	}
	if m.readHelp == nil {
		m.readHelp = m.defaultHelp(c)
	}
	c.On(core.OnFact(facts.FactClaudeVersion, core.Observe, func(ch facts.Change) {
		if v, ok := ch.New.(string); ok {
			m.wantHelp(v)
		}
	}))
	m.copies = newCopies(m)
	if err := m.copies.load(); err != nil {
		return err
	}
	c.SettingsFiles().Keep(m.copies)
	if _, err := c.SettingsFiles().Reload(); err != nil {
		// The confirmed copies do not read together; the compare reports
		// which file and keeps the defaults until it is fixed.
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
	c.On(core.OnNotify(core.NotifySweep, core.Act, m.sweep))
	c.On(core.OnFact(facts.FactOnline, core.Judge, m.onOnline))
	c.On(core.OnFact(facts.FactService, core.Judge, m.onService))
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
	c.Handle(OpShow, m.show)
	c.Handle(OpMenu, m.menu)
	if err := m.loadApplies(); err != nil {
		return err
	}
	m.loadRolledBack()
	m.copies.compare()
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

// keyNamed finds a declared settings key by its name among every module's
// declarations.
func (m *Module) keyNamed(name string) (decl.Key, bool) {
	for _, d := range m.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Name() == name {
				return k, true
			}
		}
	}
	return nil, false
}

// valueText is a key's value in set as TOML text, for a folder key of the
// folder short; "" for an unset value. Keys are typed; the value is read
// through the key's own For or Get.
func valueText(k decl.Key, set *settings.Set, short string) string {
	v := reflect.ValueOf(k)
	var got []reflect.Value
	if k.Scope() == decl.Folder {
		f := v.MethodByName("For")
		if !f.IsValid() {
			return ""
		}
		got = f.Call([]reflect.Value{reflect.ValueOf(set), reflect.ValueOf(short)})
	} else {
		f := v.MethodByName("Get")
		if !f.IsValid() {
			return ""
		}
		got = f.Call([]reflect.Value{reflect.ValueOf(set)})
	}
	t := v.MethodByName("Text")
	if len(got) != 1 || !t.IsValid() {
		return ""
	}
	out := t.Call(got)
	s, _ := out[0].Interface().(string)
	return s
}

// strings reads a list key declared by any module, by name.
func (m *Module) stringsOf(name string, set *settings.Set, short string) []string {
	k, ok := m.keyNamed(name)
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

// folderPath is a listed folder's path, or the entry's working folder.
func (m *Module) folderPath(short string) (string, bool) {
	if short == core.EntryFolder {
		return m.c.Layout().Entry, true
	}
	set := m.c.Settings()
	if !set.HasFolder(short) {
		return "", false
	}
	k, ok := m.keyNamed("folder.path")
	if !ok {
		return "", false
	}
	if kk, ok := k.(*settings.Key[string]); ok {
		return kk.For(set, short), true
	}
	return "", false
}
