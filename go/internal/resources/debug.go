package resources

import (
	"context"
	"path/filepath"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// switchWriteTimeout bounds the write of the switch file.
const switchWriteTimeout = 10 * time.Second

// loadSwitches reads the switches left in run/logdebug.json by the run before,
// dropping those that ended.
func (m *Module) loadSwitches() {
	b, err := readFile(m.c.Layout().LogDebug())
	if err != nil {
		m.c.Log().WarnErr("resources.debug", logx.Code(err, "switch_unreadable"), "the debug switch file could not be read")
		return
	}
	if b == nil {
		return
	}
	sel, err := logx.DecodeSwitch(b)
	if err != nil {
		m.c.Log().WarnErr("resources.debug", logx.Code(err, "switch_unreadable"), "the debug switch file could not be read")
		return
	}
	m.switches = sel
	m.dropEnded()
}

func readFile(path string) ([]byte, error) {
	b, ok, err := fsx.ReadIfExists(path)
	if err != nil || !ok {
		return nil, err
	}
	return b, nil
}

// dropEnded forgets the switches whose time has passed.
func (m *Module) dropEnded() {
	now := m.c.Now()
	keep := m.switches[:0]
	for _, s := range m.switches {
		if s.Until.IsZero() || now.Before(s.Until) {
			keep = append(keep, s)
		}
	}
	m.switches = keep
}

// applyLogs tunes the warden's log file and levels from the settings and the
// switches in effect, tells the keeper the selectors, and arms the timer of
// the next switch to end.
func (m *Module) applyLogs() { m.applyLogsTelling(true) }

// applyLogsTelling is applyLogs; tell says whether the keeper is told.
func (m *Module) applyLogsTelling(tell bool) {
	m.dropEnded()
	set := m.c.Settings()
	if m.logs.Sink != nil {
		m.logs.Sink.SetMaxBytes(FileBytes(set))
	}
	m.c.Services().SetLogFileBytes(FileBytes(set))
	if m.logs.Levels != nil {
		m.logs.Levels.Set(DebugSelectors(set), m.switches)
	}
	if tell {
		m.tellKeeper()
	}
	m.arm()
}

// tellKeeper gives the keeper the debug selectors in effect.
func (m *Module) tellKeeper() {
	size := FileBytes(m.c.Settings())
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeLogDebug, Debug: m.selectors(), LogFileBytes: &size}, nil)
}

// selectors are the debug selectors in effect, with their ends: those of the
// setting never end.
func (m *Module) selectors() []ipc.DebugSelector {
	var sel []ipc.DebugSelector
	for _, s := range DebugSelectors(m.c.Settings()) {
		sel = append(sel, ipc.DebugSelector{Selector: s})
	}
	return append(sel, m.switches...)
}

// arm sets the timer that removes a switch when it ends: the file the hook
// program and the tool process read is then written again without it.
func (m *Module) arm() {
	m.switchTimer.Stop()
	m.switchTimer = nil
	var next time.Time
	for _, s := range m.switches {
		if !s.Until.IsZero() && (next.IsZero() || s.Until.Before(next)) {
			next = s.Until
		}
	}
	if next.IsZero() {
		return
	}
	m.switchTimer = m.c.At(next, core.Observe, "resources.debug_end", func() {
		m.applyLogs()
		m.writeSwitches()
	})
}

// writeSwitches writes the switches to run/logdebug.json in a worker.
func (m *Module) writeSwitches() {
	path := m.c.Layout().LogDebug()
	data := logx.EncodeSwitch(append([]ipc.DebugSelector(nil), m.switches...))
	core.Go(m.c, "resources_debug_file", switchWriteTimeout, data, func(_ context.Context, b []byte) (struct{}, error) {
		if err := fsx.EnsureDir(filepath.Dir(path)); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, fsx.WriteFile(path, b, layout.FileMode)
	}, func(_ struct{}, err error) {
		if err != nil {
			m.c.Log().WarnErr("resources.debug", logx.Code(err, "switch_not_written"),
				"the debug switch file could not be written")
		}
	})
}

// handleLogs turns debug on for a selector for a time.
func (m *Module) handleLogs(call *core.Call) {
	var a DebugArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if err := logx.CheckSelector(a.Selector); err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Message: err.Error(), Exit: api.ExitUsage})
		return
	}
	d, err := time.ParseDuration(a.For)
	if err != nil || d <= 0 {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Message: "for: a duration above zero, such as 10m", Exit: api.ExitUsage})
		return
	}
	until := m.c.Now().Add(d)
	kept := m.switches[:0]
	for _, s := range m.switches {
		if s.Selector != a.Selector {
			kept = append(kept, s)
		}
	}
	m.switches = append(kept, ipc.DebugSelector{Selector: a.Selector, Until: until})
	m.applyLogs()
	m.writeSwitches()
	m.c.Log().Info("resources.debug", "debug records are on for a while", "selector", a.Selector, "until", until.UTC().Format(time.RFC3339))
	call.Reply(DebugReply{Selector: a.Selector, Until: until, Active: m.selectors()})
}
