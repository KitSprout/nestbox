// Package facts holds the facts more than one module needs: per service, per
// folder, per session and for the host. Modules read them through Facts and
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

// ServiceFact is a fact about a service, by its kind and its name. It has a type
// of its own so that a subscriber has to say which kinds it means
// (core.OnService): every kind of service has these facts.
type ServiceFact Fact

const (
	FactService         ServiceFact = iota + 1 // its process state, as its holder tells it (written by the core)
	FactKeeper          Fact        = iota + 1 // the keeper itself: state, version, trial (written by the core)
	FactSpec            ServiceFact = iota + 1 // the launch spec its holder has, the running spec (written by the core)
	FactOnline          ServiceFact = iota + 1 // the online verdict
	FactBusy            ServiceFact = iota + 1 // busy or idle, the "or" of the busy sources
	FactClaudeVersion   ServiceFact = iota + 1 // the Claude Code version in use
	FactLogin           Fact        = iota + 1 // host: whether the login is valid
	FactEnabled         Fact        = iota + 1 // per folder: listed and enabled, or disabled
	FactPathPresent     Fact        = iota + 1 // per folder: whether its path exists
	FactSettingsVersion Fact        = iota + 1 // host: the confirmed settings version
	FactPluginHealthy   ServiceFact = iota + 1 // whether the hook program runs
	FactReadOthers      Fact        = iota + 1 // per session: this turn read other sessions' text
	FactPluginBehind    ServiceFact = iota + 1 // its plugin speaks an older protocol than the warden serves (written by the core)
	FactSession         Fact        = iota + 1 // per session: its address and titles as nestbox knows them
	FactRestartBlock    Fact        = iota + 1 // per source: a job under way that no service may be restarted during (any module writes its own)
	FactNetwork         Fact        = iota + 1 // host: whether the network probe reaches the backend
	FactSwitch          Fact        = iota + 1 // host: the last switch of versions as its journal had it when last read (written by the core)
	FactClaudeInUse     Fact        = iota + 1 // host: the Claude Code version a service is started with now
	FactEnviron         Fact        = iota + 1 // host: the environment that services of every kind inherit
	FactWaitsFor        ServiceFact = iota + 1 // what a service that cannot start yet waits for (written by the core)
	FactAccount         Fact        = iota + 1 // host: the account in use, as the hash of its organisation
	FactStartedUnder    ServiceFact = iota + 1 // the account a running service was started under, as the same hash
	FactBusyUnshown     Fact        = iota + 1 // per folder: whether a session of another account than the one in use keeps it busy
)

var factNames = map[Fact]string{
	Fact(FactService): "service", FactKeeper: "keeper", Fact(FactSpec): "spec", Fact(FactOnline): "online", Fact(FactBusy): "busy",
	Fact(FactClaudeVersion): "claude_version", FactLogin: "login", FactEnabled: "enabled",
	FactPathPresent: "path_present", FactSettingsVersion: "settings_version",
	Fact(FactPluginHealthy): "plugin_healthy", FactReadOthers: "read_others", Fact(FactPluginBehind): "plugin_behind",
	FactSession: "session", FactRestartBlock: "restart_block", FactNetwork: "network",
	FactSwitch:      "switch",
	FactClaudeInUse: "claude_in_use", FactEnviron: "environ", Fact(FactWaitsFor): "waits_for",
	FactAccount: "account", Fact(FactStartedUnder): "started_under", FactBusyUnshown: "busy_unshown",
}

func (f Fact) String() string { return factNames[f] }

// OfService reports whether the fact is one about a service.
func (f Fact) OfService() bool {
	switch ServiceFact(f) {
	case FactService, FactSpec, FactOnline, FactBusy, FactClaudeVersion, FactPluginHealthy, FactPluginBehind, FactWaitsFor, FactStartedUnder:
		return true
	}
	return false
}

