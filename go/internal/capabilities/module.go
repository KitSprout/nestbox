// Package capabilities is the warden's module that keeps what each Claude Code
// version can do, of the things nestbox relies on: it declares them with the
// texts of Claude Code that nestbox goes by, takes what the verification of a new
// version found out, and finds out the rest, as it does when the warden starts for
// a version that was there before and after a repair of one. What was found out
// stands; what gave no answer is looked at again. Other
// modules ask it (core.Capability), and it tells the user once when a version lacks
// what the services need. It decides nothing: whether a version is used is the
// matter of the module that owns the versions, and no service is held or
// restarted for what stands here.
package capabilities

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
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
);`}, {Version: 2, SQL: `
ALTER TABLE versions_capabilities ADD COLUMN told TEXT NOT NULL DEFAULT '';`}}

// The wordings of claude_capability_lost for the version in use, and for a new one
// where the version in use is below the lowest that nestbox runs, so that the
// setting alone keeps the services off.
const (
	formInUse   = "in_use"
	formNoneRun = "none_run"
)

var codeLost = events.Define("claude_capability_lost", events.Record, events.Brief("Claude Code {version} lacks {what}"),
	events.Says("", "Claude Code {version} is not used: it lacks {what}, which {setting} needs.", ""),
	events.Says(formInUse, "Claude Code {version} stays in use, though it lacks {what}, which {setting} needs; {instead}.", ""),
	events.Says(formNoneRun, "Claude Code {version} is not used: it lacks {what}, which {setting} needs; {in_use} is below the minimum, so no service starts.",
		"Change {setting} so that the services can start."),
	events.Doc("A Claude Code version lacks something that the services need. A new version is then not used, and the services stay on the one they have; it is tried again once the settings no longer need what it lacks, or with another nestbox version; when updates are off, once you run nestbox update run. The version in use stays in use, and only a service whose setting needs what is lacking starts without it."))

// instead is what holds where the version in use lacks l.
func instead(l claudecheck.Lack) string {
	switch {
	case strings.HasSuffix(l.Key, ".create_session"):
		return "the service starts with a session of its own"
	case l.Capability == "login_state":
		return "whether you are logged in is not known"
	case l.Key == "":
		return "a service may not start"
	}
	return "a service that does not start with it starts without it"
}

// Option tunes the module, for tests.
type Option func(*Module)

// WithClaude sets how an executable is asked; the default runs it with the
// warden's environment.
func WithClaude(f func(c core.Core, exe string) (claudecheck.Program, error)) Option {
	return func(m *Module) { m.claude = f }
}

// WithNeeds sets what a version has to have for the services to start as the
// settings say; the default is what nestbox needs whatever they say.
func WithNeeds(f func(*settings.Set) []claudecheck.Need) Option {
	return func(m *Module) { m.needs = f }
}

// Module keeps the capabilities of the Claude Code versions.
type Module struct {
	c      core.Core
	claude func(core.Core, string) (claudecheck.Program, error)
	needs  func(*settings.Set) []claudecheck.Need

	// kept is what is recorded, by version and capability.
	kept map[string]map[string]claudecheck.Finding
	// told is what the user was told that a version lacks, by the same.
	told map[string]map[string][]string
	// there are the versions there are, looked when this warden last looked at
	// each. The texts of the program files and the commands are looked at beside
	// one another: a service's launch spec can wait for a text, and the search is
	// short, while the commands of another version can take long.
	there           map[string]bool
	looked          map[string]time.Time
	texts, commands lane
	// repaired counts the repairs of each version, so that a look begun before
	// one does not count.
	repaired map[string]int
}

// lane is the versions still to be looked at in one way, one after the other.
type lane struct {
	queue []string
	busy  bool
}

// New returns the module.
func New(opts ...Option) *Module {
	m := &Module{needs: func(*settings.Set) []claudecheck.Need { return claudecheck.Always() }, claude: func(c core.Core, exe string) (claudecheck.Program, error) {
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
	d.Code(codeLost)
}

// Start loads what is recorded and listens for the versions.
func (m *Module) Start(c core.Core) error {
	m.c, m.kept, m.there, m.looked = c, map[string]map[string]claudecheck.Finding{}, map[string]bool{}, map[string]time.Time{}
	m.told = map[string]map[string][]string{}
	m.texts, m.commands, m.repaired = lane{}, lane{}, map[string]int{}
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
			m.tell(r.Version)
		}
	}))
	inUse := func() { m.tell(c.Facts().ClaudeInUse()) }
	c.On(core.OnFact(facts.FactClaudeInUse, core.Report, func(facts.Change) { inUse() }))
	c.On(core.OnNotify(core.NotifySettings, core.Report, func(any) { inUse() }))
	c.At(c.Now(), core.Report, "capabilities.tell", inUse)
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
// left out, so it is found out again; so is a text that was not in a program file
// that is there, since the file may have been damaged and put right since.
func (m *Module) load() error {
	return m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT version, capability, result, found_by, detail, told FROM versions_capabilities WHERE kind = ?`, kindClaude)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version, detail, told string
			var f claudecheck.Finding
			if err := rows.Scan(&version, &f.Capability, &f.Result, &f.By, &detail, &told); err != nil {
				return err
			}
			if told != "" {
				var what []string
				if json.Unmarshal([]byte(told), &what) == nil {
					m.keepTold(version, f.Capability, what)
				}
			}
			if f.By == decl.FoundByText && f.Result == claudecheck.No {
				if _, err := os.Lstat(m.c.Layout().ClaudeExe(version)); err == nil {
					continue
				}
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

func (m *Module) keepTold(version, capability string, what []string) {
	if m.told[version] == nil {
		m.told[version] = map[string][]string{}
	}
	m.told[version][capability] = what
}

// tell records an event for each thing that the version lacks and the services
// need, once while the version is new and once while it is in use.
func (m *Module) tell(version string) {
	if version == "" {
		return
	}
	lacking := claudecheck.Lacking(m.needs(m.c.Settings()), func(name string) claudecheck.Finding { return m.kept[version][name] })
	for _, l := range claudecheck.Each(lacking) {
		told := m.told[version][l.Capability]
		inUse, mark := version == m.c.Facts().ClaudeInUse(), l.What
		if inUse {
			mark = formInUse + ": " + mark
		}
		if slices.Contains(told, mark) {
			continue
		}
		told = append(slices.Clone(told), mark)
		o := events.Occurrence{Key: version, Fields: map[string]string{"version": version, "capability": l.Capability, "what": l.What, "setting": l.By}}
		if !inUse && l.Key != "" && belowMinimum(m.c.Facts().ClaudeInUse()) {
			o.Form, o.Fields["in_use"] = formNoneRun, m.c.Facts().ClaudeInUse()
		}
		if inUse {
			o.Form, o.Fields["instead"] = formInUse, instead(l)
		}
		m.keepTold(version, l.Capability, told)
		m.write(func(tx *store.Tx) error {
			b, _ := json.Marshal(told)
			m.c.Emit(codeLost, o)
			_, err := tx.Exec(`UPDATE versions_capabilities SET told = ? WHERE kind = ? AND version = ? AND capability = ?`,
				string(b), kindClaude, version, l.Capability)
			return err
		})
	}
}

func belowMinimum(version string) bool {
	v, err := claudecli.ParseVersion(version)
	return err == nil && v.Less(claudecli.MinVersion)
}

// versions takes the versions there are: what is kept of any other goes, and
// one with something not found out yet is looked at, unless this warden did.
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

// look has a version looked at that has something not found out yet.
func (m *Module) look(version string) {
	if _, looked := m.looked[version]; looked || len(m.missing(version)) == 0 {
		return
	}
	m.looked[version] = m.c.Now()
	for _, l := range []*lane{&m.texts, &m.commands} {
		l.queue = append(l.queue, version)
		m.next(l)
	}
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

// next looks at the first version of the lane in a worker, for what is not known
// of it alone, and then at the one behind it.
func (m *Module) next(l *lane) {
	if l.busy || len(l.queue) == 0 {
		return
	}
	version, name := l.queue[0], "commands"
	if l == &m.texts {
		name = "texts"
	}
	l.queue = l.queue[1:]
	of := slices.DeleteFunc(m.missing(version), func(c decl.Capability) bool { return (c.Found == decl.FoundByText) != (l == &m.texts) })
	if len(of) == 0 {
		m.next(l)
		return
	}
	l.busy = true
	repaired := m.repaired[version]
	t := task{version, m.c.Layout().ClaudeExe(version), of}
	core.Go(m.c, "capabilities."+name, 0, t, m.find, func(found []claudecheck.Finding, err error) {
		l.busy = false
		if err != nil {
			m.c.Log().WarnErr("capabilities.look", err, "what a Claude Code version can do was not found out; it is tried again later",
				"version", version)
			found = nil
			for _, c := range of { // the look is over: nothing waits for it any longer
				found = append(found, claudecheck.Finding{Capability: c.Name, Result: claudecheck.Unknown})
			}
		}
		if m.there[version] && m.repaired[version] == repaired {
			// What came from a verification meanwhile stands.
			m.record(version, slices.DeleteFunc(found, func(f claudecheck.Finding) bool { return m.kept[version][f.Capability].By != "" }))
			if version == m.c.Facts().ClaudeInUse() {
				m.tell(version)
			}
		}
		m.next(l)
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
		if f.By == "" && f.Capability == "keep_environment" {
			m.c.Log().Warn("capabilities.look", "file_read", "the Claude Code program file could not be read; its services start as the settings say",
				"version", version)
		}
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
	delete(m.told, version)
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
