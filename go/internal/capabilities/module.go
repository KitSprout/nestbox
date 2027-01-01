// Package capabilities is the warden's module that keeps what each Claude Code
// version can do, of the things nestbox relies on: it declares them with the
// texts of Claude Code that nestbox goes by, takes what the verification of a new
// version found out, and finds out the rest, as it does when the warden starts for
// a version that was there before and after a repair of one. What was found out
// stands; what gave no answer is looked at again. It keeps too when each text of the
// logs and the output last came under each version, and lists in the status one that
// no longer does (texts.go). Other
// modules ask it (records.Capability), and it tells the user once when a version lacks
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
	"nestbox/internal/core/services"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/releases"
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
ALTER TABLE versions_capabilities ADD COLUMN told TEXT NOT NULL DEFAULT '';`}, {Version: 3, SQL: `
CREATE TABLE capabilities_had (
	capability TEXT PRIMARY KEY,
	version TEXT NOT NULL
);`}, {Version: 4, SQL: `
CREATE TABLE capabilities_texts (
	version TEXT NOT NULL,
	text TEXT NOT NULL,
	matched INTEGER NOT NULL DEFAULT 0,
	ran INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (version, text)
);`}}

// The wordings of claude_capability_lost for the version in use, and for a new one
// where the version in use is below the lowest that nestbox runs, so that the
// setting alone keeps the services off.
const (
	formInUse   = "in_use"
	formNoneRun = "none_run"
	// formOptional is of something that the services do without, or have to where there is
	// no version to go back to.
	formOptional = "optional"
)

// toldLost marks in the row of an optional capability that the user was told.
const toldLost = "lost"

var codeLost = events.Define("claude_capability_lost", events.Record, events.Brief("Claude Code {version} lacks {what}"),
	events.Says("", "Claude Code {version} is not used: it lacks {what}, which {setting} needs.", ""),
	events.Says(formInUse, "Claude Code {version} stays in use, though it lacks {what}, which {setting} needs, so {instead}.", ""),
	events.Says(formNoneRun, "Claude Code {version} is not used: it lacks {what}, which {setting} needs; {in_use} is below the minimum, so no service starts.",
		"Change {setting} so that the services can start."),
	events.Says(formOptional, "Claude Code {version} no longer gives {what}, so {instead}.", ""),
	events.Doc("A Claude Code version lacks something that nestbox uses. Where the services can do without it, the version is used and the event says what holds instead; nestbox status --verbose lists what the version in use lacks. Where the services need it, a new version is then not used, unless there is no other to go back to, and the services stay on the one they have; it is tried again once the settings no longer need what it lacks, or with another nestbox version; when updates are off, once you run nestbox update. The version in use stays in use, and only a service whose setting needs what is lacking starts without it."))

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

// sourceStatus is where the status says that what the version in use lacks comes
// from.
const sourceStatus = "Claude Code capabilities"

// missingRow is something that the Claude Code version in use lacks, as the status
// names it: What says what it is in the user's words, Instead what holds without it.
type missingRow struct {
	Capability string `json:"capability"`
	What       string `json:"what"`
	Instead    string `json:"instead"`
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
	// had is, by capability, the version in use that last had it; "" once one in use
	// was without it, and none while no version in use told.
	had map[string]string
	// tried is when what a version counts as without was last found missing or
	// tried, of what several folders tell.
	tried map[[2]string]time.Time
	// there are the versions there are, looked when this warden last looked at
	// each. The texts of the program files and the commands are looked at beside
	// one another: a service's launch spec can wait for a text, and the search is
	// short, while the commands of another version can take long.
	there           map[string]bool
	looked          map[string]time.Time
	files, commands lane
	// repaired counts the repairs of each version, so that a look begun before
	// one does not count.
	repaired map[string]int
	// texts is when each text was last seen under each version, by both, and written
	// when that was last written.
	texts   map[string]map[string]*textSeen
	written time.Time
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
	d.Table("versions_capabilities", "capabilities_had", "capabilities_texts")
	d.Migration(migrations...)
	d.Capability(claudecheck.Capabilities...)
	d.Pattern(claudetext.Patterns...)
	d.Code(codeLost)
	d.Limit(limitSilent)
}

// Start loads what is recorded and listens for the versions.
func (m *Module) Start(c core.Core) error {
	m.c, m.kept, m.there, m.looked = c, map[string]map[string]claudecheck.Finding{}, map[string]bool{}, map[string]time.Time{}
	m.told, m.had = map[string]map[string][]string{}, map[string]string{}
	m.tried = map[[2]string]time.Time{}
	m.files, m.commands, m.repaired = lane{}, lane{}, map[string]int{}
	m.texts, m.written = map[string]map[string]*textSeen{}, time.Time{}
	if err := m.load(); err != nil {
		return err
	}
	c.Contribute(core.CapabilityReader(m.capability))
	c.Contribute(core.StatusPart(func(b *statusdoc.Builder) {
		b.Host("claude_code.missing", m.lacks(c.Facts().ClaudeInUse()), sourceStatus)
		m.listSilent(b)
	}))
	c.On(core.OnNotify(services.NotifyTexts, core.Observe, func(data any) {
		if t, ok := data.(services.Texts); ok {
			m.sawTexts(t)
		}
	}))
	c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Observe, func(data any) {
		if s, ok := data.(core.CapabilitySeen); ok {
			m.seen(s)
		}
	}))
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
			m.forgetExecutable(v)
			m.look(v)
		}
	}))
	return nil
}

// capability answers records.Capability. A version that is asked for and was not
// looked at is looked at now, and one that gave no answer once more after a
// while.
func (m *Module) capability(version, name string) (claudecheck.Finding, bool) {
	if version == "" {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, true
	}
	f, known := m.kept[version][name]
	d, _ := claudecheck.Of(name)
	if d.ByFolders && f.Result == claudecheck.No {
		f.Try, f.Tried = func() bool { return m.try(version, name) }, m.tried[[2]string{version, name}]
	}
	if !known && d.Name != "" && !d.Found.OfExecutable() {
		return claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}, true // until it is seen at work
	}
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
		rows, err := tx.Query(`SELECT version, capability, result, found_by, detail, told, at FROM versions_capabilities WHERE kind = ?`, kindClaude)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version, detail, told string
			var at int64
			var f claudecheck.Finding
			if err := rows.Scan(&version, &f.Capability, &f.Result, &f.By, &detail, &told, &at); err != nil {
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
				if f.Result == claudecheck.No {
					m.tried[[2]string{version, f.Capability}] = time.UnixMilli(at)
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := m.loadHad(tx); err != nil {
			return err
		}
		return m.loadTexts(tx)
	})
}

func (m *Module) loadHad(tx *store.Tx) error {
	rows, err := tx.Query(`SELECT capability, version FROM capabilities_had`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var capability, version string
		if err := rows.Scan(&capability, &version); err != nil {
			return err
		}
		m.had[capability] = version
	}
	return rows.Err()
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
// need, once while the version is new and once while it is in use, and of the
// version in use for each that they do without.
func (m *Module) tell(version string) {
	if version == "" {
		return
	}
	if version == m.c.Facts().ClaudeInUse() {
		m.tellOptional(version)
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
			m.c.Emit(codeLost, o)
			return m.saveTold(tx, version, l.Capability)
		})
	}
}

// tellOptional records an event for each optional thing that the version in use
// lacks and the one before had, or that its services were seen without: until that
// it counted as there. Each is told once for a version, also where the version
// comes into use again.
func (m *Module) tellOptional(version string) {
	for _, c := range claudecheck.Capabilities {
		f := m.kept[version][c.Name]
		if c.Lost == "" || f.By == "" || f.Result == claudecheck.Unknown {
			continue
		}
		before, known := m.had[c.Name]
		if f.Result == claudecheck.Yes {
			if before != version {
				m.write(func(tx *store.Tx) error { return m.saveHad(tx, c.Name, version) })
			}
			continue
		}
		told := m.told[version][c.Name]
		tell := (before != "" || c.Found == decl.FoundByTrial || c.ByFolders) && !slices.Contains(told, toldLost)
		if known && before == "" || before != "" && releases.Compare(version, before) < 0 {
			continue // a way back: what only the later one had was no loss of this one
		}
		if tell {
			m.keepTold(version, c.Name, append(slices.Clone(told), toldLost))
		}
		m.write(func(tx *store.Tx) error {
			if tell {
				m.c.Emit(codeLost, events.Occurrence{Key: version, Form: formOptional, Fields: map[string]string{
					"version": version, "capability": c.Name, "what": c.Lost, "instead": c.Instead}})
				if err := m.saveTold(tx, version, c.Name); err != nil {
					return err
				}
			}
			return m.saveHad(tx, c.Name, "")
		})
	}
}

// saveHad keeps the version in use that has a capability, "" for one without it.
func (m *Module) saveHad(tx *store.Tx, capability, version string) error {
	m.had[capability] = version
	_, err := tx.Exec(`INSERT INTO capabilities_had (capability, version) VALUES (?, ?)
		ON CONFLICT (capability) DO UPDATE SET version = excluded.version`, capability, version)
	return err
}

// saveTold writes what the user was told of a capability into its row.
func (m *Module) saveTold(tx *store.Tx, version, capability string) error {
	b, _ := json.Marshal(m.told[version][capability])
	_, err := tx.Exec(`UPDATE versions_capabilities SET told = ? WHERE kind = ? AND version = ? AND capability = ?`,
		string(b), kindClaude, version, capability)
	return err
}

// lacks lists what the version is known to lack, for the status: what the settings
// need first. One that no version is known to have is left out until one had it.
func (m *Module) lacks(version string) []missingRow {
	out := []missingRow{}
	for _, l := range claudecheck.Each(claudecheck.Lacking(m.needs(m.c.Settings()), func(name string) claudecheck.Finding { return m.kept[version][name] })) {
		out = append(out, missingRow{Capability: l.Capability, What: l.What, Instead: instead(l)})
	}
	for _, c := range claudecheck.Capabilities {
		f := m.kept[version][c.Name]
		if c.Lost == "" || f.By == "" || f.Result != claudecheck.No || c.Awaited && !m.everHad(version, c.Name) {
			continue
		}
		out = append(out, missingRow{Capability: c.Name, What: c.Lost, Instead: c.Instead})
	}
	return out
}

// everHad says that a version there is has the capability, or that the user was told
// that the version lost it.
func (m *Module) everHad(version, capability string) bool {
	for _, of := range m.kept {
		if of[capability].Result == claudecheck.Yes {
			return true
		}
	}
	return m.had[capability] != "" || slices.Contains(m.told[version][capability], toldLost)
}

// seen takes what another module saw a version do. What was there once counts from
// then on; that something is missing counts only where nothing told that the version
// has it, unless it is one that varies, since a version does not change: a use
// without it had a cause of its own. NoLonger says that what it had before is over.
func (m *Module) seen(s core.CapabilitySeen) {
	c, ok := claudecheck.Of(s.Capability)
	old := m.kept[s.Version][s.Capability]
	if !ok || !m.there[s.Version] || !s.There && old.Result == claudecheck.Yes && !c.Varies && !s.NoLonger {
		return
	}
	f := claudecheck.Finding{Capability: s.Capability, Result: claudecheck.No, By: c.Found, Detail: old.Detail}
	if s.There {
		f.Result = claudecheck.Yes
	}
	if c.ByFolders {
		if f, ok = m.byFolders(s, old, f); !ok {
			return
		}
	} else if f.Result == old.Result {
		return
	}
	m.save(s.Version, []claudecheck.Finding{f})
	if f.Result == old.Result {
		return
	}
	m.c.Log().Info("capabilities.seen", "a Claude Code version showed at work what it can do", "version", s.Version,
		"capability", s.Capability, "there", s.There, "folder", s.Folder)
	if s.Version == m.c.Facts().ClaudeInUse() {
		m.tell(s.Version)
	}
}

const (
	// lineFailLimit is in how many different folders a use has to fail, with no
	// success between them, before a version counts as without it.
	//
	//nestbox:fixed line_fail_limit
	lineFailLimit = 2
	// linePassOver is how often one use on the host tries again what the version
	// counts as without.
	//
	//nestbox:fixed line_pass_over
	linePassOver = 24 * time.Hour
)

// byFolders is what a use makes of a capability that several folders tell, f being
// what it would be by itself: a failure counts its folder, once, and only as many
// folders as lineFailLimit make it missing; a success forgets them. ok is false
// where nothing changes.
func (m *Module) byFolders(s core.CapabilitySeen, old, f claudecheck.Finding) (_ claudecheck.Finding, ok bool) {
	if s.There {
		f.Detail = nil
		return f, old.Result != claudecheck.Yes || len(old.Detail) > 0
	}
	if old.Result == claudecheck.No || slices.Contains(old.Detail, s.Folder) || s.Folder == "" {
		return f, false
	}
	f.Detail = append(slices.Clone(old.Detail), s.Folder)
	if len(f.Detail) < lineFailLimit {
		f.Result = claudecheck.Unknown
		if old.Result != "" {
			f.Result = old.Result
		}
	}
	return f, true
}

// try takes the one try in linePassOver of what the version counts as without.
func (m *Module) try(version, capability string) bool {
	key := [2]string{version, capability}
	now := m.c.Now()
	if last, ok := m.tried[key]; ok && now.Sub(last) < linePassOver {
		return false
	}
	m.tried[key] = now
	m.write(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE versions_capabilities SET at = ? WHERE kind = ? AND version = ? AND capability = ?`,
			now.UnixMilli(), kindClaude, version, capability)
		return err
	})
	return true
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
	m.forgetTexts()
}

