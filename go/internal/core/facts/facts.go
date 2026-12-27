// Package facts holds the facts more than one module needs: per folder, per
// session and for the host. Modules read them through Facts and
// write the ones they own with Publish on their core handle, which takes an
// Update made by the Set helpers here and checks the writer; the core writes
// the rest itself through a Table, which only it holds.
package facts

import (
	"slices"
	"sort"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// Fact names one of the facts more than one module needs. Each fact has one
// writer, the first module that writes it, except busy, which is the "or" of
// its declared sources. Adding a fact is a change of the core.
type Fact int

const (
	FactService         Fact = iota + 1 // per folder: the keeper's process state (written by the core)
	FactKeeper                          // the keeper itself: state, version, trial (written by the core)
	FactSpec                            // per folder: the launch spec the keeper holds, the running spec (written by the core)
	FactOnline                          // per folder: the online verdict
	FactBusy                            // per folder: busy or idle, the "or" of the busy sources
	FactClaudeVersion                   // per folder: the Claude Code version in use
	FactLogin                           // host: whether the login is valid
	FactEnabled                         // per folder: listed and enabled, or disabled
	FactPathPresent                     // per folder: whether its path exists
	FactSettingsVersion                 // host: the confirmed settings version
	FactPluginHealthy                   // per folder: whether the hook program runs
	FactReadOthers                      // per session: this turn read other sessions' text
	FactPluginBehind                    // per folder: its plugin speaks an older protocol than the warden serves (written by the core)
	FactSession                         // per session: its address and titles as nestbox knows them
	FactRestartBlock                    // per source: a job under way that no service may be restarted during (any module writes its own)
	FactNetwork                         // host: whether the network probe reaches the backend
	// Extensions' background services are kept apart from the folders', so
	// that nothing that goes by folder sees them; their key is the keeper's
	// (ipc.ExtensionKey).
	FactExtService  // per extension service: the keeper's process state (written by the core)
	FactExtSpec     // per extension service: the launch spec the keeper holds (written by the core)
	FactSwitch      // host: the last switch of versions as its journal had it when last read (written by the core)
	FactClaudeInUse // host: the Claude Code version a service is started with now
)

var factNames = map[Fact]string{
	FactService: "service", FactKeeper: "keeper", FactSpec: "spec", FactOnline: "online", FactBusy: "busy",
	FactClaudeVersion: "claude_version", FactLogin: "login", FactEnabled: "enabled",
	FactPathPresent: "path_present", FactSettingsVersion: "settings_version",
	FactPluginHealthy: "plugin_healthy", FactReadOthers: "read_others", FactPluginBehind: "plugin_behind",
	FactSession: "session", FactRestartBlock: "restart_block", FactNetwork: "network",
	FactExtService: "ext_service", FactExtSpec: "ext_spec", FactSwitch: "switch",
	FactClaudeInUse: "claude_in_use",
}

func (f Fact) String() string { return factNames[f] }

// Change is one change of a fact: Key is the folder or session, ""
// for a host fact; Old and New are the values (nil when absent).
type Change struct {
	Fact     Fact
	Key      string
	Old, New any
}

// Verdict is a folder's online state and its reason code. Limited marks an
// online verdict given on the process and the probe alone: the service's
// status lines and debug log could not be read.
type Verdict struct {
	State   string
	Reason  string
	Limited bool
}

// ReasonAlreadyServed is the reason of a folder that is starting while Claude
// Code refuses its service because it still holds the folder as served, as it
// does for some minutes after a service changed whether it starts with a
// session. No start option and no version is the cause.
const ReasonAlreadyServed = "already_served"

// KeeperInfo is what the warden knows of the keeper.
type KeeperInfo struct {
	State           string // KeeperUnknown, KeeperRunning or KeeperUnresponsive
	Since           time.Time
	Version         string
	KnownGoodWarden string
	Trial           *ipc.KeeperTrial
	WardenTrialEnds time.Time // when the warden on trial becomes known-good; zero when not known
}

// Keeper states as the warden sees them.
const (
	KeeperUnknown      = "unknown"      // no hello yet
	KeeperRunning      = "running"      // it said hello and answers health
	KeeperUnresponsive = "unresponsive" // a health check went unanswered
)

// BusySource is one source of the busy fact: sessions now, one-shot
// runs later. A folder is idle only when every declared source says so.
type BusySource string

const (
	BusySessions BusySource = "sessions"
	BusyRuns     BusySource = "runs"
)

// Facts reads the facts; any module may. It has no writes: those go through
// a module's core handle (Publish), or the core's Table.
type Facts struct {
	values  map[Fact]map[string]any
	busy    map[string]map[BusySource]bool // folder -> source -> busy
	sources []BusySource
}

// Table is the facts with their writes, held by the core alone.
type Table struct{ Facts }

// NewTable makes an empty table.
func NewTable() *Table {
	return &Table{Facts{values: map[Fact]map[string]any{}, busy: map[string]map[BusySource]bool{}}}
}

func (f *Facts) get(fact Fact, key string) (any, bool) {
	v, ok := f.values[fact][key]
	return v, ok
}

// Set stores a value and reports the change, or nil when nothing changed.
func (f *Table) Set(fact Fact, key string, v any) *Change {
	m := f.values[fact]
	if m == nil {
		m = map[string]any{}
		f.values[fact] = m
	}
	old, had := m[key]
	if had && equalFact(old, v) {
		return nil
	}
	m[key] = v
	return &Change{Fact: fact, Key: key, Old: old, New: v}
}

// Unset forgets a value and reports the change, or nil when there was none.
func (f *Table) Unset(fact Fact, key string) *Change {
	old, had := f.values[fact][key]
	if !had {
		return nil
	}
	delete(f.values[fact], key)
	return &Change{Fact: fact, Key: key, Old: old}
}

func equalFact(a, b any) bool {
	switch x := a.(type) {
	case ipc.ServiceProc:
		y, ok := b.(ipc.ServiceProc)
		return ok && sameProc(x, y)
	case ipc.LaunchSpec:
		y, ok := b.(ipc.LaunchSpec)
		return ok && x.Folder == y.Folder && x.SpecID == y.SpecID
	case KeeperInfo:
		y, ok := b.(KeeperInfo)
		return ok && x.State == y.State && x.Version == y.Version && x.KnownGoodWarden == y.KnownGoodWarden &&
			x.Since.Equal(y.Since) && x.WardenTrialEnds.Equal(y.WardenTrialEnds) && x.Trial == nil && y.Trial == nil
	}
	return a == b
}

func sameProc(a, b ipc.ServiceProc) bool {
	ae, be := -1000, -1000
	if a.ExitCode != nil {
		ae = *a.ExitCode
	}
	if b.ExitCode != nil {
		be = *b.ExitCode
	}
	return a.Folder == b.Folder && a.State == b.State && a.PID == b.PID && a.PGID == b.PGID &&
		a.Start.Equal(b.Start) && ae == be && a.Signal == b.Signal && a.Restarts == b.Restarts &&
		a.Since.Equal(b.Since) && a.SpecID == b.SpecID
}

// Service is the keeper's last report of the folder's service process.
func (f *Facts) Service(folder string) (ipc.ServiceProc, bool) {
	v, ok := f.get(FactService, folder)
	if !ok {
		return ipc.ServiceProc{}, false
	}
	return v.(ipc.ServiceProc), true
}

// ExtService is the keeper's last report of an extension's background
// service, by its key.
func (f *Facts) ExtService(key string) (ipc.ServiceProc, bool) {
	v, ok := f.get(FactExtService, key)
	if !ok {
		return ipc.ServiceProc{}, false
	}
	return v.(ipc.ServiceProc), true
}

// ExtSpec is the launch spec the keeper holds for an extension's background
// service, by its key.
func (f *Facts) ExtSpec(key string) (ipc.LaunchSpec, bool) {
	v, ok := f.get(FactExtSpec, key)
	if !ok {
		return ipc.LaunchSpec{}, false
	}
	return v.(ipc.LaunchSpec), true
}

// Keeper is what the warden knows of the keeper.
func (f *Facts) Keeper() KeeperInfo {
	v, ok := f.get(FactKeeper, "")
	if !ok {
		return KeeperInfo{State: KeeperUnknown}
	}
	return v.(KeeperInfo)
}

// Spec is the launch spec the keeper holds for the folder: the one its
// service runs, or starts with next. The keeper names its specs in its hello;
// after that it is what the warden last sent. ok is false when the keeper
// holds none.
func (f *Facts) Spec(folder string) (ipc.LaunchSpec, bool) {
	v, ok := f.get(FactSpec, folder)
	if !ok {
		return ipc.LaunchSpec{}, false
	}
	return v.(ipc.LaunchSpec), true
}

// SpecID is the id of the spec the keeper holds for the folder; "" when it
// holds none.
func (f *Facts) SpecID(folder string) string {
	s, _ := f.Spec(folder)
	return s.SpecID
}

// Online is the folder's verdict; the zero value when none was given.
func (f *Facts) Online(folder string) Verdict {
	v, _ := f.get(FactOnline, folder)
	o, _ := v.(Verdict)
	return o
}

// Busy reports whether the folder is busy. A folder is busy until every
// declared busy source has said it is idle, and busy when no source is
// declared at all: actions waiting for idle keep waiting, and "now" is always
// available.
func (f *Facts) Busy(folder string) bool {
	if len(f.sources) == 0 {
		return true
	}
	m := f.busy[folder]
	for _, s := range f.sources {
		b, ok := m[s]
		if !ok || b {
			return true
		}
	}
	return false
}

// AllIdle reports whether every enabled folder is idle.
func (f *Facts) AllIdle() bool {
	for _, folder := range f.Folders() {
		if en, _ := f.Enabled(folder); en && f.Busy(folder) {
			return false
		}
	}
	return true
}

// ClaudeVersion is the Claude Code version the folder's service runs; "" when
// unknown.
func (f *Facts) ClaudeVersion(folder string) string {
	v, _ := f.get(FactClaudeVersion, folder)
	s, _ := v.(string)
	return s
}

// ClaudeInUse is the Claude Code version a service is started with now; ""
// when there is none, or when that is not known.
func (f *Facts) ClaudeInUse() string {
	v, _ := f.get(FactClaudeInUse, "")
	s, _ := v.(string)
	return s
}

// Login reports whether the login is valid, and whether that is known.
func (f *Facts) Login() (valid, known bool) {
	v, ok := f.get(FactLogin, "")
	if !ok {
		return false, false
	}
	return v.(bool), true
}

// Network reports whether the network probe reaches the backend, and
// whether that is known.
func (f *Facts) Network() (reachable, known bool) {
	v, ok := f.get(FactNetwork, "")
	if !ok {
		return false, false
	}
	return v.(bool), true
}

// Enabled reports whether the folder is enabled, and whether it is known at
// all: a folder the core knows is listed (or is the entry).
func (f *Facts) Enabled(folder string) (enabled, known bool) {
	v, ok := f.get(FactEnabled, folder)
	if !ok {
		return false, false
	}
	return v.(bool), true
}

// Folders lists the known folders (the entry included), sorted.
func (f *Facts) Folders() []string {
	var out []string
	for k := range f.values[FactEnabled] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PathPresent reports whether the folder's path exists; true when unknown.
func (f *Facts) PathPresent(folder string) bool {
	v, ok := f.get(FactPathPresent, folder)
	if !ok {
		return true
	}
	return v.(bool)
}

// SettingsVersion is the version of the confirmed settings in force.
func (f *Facts) SettingsVersion() string {
	v, _ := f.get(FactSettingsVersion, "")
	s, _ := v.(string)
	return s
}

// PluginHealthy reports whether the folder's hook program runs; true when
// unknown.
func (f *Facts) PluginHealthy(folder string) bool {
	v, ok := f.get(FactPluginHealthy, folder)
	if !ok {
		return true
	}
	return v.(bool)
}

// PluginBehind reports whether the folder's plugin last sent a request of a
// protocol older than the warden serves, and none newer since: its service
// needs a restart to load the current plugin.
func (f *Facts) PluginBehind(folder string) bool {
	v, _ := f.get(FactPluginBehind, folder)
	b, _ := v.(bool)
	return b
}

// ReadOthers reports whether the session read other sessions' text
// in its current turn.
func (f *Facts) ReadOthers(session string) bool {
	v, _ := f.get(FactReadOthers, session)
	b, _ := v.(bool)
	return b
}

// RestartBlocked reports whether some source says a restart at once would
// cut a job short: a login renewal waiting for its code, a running backup.
func (f *Facts) RestartBlocked() bool {
	for _, v := range f.values[FactRestartBlock] {
		if b, _ := v.(bool); b {
			return true
		}
	}
	return false
}

// RestartBlockers names the sources that say so, sorted.
func (f *Facts) RestartBlockers() []string {
	var out []string
	for source, v := range f.values[FactRestartBlock] {
		if b, _ := v.(bool); b {
			out = append(out, source)
		}
	}
	sort.Strings(out)
	return out
}

// SwitchRecord is the value of FactSwitch: the journal, and whether the keeper
// has a part in the switch by now. One that install has written and nobody has
// taken over may end without the warden hearing of it.
type SwitchRecord struct {
	Journal *switchlog.Journal
	Taken   bool
}

// Switch is the last switch of versions, under way or ended; nil when the host
// has none on record. It is shared: nobody changes it.
func (f *Facts) Switch() *switchlog.Journal {
	v, _ := f.get(FactSwitch, "")
	r, _ := v.(SwitchRecord)
	return r.Journal
}

// Switching is the switch of nestbox under way that the keeper has taken over;
// nil when there is none. One that is still being checked, or waits for
// somebody to take it over, has not begun.
func (f *Facts) Switching() *switchlog.Journal {
	v, _ := f.get(FactSwitch, "")
	if r, _ := v.(SwitchRecord); r.Taken && r.Journal.Begun() {
		return r.Journal
	}
	return nil
}

// Restarting is Switching in the stages that stop and start everything; nil
// otherwise.
func (f *Facts) Restarting() *switchlog.Journal {
	if j := f.Switching(); j != nil && (j.Stage == switchlog.StageKeeper || j.Stage == switchlog.StageStart) {
		return j
	}
	return nil
}

// JobsWait says whether a job that may not be cut short, asked for now, has to
// wait for the end of a switch of versions; one that waits for idle folders
// lets it run.
func (f *Facts) JobsWait() bool {
	j := f.Switching()
	return j != nil && (j.WaitingFor == nil || j.WaitingFor.What != switchlog.WaitIdle)
}

// SetRestartBlock writes one source's view: whether a job under way keeps
// services from restarting at once.
func SetRestartBlock(source string, blocked bool) Update {
	return Update{fact: FactRestartBlock, key: source, value: blocked}
}

// declareSource adds a busy source.
func (f *Table) declareSource(s BusySource) {
	if !slices.Contains(f.sources, s) {
		f.sources = append(f.sources, s)
	}
}

// Session is what nestbox knows of one session of a service, for
// the modules that show it or answer its hooks.
type Session struct {
	ID      string // the backend id (or "pid:<n>")
	Folder  string
	Address string // <host>/<name>/<seq>; "" for one opened by hand
	Title   string
	// HookTitle is the title the answer to the hook now being handled
	// gives Claude Code (session start, the first prompt); "" for none.
	HookTitle string
	// AskTitle says the session-start text asks the session to set
	// its own title with its title tool (Claude Code too old for HookTitle).
	AskTitle bool
}

// Session reads what nestbox knows of a session.
func (f *Facts) Session(session string) (Session, bool) {
	v, ok := f.get(FactSession, session)
	if !ok {
		return Session{}, false
	}
	return v.(Session), true
}

// Sessions lists the open sessions of a folder, in no order.
func (f *Facts) Sessions(folder string) []string {
	var out []string
	for id, v := range f.values[FactSession] {
		if v.(Session).Folder == folder {
			out = append(out, id)
		}
	}
	return out
}

// Keys lists the keys that have a value of the fact, in no order.
func (f *Table) Keys(fact Fact) []string {
	out := make([]string, 0, len(f.values[fact]))
	for k := range f.values[fact] {
		out = append(out, k)
	}
	return out
}

// Update is one write of a fact a module owns, made by the Set helpers below
// and handed to the module's core handle, which checks that the module is
// the fact's writer before the table applies it.
type Update struct {
	fact   Fact
	key    string
	value  any
	remove bool
	source BusySource // the busy source, for FactBusy
}

// Fact is the fact the update writes.
func (u Update) Fact() Fact { return u.fact }

// Key is the folder or session the update writes; "" for a host
// fact.
func (u Update) Key() string { return u.key }

// Removes reports whether the update forgets the key's value.
func (u Update) Removes() bool { return u.remove }

// SetOnline writes the folder's online verdict.
func SetOnline(folder string, v Verdict) Update {
	return Update{fact: FactOnline, key: folder, value: v}
}

// SetBusy writes one busy source's view of a folder; the busy fact is the
// "or" of the sources.
func SetBusy(source BusySource, folder string, busy bool) Update {
	return Update{fact: FactBusy, key: folder, value: busy, source: source}
}

// SetClaudeVersion writes the Claude Code version the folder's service runs.
func SetClaudeVersion(folder, version string) Update {
	return Update{fact: FactClaudeVersion, key: folder, value: version}
}

// SetClaudeInUse writes the Claude Code version a service is started with.
func SetClaudeInUse(version string) Update { return Update{fact: FactClaudeInUse, value: version} }

// SetLogin writes whether the login is valid.
func SetLogin(valid bool) Update { return Update{fact: FactLogin, value: valid} }

// SetNetwork writes whether the network probe reaches the backend.
func SetNetwork(reachable bool) Update { return Update{fact: FactNetwork, value: reachable} }

// SetEnabled writes whether a known folder is enabled.
func SetEnabled(folder string, enabled bool) Update {
	return Update{fact: FactEnabled, key: folder, value: enabled}
}

// RemoveFolder forgets a folder that left the list: its enabled fact, and
// with it its holds; its service leaves the keeper's desired state.
func RemoveFolder(folder string) Update { return Update{fact: FactEnabled, key: folder, remove: true} }

// SetPathPresent writes whether the folder's path exists.
func SetPathPresent(folder string, present bool) Update {
	return Update{fact: FactPathPresent, key: folder, value: present}
}

// SetSettingsVersion writes the version of the confirmed settings in force.
func SetSettingsVersion(version string) Update {
	return Update{fact: FactSettingsVersion, value: version}
}

// SetPluginHealthy writes whether the folder's hook program runs.
func SetPluginHealthy(folder string, healthy bool) Update {
	return Update{fact: FactPluginHealthy, key: folder, value: healthy}
}

// SetReadOthers writes whether the session read other sessions'
// text in its current turn.
func SetReadOthers(session string, read bool) Update {
	return Update{fact: FactReadOthers, key: session, value: read}
}

// SetSession writes what nestbox knows of a session; nil forgets
// it.
func SetSession(session string, c *Session) Update {
	if c == nil {
		return Update{fact: FactSession, key: session, remove: true}
	}
	return Update{fact: FactSession, key: session, value: *c}
}

// Apply carries out an update and reports the change, or nil when nothing
// changed. For busy the change is of the "or" of the sources.
func (f *Table) Apply(u Update) *Change {
	switch {
	case u.fact == FactBusy:
		busy, _ := u.value.(bool)
		before := f.Busy(u.key)
		f.declareSource(u.source)
		m := f.busy[u.key]
		if m == nil {
			m = map[BusySource]bool{}
			f.busy[u.key] = m
		}
		m[u.source] = busy
		if after := f.Busy(u.key); after != before {
			return &Change{Fact: FactBusy, Key: u.key, Old: before, New: after}
		}
		return nil
	case u.remove:
		return f.Unset(u.fact, u.key)
	}
	return f.Set(u.fact, u.key, u.value)
}