// Change is one change of a fact: Service is the service for a fact about one,
// Key the folder or session for one about these, and both are empty for a host
// fact; Old and New are the values (nil when absent).
type Change struct {
	Fact     Fact
	Service  ipc.Service
	Key      string
	Old, New any
}

// key is what a fact's value goes by: a service, or a folder's, a session's or a
// source's name.
type key struct {
	service ipc.Service
	name    string
}

// Verdict is a folder's online state and its reason code. Limited marks an
// online verdict given on the process and the probe alone: the service's
// status lines and debug log could not be read.
type Verdict struct {
	State   string
	Reason  string
	Limited bool
	// Run is the run of the service that the verdict is about: the running one
	// or the last that ended; the zero value when no run is known.
	Run Run
}

// Run names one run of a service: its process id, when it started and the name
// of that start (ipc.ServiceProc.Run), "" when there is none. Two of
// RunOf's are compared with ==. A run whose process nobody saw, a start that the
// operating system refused among them, has no process id and the time of its end.
type Run struct {
	PID   int
	Start time.Time
	Name  string
}

// RunOf is the run of the process that a service's state names; the zero value
// for a state without one.
func RunOf(p ipc.ServiceProc) Run {
	if p.PID == 0 {
		return Run{}
	}
	return Run{PID: p.PID, Start: runTime(p.Start), Name: p.Run}
}

// EndedAt is the run that ended at a time, of which nothing else is known.
func EndedAt(at time.Time) Run { return Run{Start: runTime(at)} }

// runTime is a time in the one form in which equal times are ==.
func runTime(t time.Time) time.Time { return t.UTC().Round(0) }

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
	values  map[Fact]map[key]any
	busy    map[ipc.Service]map[BusySource]bool // service -> source -> busy
	sources []BusySource
}

// Table is the facts with their writes, held by the core alone.
type Table struct{ Facts }

// NewTable makes an empty table.
func NewTable() *Table {
	return &Table{Facts{values: map[Fact]map[key]any{}, busy: map[ipc.Service]map[BusySource]bool{}}}
}

func (f *Facts) get(fact Fact, name string) (any, bool) {
	v, ok := f.values[fact][key{name: name}]
	return v, ok
}

func (f *Facts) of(fact ServiceFact, s ipc.Service) (any, bool) {
	v, ok := f.values[Fact(fact)][key{service: s}]
	return v, ok
}

// Set stores a value and reports the change, or nil when nothing changed.
func (f *Table) Set(fact Fact, name string, v any) *Change { return f.set(fact, key{name: name}, v) }

// SetOf is Set for a fact about the service s.
func (f *Table) SetOf(fact ServiceFact, s ipc.Service, v any) *Change {
	return f.set(Fact(fact), key{service: s}, v)
}

func (f *Table) set(fact Fact, k key, v any) *Change {
	m := f.values[fact]
	if m == nil {
		m = map[key]any{}
		f.values[fact] = m
	}
	old, had := m[k]
	if had && equalFact(old, v) {
		return nil
	}
	m[k] = v
	return &Change{Fact: fact, Service: k.service, Key: k.name, Old: old, New: v}
}

// Unset forgets a value and reports the change, or nil when there was none.
func (f *Table) Unset(fact Fact, name string) *Change { return f.unset(fact, key{name: name}) }

// UnsetOf forgets a value of the service s and reports the change, or nil when
// there was none.
func (f *Table) UnsetOf(fact ServiceFact, s ipc.Service) *Change {
	return f.unset(Fact(fact), key{service: s})
}

func (f *Table) unset(fact Fact, k key) *Change {
	old, had := f.values[fact][k]
	if !had {
		return nil
	}
	delete(f.values[fact], k)
	return &Change{Fact: fact, Service: k.service, Key: k.name, Old: old}
}

