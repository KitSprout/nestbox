// Package capabilities is the warden's module that keeps what each Claude Code
// version can do, of the things nestbox relies on: it declares them with the
// texts of Claude Code that nestbox goes by, takes what the verification of a new
// version found out, and finds out the rest, once, as it does when the warden
// starts for a version that was there before and after a repair of one. Other
// modules ask it (core.Capability). It records and decides nothing: no version is
// put away and no service is held or restarted for what stands here.
package capabilities

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// Name is the module's name.
const Name = "capabilities"

// kindClaude is the kind of version the rows are of.
const kindClaude = "claude"

var migrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE versions_capabilities (
	kind TEXT NOT NULL,
	version TEXT NOT NULL,
	capability TEXT NOT NULL,
	result TEXT NOT NULL,
	found_by TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (kind, version, capability)
);`}}

// Option tunes the module, for tests.
type Option func(*Module)

// WithClaude sets how an executable is asked; the default runs it with the
// warden's environment.
func WithClaude(f func(c core.Core, exe string) (claudecheck.Program, error)) Option {
	return func(m *Module) { m.claude = f }
}

// Module keeps the capabilities of the Claude Code versions.
type Module struct {
	c      core.Core
	claude func(core.Core, string) (claudecheck.Program, error)

	// kept is what is recorded, by version and capability.
	kept map[string]map[string]claudecheck.Finding
	// there are the versions there are, looked when this warden last looked at
	// each, and queue the looks still to come, one after the other.
	there   map[string]bool
	looked  map[string]time.Time
	queue   []look
	looking bool
	// repaired counts the repairs of each version, so that a look begun before
	// one does not count.
	repaired map[string]int
}

// look is a look at a version still to come: at the texts of its program file, or
// at the rest, for which the version is run.
type look struct {
	version string
	texts   bool
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{claude: func(c core.Core, exe string) (claudecheck.Program, error) {
		return claudecli.OfHost(c.Layout(), exe, c.Clock(), c.Log())
	}}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Name is the module's name.
func (*Module) Name() string { return Name }

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Table("versions_capabilities")
	d.Migration(migrations...)
	d.Capability(claudecheck.Capabilities...)
	d.Pattern(claudetext.Patterns...)
}

// Start loads what is recorded and listens for the versions.
func (m *Module) Start(c core.Core) error {
	m.c, m.kept, m.there, m.looked = c, map[string]map[string]claudecheck.Finding{}, map[string]bool{}, map[string]time.Time{}
	m.queue, m.looking, m.repaired = nil, false, map[string]int{}
	if err := m.load(); err != nil {
		return err
	}
	c.Contribute(core.CapabilityReader(m.capability))
	c.On(core.OnNotify(core.NotifyClaudeVersions, core.Observe, func(data any) {
		if list, ok := data.([]core.ClaudeVersion); ok {
			m.versions(list)
		}
	}))
	c.On(core.OnNotify(core.NotifyClaudeChecked, core.Observe, func(data any) {
		if r, ok := data.(core.ClaudeChecked); ok {
			m.there[r.Version] = true
			m.record(r.Version, r.Found)
		}
	}))
	c.On(core.OnNotify(core.NotifyClaudeRepaired, core.Observe, func(data any) {
		if v, ok := data.(string); ok && m.there[v] {
			m.repaired[v]++
			m.forget(v)
			m.look(v)
		}
	}))
	return nil
}

// capability answers core.Capability. A version that is asked for and was not
// looked at is looked at now, and one that gave no answer once more after a
// while.
func (m *Module) capability(version, name string) (claudecheck.Finding, bool) {
	if version == "" {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, true
	}
	f, known := m.kept[version][name]
	at, looked := m.looked[version]
	if !known && !looked || f.By == "" && looked && m.c.Now().Sub(at) >= lookAgain {
		m.there[version] = true
		delete(m.looked, version)
		m.look(version)
	}
	return f, known
}

// lookAgain is how long a version that gave no answer is let be before a
// question has it looked at again.
const lookAgain = 5 * time.Minute

// load reads the rows. One that nothing told, or whose detail cannot be read, is
// left out, so it is found out again.
func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT version, capability, result, found_by, detail FROM versions_capabilities WHERE kind = ?`, kindClaude)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version, detail string
			var f claudecheck.Finding
			if err := rows.Scan(&version, &f.Capability, &f.Result, &f.By, &detail); err != nil {
				return err
			}
			if f.By != "" && (detail == "" || json.Unmarshal([]byte(detail), &f.Detail) == nil) {
				m.keep(version, f)
			}
		}
		return rows.Err()
	})
}

func (m *Module) keep(version string, f claudecheck.Finding) {
	if m.kept[version] == nil {
		m.kept[version] = map[string]claudecheck.Finding{}
	}
	m.kept[version][f.Capability] = f
}

