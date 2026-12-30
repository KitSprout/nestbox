package plugin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Worker limits: a self-test is the program's start and its own answer, so
// warm and the test together stay below the check before the hello's limit.
const (
	testWorkerLimit = warmLimit + api.HookTimeout + 2*time.Second
	scanWorkerLimit = 10 * time.Second
)

// pluginDirsEnv is the variable of a service's launch spec that names the
// plugin folder it loads, and so the nestbox version its hooks run.
const pluginDirsEnv = "CLAUDE_CODE_PLUGIN_DIRS"

// Where a status field read from.
const sourceHealth = "hook self-test and debug logs"

// mark says why a folder's hook program counts as not running: its version's
// self-test failed, or a session's debug log shows a hook of nestbox's
// plugin that did not run. Only the check that set a mark clears it.
type mark struct {
	selfTest bool
	logs     bool
	logsAt   time.Time // the time of the log line that set it
}

// health is what the checks keep between rounds (the loop's).
type health struct {
	marks      map[string]*mark     // by folder
	fails      map[string]int       // self-test failures in a row, by nestbox version
	flying     map[string]bool      // a self-test of the version is running
	again      map[string]bool      // another is wanted when it ends
	warmed     map[string]bool      // the version's executable has been started once
	restarted  map[string]bool      // the folder's service started since a self-test passed
	logPos     map[string]int64     // where the next scan of each debug log starts
	scanning   map[string]bool      // a scan of the folder's logs is running
	lastSignal map[string]time.Time // the newest hook signal of each folder
	ran        map[string]hookRan   // the first hook of each session since its service started, by session
}

// hookRan is a hook that ran in a session of a folder's service.
type hookRan struct {
	folder string
	at     time.Time
}

// capHookLines is the capability of Claude Code to log the end of each hook.
const capHookLines = "hook_lines"

// ensurePlugin writes the plugin of this version at start, so a service that
// starts at once finds it, and points the local marketplace at it. The
// executable it names is the version's own.
func (m *Module) ensurePlugin() {
	lay, v := m.c.Layout(), m.c.Version()
	if err := Write(lay.NestboxPlugin(v), lay.NestboxExe(v), v); err != nil {
		m.c.Log().WarnErr("plugin.write", logx.Code(err, "plugin_not_written"), "the plugin could not be written", "version", v)
		return
	}
	if err := WriteMarket(lay, v); err != nil {
		m.c.Log().WarnErr("plugin.market", logx.Code(err, "market_not_written"),
			"the local marketplace of sessions opened by hand could not be pointed at this version", "version", v)
	}
}

func (m *Module) startHealth() {
	c := m.c
	m.health = health{marks: map[string]*mark{}, fails: map[string]int{}, flying: map[string]bool{},
		again: map[string]bool{}, warmed: map[string]bool{}, restarted: map[string]bool{},
		logPos: map[string]int64{}, scanning: map[string]bool{}, lastSignal: map[string]time.Time{},
		ran: map[string]hookRan{}}
	m.restoreMarks()
	lay, v := c.Layout(), c.Version()
	own := testIn{version: v, dir: lay.NestboxPlugin(v), exe: lay.NestboxExe(v), own: true, warm: true}
	c.Contribute(core.BeforeHello("hook_self_test", func(ctx context.Context) error { return m.runTest(ctx, own) },
		func(err error) { m.tested(own.version, err) }))
	for _, ev := range hookEvents {
		c.On(core.OnSignal(ev.Name, core.Observe, m.onSignal))
	}
	c.On(core.OnService(facts.FactService, decl.HoldsSessions, core.Observe, m.onService))
	c.On(core.OnFact(facts.FactEnabled, core.Observe, m.onEnabled))
	c.Contribute(core.StatusPart(func(b *statusdoc.Builder) {
		for _, f := range c.Facts().Folders() {
			b.Folder(f, "hook_broken", !c.Facts().PluginHealthy(ipc.Folder(f)), sourceHealth)
		}
	}))
	c.At(c.Now().Add(coredecl.RecheckInterval), core.Observe, "plugin_recheck", m.recheck)
}