func equalFact(a, b any) bool {
	switch x := a.(type) {
	case []string:
		y, ok := b.([]string)
		return ok && slices.Equal(x, y)
	case ipc.ServiceProc:
		y, ok := b.(ipc.ServiceProc)
		return ok && sameProc(x, y)
	case ipc.LaunchSpec:
		y, ok := b.(ipc.LaunchSpec)
		return ok && x.Service == y.Service && x.SpecID == y.SpecID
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
	return a.Service == b.Service && a.State == b.State && a.PID == b.PID && a.PGID == b.PGID &&
		a.Start.Equal(b.Start) && a.Run == b.Run && ae == be && a.Signal == b.Signal && a.Restarts == b.Restarts &&
		a.Since.Equal(b.Since) && a.SpecID == b.SpecID
}

// Service is the last that the service's holder, the keeper as a rule, told of its
// process.
func (f *Facts) Service(s ipc.Service) (ipc.ServiceProc, bool) {
	v, ok := f.of(FactService, s)
	if !ok {
		return ipc.ServiceProc{}, false
	}
	return v.(ipc.ServiceProc), true
}

// Keeper is what the warden knows of the keeper.
func (f *Facts) Keeper() KeeperInfo {
	v, ok := f.get(FactKeeper, "")
	if !ok {
		return KeeperInfo{State: KeeperUnknown}
	}
	return v.(KeeperInfo)
}

// Spec is the launch spec the keeper holds for the service: the one it
// runs, or starts with next. The keeper names its specs in its hello;
// after that it is what the warden last sent. ok is false when the keeper
// holds none.
func (f *Facts) Spec(s ipc.Service) (ipc.LaunchSpec, bool) {
	v, ok := f.of(FactSpec, s)
	if !ok {
		return ipc.LaunchSpec{}, false
	}
	return v.(ipc.LaunchSpec), true
}

// SpecID is the id of the spec the keeper holds for the service; "" when it
// holds none.
func (f *Facts) SpecID(s ipc.Service) string {
	sp, _ := f.Spec(s)
	return sp.SpecID
}

// Online is the service's verdict; the zero value when none was given.
func (f *Facts) Online(s ipc.Service) Verdict {
	v, _ := f.of(FactOnline, s)
	o, _ := v.(Verdict)
	return o
}

// Busy reports whether the service is busy. It is busy until every
// declared busy source has said it is idle, and busy when no source is
// declared at all: actions waiting for idle keep waiting, and "now" is always
// available.
func (f *Facts) Busy(s ipc.Service) bool {
	if len(f.sources) == 0 {
		return true
	}
	m := f.busy[s]
	for _, source := range f.sources {
		b, ok := m[source]
		if !ok || b {
			return true
		}
	}
	return false
}

// ClaudeVersion is the Claude Code version the service runs; "" when unknown.
func (f *Facts) ClaudeVersion(s ipc.Service) string {
	v, _ := f.of(FactClaudeVersion, s)
	version, _ := v.(string)
	return version
}

// ClaudeInUse is the Claude Code version a service is started with now; ""
// when there is none, or when that is not known.
func (f *Facts) ClaudeInUse() string {
	v, _ := f.get(FactClaudeInUse, "")
	s, _ := v.(string)
	return s
}

// Environ is the environment that services of every kind inherit, which the
// programs that nestbox runs for an extension get too; false while it is not read
// yet. It is shared: nobody changes it.
func (f *Facts) Environ() ([]string, bool) {
	v, ok := f.get(FactEnviron, "")
	env, _ := v.([]string)
	return env, ok
}

// WaitsFor is what a service waits for before its launch spec can be built and it
// can start, a reason code; "" when it waits for nothing.
func (f *Facts) WaitsFor(s ipc.Service) string {
	v, _ := f.of(FactWaitsFor, s)
	reason, _ := v.(string)
	return reason
}

// Login reports whether the login is valid, and whether that is known.
func (f *Facts) Login() (valid, known bool) {
	v, ok := f.get(FactLogin, "")
	if !ok {
		return false, false
	}
	return v.(bool), true
}

// Account is the account in use: the hash of the organisation that the newest login
// read that names one named, also while logged out; "" while none has. It goes into
// no log and no answer.
func (f *Facts) Account() string {
	v, _ := f.get(FactAccount, "")
	s, _ := v.(string)
	return s
}

// StartedUnder is the account that the running service was started under, as Account
// gives it; "" while it is not known.
func (f *Facts) StartedUnder(s ipc.Service) string {
	v, _ := f.of(FactStartedUnder, s)
	account, _ := v.(string)
	return account
}

// OfAccountInUse reports whether something is of the account in use, by the hash of the
// organisation it is of. It is the one condition of everything that goes by the account.
// What is of no known account, "", counts as of it, and so does everything while no
// account is known. Two accounts of one organisation count as one.
func (f *Facts) OfAccountInUse(organization string) bool {
	now := f.Account()
	return organization == "" || now == "" || organization == now
}

// OtherAccount reports whether the service runs under another account than the one in
// use. What is not known of either is no other one.
func (f *Facts) OtherAccount(s ipc.Service) bool { return !f.OfAccountInUse(f.StartedUnder(s)) }

// BusyUnshown reports whether a session that is not shown, since it is of another account
// than the one in use, keeps the folder busy, perhaps beside others.
func (f *Facts) BusyUnshown(folder string) bool {
	v, _ := f.get(FactBusyUnshown, folder)
	unshown, _ := v.(bool)
	return unshown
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
		out = append(out, k.name)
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

// PluginHealthy reports whether the service's hook program runs; true when
// unknown.
func (f *Facts) PluginHealthy(s ipc.Service) bool {
	v, ok := f.of(FactPluginHealthy, s)
	if !ok {
		return true
	}
	return v.(bool)
}

// PluginBehind reports whether the service's plugin last sent a request of a
// protocol older than the warden serves, and none newer since: the service
// needs a restart to load the current plugin.
func (f *Facts) PluginBehind(s ipc.Service) bool {
	v, _ := f.of(FactPluginBehind, s)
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
			out = append(out, source.name)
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
	return Update{fact: FactRestartBlock, key: key{name: source}, value: blocked}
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
	// Background: nestbox opened it, and it is none of the folder's service.
	Background bool
	// HookTitle is the title the answer to the hook now being handled
	// gives Claude Code (session start, the first prompt); "" for none.
	HookTitle string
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
			out = append(out, id.name)
		}
	}
	return out
}