// versions takes the versions there are: what is kept of any other goes, and
// one with something not found out yet is looked at, once in the life of this
// warden.
func (m *Module) versions(list []core.ClaudeVersion) {
	m.there = map[string]bool{}
	for _, v := range list {
		m.there[v.Version] = true
		if v.Usable {
			m.look(v.Version)
		}
	}
	for v := range m.kept {
		if !m.there[v] {
			m.forget(v)
		}
	}
	maps.DeleteFunc(m.looked, func(v string, _ time.Time) bool { return !m.there[v] })
}

// look puts a version in the queue that has something not found out yet. The
// texts of every version come before any command of one: a service's launch spec
// can wait for a text, and the search is short.
func (m *Module) look(version string) {
	if _, looked := m.looked[version]; looked || len(m.missing(version)) == 0 {
		return
	}
	m.looked[version] = m.c.Now()
	i := slices.IndexFunc(m.queue, func(l look) bool { return !l.texts })
	if i < 0 {
		i = len(m.queue)
	}
	m.queue = append(slices.Insert(m.queue, i, look{version, true}), look{version, false})
	m.next()
}

// missing are the capabilities of the version that nothing has told yet.
func (m *Module) missing(version string) []decl.Capability {
	return slices.DeleteFunc(slices.Clone(claudecheck.Capabilities), func(c decl.Capability) bool {
		return m.kept[version][c.Name].By != ""
	})
}

// task is what a worker finds out.
type task struct {
	version, exe string
	of           []decl.Capability
}

// next takes the first look of the queue in a worker, for what is not known of
// the version alone, and then the one behind it.
func (m *Module) next() {
	if m.looking || len(m.queue) == 0 {
		return
	}
	version, texts := m.queue[0].version, m.queue[0].texts
	m.queue = m.queue[1:]
	of := slices.DeleteFunc(m.missing(version), func(c decl.Capability) bool { return (c.Found == decl.FoundByText) != texts })
	if len(of) == 0 {
		m.next()
		return
	}
	m.looking = true
	repaired := m.repaired[version]
	l := task{version, m.c.Layout().ClaudeExe(version), of}
	core.Go(m.c, "look", 0, l, m.find, func(found []claudecheck.Finding, err error) {
		m.looking = false
		if err != nil {
			m.c.Log().WarnErr("capabilities.look", err, "what a Claude Code version can do was not found out; it is tried again at the next start",
				"version", version)
			found = nil
			for _, c := range of { // the look is over: nothing waits for it any longer
				found = append(found, claudecheck.Finding{Capability: c.Name, Result: claudecheck.Unknown})
			}
		}
		if m.there[version] && m.repaired[version] == repaired {
			// What came from a verification meanwhile stands.
			m.record(version, slices.DeleteFunc(found, func(f claudecheck.Finding) bool { return m.kept[version][f.Capability].By != "" }))
		}
		m.next()
	})
}

func (m *Module) find(ctx context.Context, l task) ([]claudecheck.Finding, error) {
	v, err := claudecli.ParseVersion(l.version)
	if err != nil {
		return nil, err
	}
	p, err := m.claude(m.c, l.exe)
	if err != nil {
		return nil, err
	}
	return claudecheck.Find(ctx, p, l.exe, v, l.of)
}

// record keeps what was found out of a version. When it cannot be written it
// counts for this warden, and the next one finds it out again.
func (m *Module) record(version string, found []claudecheck.Finding) {
	if len(found) == 0 {
		return
	}
	var lacks []string
	for _, f := range found {
		m.keep(version, f)
		if f.Result == claudecheck.No {
			lacks = append(lacks, f.Capability)
		}
	}
	at := m.c.Now().UnixMilli()
	m.write(func(tx *store.Tx) error {
		for _, f := range found {
			detail, when := "", at
			if len(f.Detail) > 0 {
				b, _ := json.Marshal(f.Detail)
				detail = string(b)
			}
			if f.By == "" {
				when = 0
			}
			if _, err := tx.Exec(`INSERT INTO versions_capabilities (kind, version, capability, result, found_by, detail, at)
				VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (kind, version, capability) DO UPDATE SET result = excluded.result,
				found_by = excluded.found_by, detail = excluded.detail, at = excluded.at`,
				kindClaude, version, f.Capability, f.Result, f.By, detail, when); err != nil {
				return err
			}
		}
		return nil
	})
	m.c.Services().InvalidateSpecs() // one may have waited for it
	m.c.Log().Info("capabilities.found", "what a Claude Code version can do was found out", "version", version, "lacks", lacks)
}

func (m *Module) forget(version string) {
	delete(m.kept, version)
	delete(m.looked, version)
	m.write(func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM versions_capabilities WHERE kind = ? AND version = ?`, kindClaude, version)
		return err
	})
}

func (m *Module) write(fn func(*store.Tx) error) {
	if err := m.c.Tx(fn); err != nil {
		m.c.Log().WarnErr("capabilities.store", err, "what a Claude Code version can do could not be recorded")
	}
}