// restoreMarks takes the folders with an open hook_broken event as marked by
// their self-test, so the next passing self-test clears them: the marks of a
// warden that ended are not kept, the events are.
func (m *Module) restoreMarks() {
	var open []events.Event
	err := m.c.Tx(func(tx *store.Tx) error {
		var err error
		open, err = m.c.Events().ListTx(context.Background(), tx, false)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("plugin.start", logx.Code(err, "events_unreadable"), "the open events could not be read")
		return
	}
	for _, e := range open {
		if e.Code == codeHookBroken.Name() && e.Folder != "" {
			m.health.marks[e.Folder] = &mark{selfTest: true}
			m.c.Publish(facts.SetPluginHealthy(ipc.Folder(e.Folder), false))
		}
	}
}

// testIn is what a self-test worker is given. own: the version is the
// warden's own, whose files it puts back before the test.
type testIn struct {
	version, dir, exe string
	own, warm         bool
}

// runTest is the self-test of one version, as a worker runs it: it holds no
// module state.
func (m *Module) runTest(ctx context.Context, in testIn) error {
	if in.own {
		if err := Write(in.dir, in.exe, in.version); err != nil {
			return fmt.Errorf("the plugin could not be put back: %w", err)
		}
	}
	return m.selfTest(ctx, in.dir, in.warm)
}

// versionOfDir is the nestbox version whose plugin folder dir is, "" when it
// is none.
func versionOfDir(lay layout.Layout, dir string) string {
	if filepath.Base(dir) != "plugin" {
		return ""
	}
	v := filepath.Base(filepath.Dir(dir))
	if lay.NestboxPlugin(v) != dir {
		return ""
	}
	return v
}

// versionOf is the nestbox version the folder's service loads its plugin
// from, "" when its launch spec names none.
func (m *Module) versionOf(folder string) string {
	spec, ok := m.c.Servers().Spec(folder)
	if !ok {
		return ""
	}
	for _, kv := range spec.Env {
		if dirs, ok := strings.CutPrefix(kv, pluginDirsEnv+"="); ok {
			first, _, _ := strings.Cut(dirs, string(os.PathListSeparator))
			return versionOfDir(m.c.Layout(), first)
		}
	}
	return ""
}

// foldersOn lists the folders whose services load the plugin of version.
func (m *Module) foldersOn(version string) []string {
	var out []string
	for _, f := range m.c.Facts().Folders() {
		if m.versionOf(f) == version {
			out = append(out, f)
		}
	}
	return out
}

// versionsInUse lists the nestbox versions the folders' services load.
func (m *Module) versionsInUse() []string {
	seen := map[string]bool{}
	for _, f := range m.c.Facts().Folders() {
		if v := m.versionOf(f); v != "" {
			seen[v] = true
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// recheck is the periodic round: each version in use gets its self-test and
// each running service's session logs are read for failed hooks.
func (m *Module) recheck() {
	c := m.c
	for _, v := range m.versionsInUse() {
		m.startTest(v)
	}
	for _, f := range c.Facts().Folders() {
		m.scanLogs(f)
	}
	c.At(c.Now().Add(coredecl.RecheckInterval), core.Observe, "plugin_recheck", m.recheck)
}

// startTest runs the self-test of a version in a worker; while one runs,
// another is asked for when it ends.
func (m *Module) startTest(version string) {
	h, c := &m.health, m.c
	if h.flying[version] {
		h.again[version] = true
		return
	}
	h.flying[version] = true
	lay := c.Layout()
	in := testIn{version: version, dir: lay.NestboxPlugin(version), exe: lay.NestboxExe(version),
		own: version == c.Version(), warm: !h.warmed[version]}
	core.Go(c, "plugin.self_test", testWorkerLimit, in, func(ctx context.Context, in testIn) (struct{}, error) {
		return struct{}{}, m.runTest(ctx, in)
	}, func(_ struct{}, err error) { m.tested(version, err) })
}

// tested takes the result of a version's self-test.
func (m *Module) tested(version string, err error) {
	h := &m.health
	h.flying[version] = false
	again := h.again[version]
	h.again[version] = false
	switch {
	case errors.Is(err, context.Canceled):
		return // the warden is ending: no result
	case err == nil:
		h.fails[version] = 0
		h.warmed[version] = true
		for _, f := range m.foldersOn(version) {
			m.clear(f, true, "its self-test passes again")
			if h.restarted[f] {
				h.restarted[f] = false
				m.clear(f, false, "its self-test passed after the service restarted")
			}
		}
	default:
		h.fails[version]++
		m.c.Log().Warn("plugin.self_test", "self_test_failed", "the hook program's self-test failed",
			"version", version, "failures", h.fails[version], "limit", selfTestFailLimit, "error", err.Error())
		if h.fails[version] >= selfTestFailLimit {
			why := fmt.Sprintf("its self-test failed %d times", h.fails[version])
			for _, f := range m.foldersOn(version) {
				m.setMark(f, true, why, err.Error(), time.Time{})
			}
		}
	}
	if again {
		m.startTest(version)
	}
}

// setMark marks the folder as one whose hook program does not run, by the
// self-test or by the logs; the first mark opens the event and the second
// of the other check adds to it.
func (m *Module) setMark(folder string, bySelfTest bool, why, errText string, at time.Time) {
	h, c := &m.health, m.c
	mk := h.marks[folder]
	first := mk == nil
	if first {
		mk = &mark{}
		h.marks[folder] = mk
	}
	if bySelfTest {
		mk.selfTest = true
	} else if !mk.logs {
		mk.logs, mk.logsAt = true, at
		h.restarted[folder] = false
	}
	if !first {
		return
	}
	c.Publish(facts.SetPluginHealthy(ipc.Folder(folder), false))
	fields := map[string]string{"why": why}
	if errText != "" {
		fields["error"] = errText
	}
	c.Emit(codeHookBroken, events.Occurrence{Folder: folder, Fields: fields})
}

// clear takes away the mark of the check named (the self-test's or the
// logs'); when no mark is left the folder's plugin is healthy again, the
// event closes and hook_recovered is recorded.
func (m *Module) clear(folder string, bySelfTest bool, how string) {
	h, c := &m.health, m.c
	mk := h.marks[folder]
	if mk == nil {
		return
	}
	if bySelfTest {
		mk.selfTest = false
	} else {
		mk.logs = false
	}
	if mk.selfTest || mk.logs {
		return
	}
	delete(h.marks, folder)
	c.Publish(facts.SetPluginHealthy(ipc.Folder(folder), true))
	c.Resolve(codeHookBroken, folder, "")
	c.Emit(codeHookRecovered, events.Occurrence{Folder: folder, Key: c.Now().UTC().Format(time.RFC3339Nano),
		Fields: map[string]string{"how": how}})
}

// onSignal notes a folder's newest signal: a mark from the logs clears when a
// session of the service sends one that started after the log line.
func (m *Module) onSignal(s core.Signal) {
	h := &m.health
	if s.Folder == "" || s.Background { // which tells nothing of the service's hooks
		return
	}
	if _, ok := h.ran[s.Session]; !ok && s.Session != "" {
		if f, _ := records.Capability(m.c, m.c.Facts().ClaudeVersion(ipc.Folder(s.Folder)), capHookLines); f.Result != claudecheck.Yes {
			h.ran[s.Session] = hookRan{s.Folder, s.At}
		}
	}
	if s.At.After(h.lastSignal[s.Folder]) {
		h.lastSignal[s.Folder] = s.At
	}
	if mk := h.marks[s.Folder]; mk != nil && mk.logs && s.At.After(mk.logsAt) {
		m.clear(s.Folder, false, "its sessions send hook signals again")
	}
}

// onService runs a self-test at once when a folder's service (re)starts: it may
// clear a mark, and a failure counts as any other.
func (m *Module) onService(ch facts.Change) {
	sp, ok := ch.New.(ipc.ServiceProc)
	if !ok || sp.State != ipc.StateRunning {
		return
	}
	if old, ok := ch.Old.(ipc.ServiceProc); ok && old.State == ipc.StateRunning && old.PID == sp.PID {
		return
	}
	folder := ch.Service.Name
	m.health.restarted[folder] = true
	maps.DeleteFunc(m.health.ran, func(_ string, r hookRan) bool { return r.folder == folder })
	if v := m.versionOf(folder); v != "" {
		m.startTest(v)
	}
}

// onEnabled ends the mark of a folder that was disabled or removed, with no
// recovery: its hook program was not fixed, it is not wanted.
func (m *Module) onEnabled(ch facts.Change) {
	if en, ok := ch.New.(bool); ok && en {
		return
	}
	h := &m.health
	delete(h.lastSignal, ch.Key)
	delete(h.restarted, ch.Key)
	if h.marks[ch.Key] == nil {
		return
	}
	delete(h.marks, ch.Key)
	if ch.New != nil {
		m.c.Publish(facts.SetPluginHealthy(ipc.Folder(ch.Key), true))
	}
	m.c.Resolve(codeHookBroken, ch.Key, "")
}

// scanIn is what a log scan worker is given; scanOut what it returns.
type scanIn struct {
	dirs  []string
	pos   map[string]int64
	since time.Time
	// ran are the hooks whose line is looked for, by the name of the session's log.
	ran map[string]time.Time
}

type scanOut struct {
	hooks    claudetext.Has // whether the logs have the lines of hooks that ran
	pos      map[string]int64
	newest   hookFailure
	failures int
}

// scanLogs reads the new lines of the debug logs of a running service's
// sessions for hooks of nestbox's plugin that did not run. A failure
// counts only when no signal of the folder came after it: a hook that ran
// since shows the program works.
func (m *Module) scanLogs(folder string) {
	h, c := &m.health, m.c
	sp, ok := c.Servers().State(folder)
	if !ok || sp.State != ipc.StateRunning || h.scanning[folder] {
		return
	}
	since := sp.Start
	if since.IsZero() {
		since = m.started
	}
	if t := h.lastSignal[folder]; t.After(since) {
		since = t
	}
	dirs := []string{c.Layout().ServiceLogs(ipc.Folder(folder).Parts()), c.Layout().OlderServiceLogs(folder)}
	inThem := func(p string) bool { return slices.Contains(dirs, filepath.Dir(p)) }
	pos := map[string]int64{}
	for p, off := range h.logPos {
		if inThem(p) {
			pos[p] = off
		}
	}
	h.scanning[folder] = true
	version, pid := c.Facts().ClaudeVersion(ipc.Folder(folder)), sp.PID
	core.Go(c, "plugin.scan_logs", scanWorkerLimit, scanIn{dirs: dirs, pos: pos, since: since, ran: m.hooksRan(folder, version)},
		scanDir, func(out scanOut, err error) {
			h.scanning[folder] = false
			if err != nil {
				return
			}
			if cur, _ := c.Servers().State(folder); out.hooks != claudetext.HasUntold && cur.PID == pid {
				core.SeeCapability(c, core.CapabilitySeen{Version: version, Capability: capHookLines, Folder: folder,
					There: out.hooks == claudetext.HasIt})
				maps.DeleteFunc(h.ran, func(_ string, r hookRan) bool { return r.folder == folder })
			}
			for p := range h.logPos {
				if inThem(p) {
					delete(h.logPos, p)
				}
			}
			for p, off := range out.pos {
				h.logPos[p] = off
			}
			if out.failures == 0 || !out.newest.At.After(h.lastSignal[folder]) {
				return
			}
			m.setMark(folder, false, fmt.Sprintf("the debug log shows %s ended with %s",
				out.newest.Hook, out.newest.Ending), "", out.newest.At)
		})
}

// hooksRan are the hooks of the folder's sessions that ran long enough ago for their
// line to be there, while it is not known that the version writes them.
func (m *Module) hooksRan(folder, version string) map[string]time.Time {
	out := map[string]time.Time{}
	if f, _ := records.Capability(m.c, version, capHookLines); f.Result == claudecheck.Yes {
		return out
	}
	for session, r := range m.health.ran {
		if r.folder == folder && m.c.Now().Sub(r.at) >= api.HookTimeout {
			out[claudetext.SessionLogName(session)] = r.at
		}
	}
	return out
}

// scanDir scans every session debug log of a folder (debug-*.log beside
// the service's own, also where the versions before 0.5.0 had them) from where the last scan stopped.
func scanDir(_ context.Context, in scanIn) (scanOut, error) {
	var files []string
	for _, dir := range in.dirs {
		found, err := fsx.Match(dir, claudetext.SessionLogName("*"))
		if err != nil {
			return scanOut{}, err
		}
		files = append(files, found...)
	}
	out := scanOut{pos: map[string]int64{}}
	for _, p := range files {
		if at, ok := in.ran[filepath.Base(p)]; ok && out.hooks != claudetext.HasIt {
			if has := showsHooks(p, at); has != claudetext.HasUntold {
				out.hooks = has
			}
		}
		fails, next := scanLog(p, in.pos[p], in.since)
		out.pos[p] = next
		for _, f := range fails {
			out.failures++
			if f.At.After(out.newest.At) {
				out.newest = f
			}
		}
	}
	return out, nil
}