// ServiceSessions is Sessions without those that go on whatever the folder's service
// does.
func (f *Facts) ServiceSessions(folder string) []string {
	return slices.DeleteFunc(f.Sessions(folder), func(id string) bool { s, _ := f.Session(id); return s.Background })
}

// Services lists the services that have a value of the fact, in no order.
func (f *Table) Services(fact ServiceFact) []ipc.Service {
	out := make([]ipc.Service, 0, len(f.values[Fact(fact)]))
	for k := range f.values[Fact(fact)] {
		out = append(out, k.service)
	}
	return out
}

// Update is one write of a fact a module owns, made by the Set helpers below
// and handed to the module's core handle, which checks that the module is
// the fact's writer before the table applies it.
type Update struct {
	fact   Fact
	key    key
	value  any
	remove bool
	source BusySource // the busy source, for FactBusy
}

// Fact is the fact the update writes.
func (u Update) Fact() Fact { return u.fact }

// Key is the folder or session the update writes; "" for a host fact and for one
// about a service.
func (u Update) Key() string { return u.key.name }

// Removes reports whether the update forgets the key's value.
func (u Update) Removes() bool { return u.remove }

// SetOnline writes the service's online verdict.
func SetOnline(s ipc.Service, v Verdict) Update {
	return Update{fact: Fact(FactOnline), key: key{service: s}, value: v}
}