// look has a version looked at that has something not found out yet.
func (m *Module) look(version string) {
	if _, looked := m.looked[version]; looked || len(m.missing(version)) == 0 {
		return
	}
	m.looked[version] = m.c.Now()
	for _, l := range []*lane{&m.files, &m.commands} {
		l.queue = append(l.queue, version)
		m.next(l)
	}
}

// missing are the capabilities of the version that its executable tells and nothing
// has told yet.
func (m *Module) missing(version string) []decl.Capability {
	return slices.DeleteFunc(claudecheck.OfExecutable(), func(c decl.Capability) bool {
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
	if l == &m.files {
		name = "texts"
	}
	l.queue = l.queue[1:]
	of := slices.DeleteFunc(m.missing(version), func(c decl.Capability) bool { return (c.Found == decl.FoundByText) != (l == &m.files) })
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
		if f.By == "" && f.Capability == "keep_environment" {
			m.c.Log().Warn("capabilities.look", "file_read", "the Claude Code program file could not be read; its services start as the settings say",
				"version", version)
		}
		if f.Result == claudecheck.No {
			lacks = append(lacks, f.Capability)
		}
	}
	m.save(version, found)
	m.c.Services().InvalidateSpecs() // one may have waited for it
	m.c.Log().Info("capabilities.found", "what a Claude Code version can do was found out", "version", version, "lacks", lacks)
}

// save keeps findings of a version and writes them.
func (m *Module) save(version string, found []claudecheck.Finding) {
	at := m.c.Now().UnixMilli()
	for _, f := range found {
		m.keep(version, f)
		if f.Result == claudecheck.No {
			m.tried[[2]string{version, f.Capability}] = m.c.Now()
		}
	}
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
}

// forgetExecutable lets go of what the executable of a version, which was damaged,
// did not have: what it had, the repaired one has too. What the user was told
// stays, so that it is not told again.
func (m *Module) forgetExecutable(version string) {
	of := slices.DeleteFunc(claudecheck.OfExecutable(), func(c decl.Capability) bool { return m.kept[version][c.Name].Result == claudecheck.Yes })
	for _, c := range of {
		delete(m.kept[version], c.Name)
	}
	delete(m.looked, version)
	m.write(func(tx *store.Tx) error {
		for _, c := range of {
			if _, err := tx.Exec(`UPDATE versions_capabilities SET result = ?, found_by = '', detail = '', at = 0
				WHERE kind = ? AND version = ? AND capability = ?`, claudecheck.Unknown, kindClaude, version, c.Name); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Module) forget(version string) {
	delete(m.kept, version)
	delete(m.told, version)
	delete(m.looked, version)
	maps.DeleteFunc(m.tried, func(k [2]string, _ time.Time) bool { return k[0] == version })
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