// SetBusy writes one busy source's view of a service; the busy fact is the
// "or" of the sources.
func SetBusy(source BusySource, s ipc.Service, busy bool) Update {
	return Update{fact: Fact(FactBusy), key: key{service: s}, value: busy, source: source}
}

// SetBusyUnshown writes whether a session that is not shown keeps the folder busy.
func SetBusyUnshown(folder string, unshown bool) Update {
	return Update{fact: FactBusyUnshown, key: key{name: folder}, value: unshown}
}

// SetClaudeVersion writes the Claude Code version the service runs.
func SetClaudeVersion(s ipc.Service, version string) Update {
	return Update{fact: Fact(FactClaudeVersion), key: key{service: s}, value: version}
}

// SetClaudeInUse writes the Claude Code version a service is started with.
func SetClaudeInUse(version string) Update { return Update{fact: FactClaudeInUse, value: version} }

// SetEnviron writes the environment that services inherit.
func SetEnviron(env []string) Update { return Update{fact: FactEnviron, value: env} }

// SetLogin writes whether the login is valid.
func SetLogin(valid bool) Update { return Update{fact: FactLogin, value: valid} }

// SetAccount writes the account in use.
func SetAccount(organization string) Update { return Update{fact: FactAccount, value: organization} }

// SetStartedUnder writes the account a service was started under; "" forgets it.
func SetStartedUnder(s ipc.Service, organization string) Update {
	return Update{fact: Fact(FactStartedUnder), key: key{service: s}, value: organization, remove: organization == ""}
}

// SetNetwork writes whether the network probe reaches the backend.
func SetNetwork(reachable bool) Update { return Update{fact: FactNetwork, value: reachable} }

// SetEnabled writes whether a known folder is enabled.
func SetEnabled(folder string, enabled bool) Update {
	return Update{fact: FactEnabled, key: key{name: folder}, value: enabled}
}

// RemoveFolder forgets a folder that left the list: its enabled fact, and
// with it its holds; its service leaves the keeper's desired state.
func RemoveFolder(folder string) Update {
	return Update{fact: FactEnabled, key: key{name: folder}, remove: true}
}

// SetPathPresent writes whether the folder's path exists.
func SetPathPresent(folder string, present bool) Update {
	return Update{fact: FactPathPresent, key: key{name: folder}, value: present}
}

// SetSettingsVersion writes the version of the confirmed settings in force.
func SetSettingsVersion(version string) Update {
	return Update{fact: FactSettingsVersion, value: version}
}

// SetPluginHealthy writes whether the service's hook program runs.
func SetPluginHealthy(s ipc.Service, healthy bool) Update {
	return Update{fact: Fact(FactPluginHealthy), key: key{service: s}, value: healthy}
}

// SetReadOthers writes whether the session read other sessions'
// text in its current turn.
func SetReadOthers(session string, read bool) Update {
	return Update{fact: FactReadOthers, key: key{name: session}, value: read}
}

// SetSession writes what nestbox knows of a session; nil forgets
// it.
func SetSession(session string, c *Session) Update {
	if c == nil {
		return Update{fact: FactSession, key: key{name: session}, remove: true}
	}
	return Update{fact: FactSession, key: key{name: session}, value: *c}
}

// Apply carries out an update and reports the change, or nil when nothing
// changed. For busy the change is of the "or" of the sources.
func (f *Table) Apply(u Update) *Change {
	switch {
	case u.fact == Fact(FactBusy):
		busy, _ := u.value.(bool)
		of := u.key.service
		before := f.Busy(of)
		f.declareSource(u.source)
		m := f.busy[of]
		if m == nil {
			m = map[BusySource]bool{}
			f.busy[of] = m
		}
		m[u.source] = busy
		if after := f.Busy(of); after != before {
			return &Change{Fact: Fact(FactBusy), Service: of, Old: before, New: after}
		}
		return nil
	case u.remove:
		return f.unset(u.fact, u.key)
	}
	return f.set(u.fact, u.key, u.value)
}
