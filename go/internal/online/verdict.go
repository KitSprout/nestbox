package online

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/textfmt"
)

// judgeRunning judges a running service from its output, whole when all of it is
// kept, and its debug logs, whose texts are t.
func (m *Module) judgeRunning(folder string, output []byte, whole bool, dbg debugSignals, t *texts) {
	s := m.state(folder)
	line, has := claudetext.LastStatusLine(output)
	lines := claudetext.StatusLines(output)
	in := inputs{Now: m.c.Now(), Started: s.started, Probe: m.probeState, Line: line, HasLine: has,
		Connected: slices.ContainsFunc(lines, func(l claudetext.StatusLine) bool { return l.Kind == claudetext.KindConnected }),
		Debug:     dbg, Wait: m.scaled(api.OnlineWait)}
	j := judge(in)
	m.see(folder, s, in, whole)
	m.tellTexts(folder, in, j, lines, whole, t)
	switch {
	case !j.Registered && claudetext.ServedLine(output) != "":
		m.noteRefused(s)
	case j.State == StateDown && j.Reason == reasonNotOnline:
		s.refused = time.Time{} // a refused run would have ended by now
	}
	m.noteHeartbeat(folder, s, dbg)
	m.noteRunLog(folder, s, dbg)
	if reason := firstNonEmpty(claudetext.DetectReason(output), dbg.Reason); reason != "" && !j.Registered {
		if m.cause(folder, s.pid, reason) {
			return
		}
	} else if j.Registered && dbg.Reason == reasonLoginInvalid {
		// The service's sign-in was refused after it registered (the 401
		// line): the login is read at once.
		m.cause(folder, s.pid, dbg.Reason)
	}
	if j.State == StateDown && j.Reason == reasonNotOnline && m.probeState == probeOK {
		if v, ok := m.offVar(folder); ok {
			m.hold(folder, s.run, reasonRCEnv, v)
			return
		}
	}
	if dbg.EnvID != "" {
		m.registeredAs(folder, dbg.EnvID)
	}
	if m.cutTooLong(folder, s, in) {
		return
	}
	if s.netTrial && j.Registered && s.cutFrom.IsZero() {
		m.trialConnected(folder, s)
	}
	m.verdict(folder, j, nil)
}

// noteRefused marks a folder whose run was refused as already served.
func (m *Module) noteRefused(s *folderState) {
	if s.refused.IsZero() {
		s.refused = m.c.Now()
	}
}

// cutTooLong follows how long the running service's own text shows it cut off
// from the backend; at unreachableStopAfter while the probe fails, the folder
// is held and the service stopped (holdUnreachable). A service still
// connected by its own text is never stopped for the probe alone: the probe
// may fail while Claude Code is fine (a proxy only its settings name).
func (m *Module) cutTooLong(folder string, s *folderState, in inputs) bool {
	cut, since := cutOff(in)
	before := s.cutFrom
	defer func() {
		if !s.cutFrom.Equal(before) {
			m.save(folder) // a warden restart goes on counting from it
		}
	}()
	switch {
	case !cut:
		s.cutFrom = time.Time{}
		return false
	case !since.IsZero() && (s.cutFrom.IsZero() || since.Before(s.cutFrom)):
		// The earliest the run said: a status line read again later gives a
		// later start.
		s.cutFrom = since
	case s.cutFrom.IsZero():
		s.cutFrom = in.Now
	}
	if m.probeState != probeFailed || in.Now.Sub(s.cutFrom) < m.scaled(unreachableStopAfter) {
		return false
	}
	if en, _ := m.c.Facts().Enabled(folder); !en || m.heldUnreachable(folder) {
		return false
	}
	m.holdUnreachable(folder, s)
	return true
}

// ended takes the end of a run: a cause only a person can fix in its output
// holds the folder (a trust refusal goes to the folder list); exit 69 with
// the probe failing is the network.
func (m *Module) ended(folder string, pid int, since time.Time, p ipc.ServiceProc, output []byte) {
	refused := claudetext.ServedLine(output) != ""
	if refused {
		m.noteRefused(m.state(folder))
	} else {
		m.state(folder).refused = time.Time{}
	}
	if reason := claudetext.DetectReason(output); reason != "" {
		if m.cause(folder, pid, reason) {
			return
		}
	} else if !since.IsZero() {
		// A cause the service wrote only to its debug log (its sign-in
		// refused, which ends it) is read from the run's own lines.
		in := debugInput{Logs: m.debugLogs(folder), Since: since, Now: m.c.Now()}
		core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
			return readDebug(in.Logs, in.Since, in.Now, nil, nil), nil
		}, func(dbg debugSignals, _ error) {
			if dbg.Reason != "" {
				m.cause(folder, pid, dbg.Reason)
			}
		})
	}
	if p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister && m.probeState == probeOK && !refused {
		if v, ok := m.offVar(folder); ok {
			m.hold(folder, m.state(folder).runOf(pid), reasonRCEnv, v)
			return
		}
	}
	if cur, ok := m.c.Servers().State(folder); ok && cur.State != ipc.StateRunning {
		m.judgeStopped(folder, cur)
	}
}

// cause acts on a cause read from a service's output or debug log; it reports
// whether the folder is now handled by it.
func (m *Module) cause(folder string, pid int, reason string) bool {
	s := m.state(folder)
	switch reason {
	case claudetext.NeedTrust, claudetext.NeedConsent:
		if s.notified != pid {
			s.notified = pid
			// Not yet a refusal of the trust nestbox wrote: a start can come
			// before the trust is written, and the folder list writes it
			// again and judges by the next start.
			m.c.Log().Info("online.trust", "the service stopped for a workspace not trusted", "folder", folder)
			m.c.Notify(core.NotifyTrustRefused, folder)
		}
		return false
	case claudetext.NeedLogin, claudetext.NeedAccount:
		// The login's own module reads the login at once and holds every
		// service while it is invalid; a login error while the probe fails is
		// the network.
		if m.probeState == probeFailed && reason == claudetext.NeedLogin {
			return false
		}
		if s.loginAsked != pid {
			s.loginAsked = pid
			m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: folder, Reason: reason})
		}
		return false
	case claudetext.NeedLoginPolicy:
		// The login's module is asked to read the login too; it reads valid
		// for these, so the folder is held here, as a cause seen only by
		// starting.
		if s.loginAsked != pid {
			s.loginAsked = pid
			m.c.Notify(core.NotifyLoginCheck, core.LoginCheck{Folder: folder, Reason: claudetext.NeedLogin})
		}
		if m.probeState == probeFailed {
			return false
		}
		m.hold(folder, s.runOf(pid), reasonLoginInvalid, loginPolicyDetail)
		return true
	case claudetext.NeedDisabled:
		if m.probeState == probeFailed {
			return false
		}
		m.hold(folder, s.runOf(pid), reason, "")
		return true
	case claudetext.NeedEnv:
		v, _ := m.offVar(folder)
		m.hold(folder, s.runOf(pid), reasonRCEnv, v)
		return true
	}
	m.c.Log().Info("online.cause", "the service stopped at a question nobody answered", "folder", folder,
		"reason", reason)
	return false
}

// judgeStopped judges a folder whose service does not run, and starts an
// enabled one the keeper reports stopped with nothing holding it.
func (m *Module) judgeStopped(folder string, p ipc.ServiceProc) {
	j := judgement{State: StateDown}
	switch p.State {
	case ipc.StateStarting:
		j.State = StateStarting
	case ipc.StateHeld:
		j.Reason = exitReason(p, m.probeState)
		if len(m.c.Services().Holds(ipc.Folder(folder))) == 0 {
			// No hold of the host's: it waits for the first service on a new
			// version, or a hold has just ended.
			j = judgement{State: StateStarting}
		}
	case ipc.StateStopped:
		j.Reason = reasonStopped
		en, _ := m.c.Facts().Enabled(folder)
		if en && len(m.c.Services().Holds(ipc.Folder(folder))) == 0 && m.c.Facts().PathPresent(folder) {
			if _, has := m.c.Servers().Spec(folder); has {
				m.c.Servers().Start(folder)
			}
		}
	default:
		j.Reason = exitReason(p, m.probeState)
	}
	m.verdict(folder, j, &p)
}

// exitReason is the reason code of an ended run.
func exitReason(p ipc.ServiceProc, probe probeState) string {
	switch {
	case p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister && probe == probeFailed:
		return reasonUnreachable
	case p.ExitCode != nil && *p.ExitCode == claudetext.ExitCannotRegister:
		return reasonCannotRegister
	}
	return cmp.Or(p.EndReason(), reasonStopped)
}

// verdict sets the folder's verdict, after what holds, the folder list and
// the version say, and carries out the restart policy and the events.
func (m *Module) verdict(folder string, j judgement, p *ipc.ServiceProc) {
	s := m.state(folder)
	now := m.c.Now()
	f := m.c.Facts()
	en, known := f.Enabled(folder)
	if !known {
		return
	}
	v, waits := facts.Verdict{State: j.State, Reason: j.Reason}, f.WaitsFor(ipc.Folder(folder))
	switch {
	case s.needs != "" && !s.trial:
		v = facts.Verdict{State: StateNeedsAction, Reason: s.needs}
	case len(m.c.Services().Holds(ipc.Folder(folder))) > 0 && s.needs == "":
		h := m.c.Services().Holds(ipc.Folder(folder))[0]
		switch h.Reason {
		case reasonTrustRefused, reasonLoginInvalid, reasonClaudeUnavailable:
			v = facts.Verdict{State: StateNeedsAction, Reason: h.Reason}
			if h.Reason == reasonTrustRefused && s.pid != 0 && s.trustStopped != s.pid {
				// A service waiting at the trust question would run unregistered
				// until a person acts; stopped, it starts again once the hold
				// ends.
				s.trustStopped, s.stopAsked = s.pid, s.pid
				m.c.Servers().Stop(folder)
			}
		case "adding":
			v = facts.Verdict{State: StateStarting}
		default:
			v = facts.Verdict{State: StateDown, Reason: h.Reason}
		}
	case m.exe == "" && m.c.Servers().SpecID(folder) == "" && (waits == "" || waits == reasonClaudeUnavailable):
		v = facts.Verdict{State: StateNeedsAction, Reason: reasonClaudeUnavailable}
	case waits != "" && s.pid == 0:
		v = facts.Verdict{State: StateStarting, Reason: waits}
	}
	switch {
	case v.State == StateOnline:
		s.refused = time.Time{}
	case !s.refused.IsZero() && now.Sub(s.refused) < m.scaled(api.ServedMax) && v.State != StateNeedsAction && len(m.c.Services().Holds(ipc.Folder(folder))) == 0 && j.Reason != reasonUnreachable &&
		j.Reason != reasonStopped:
		v = facts.Verdict{State: StateStarting, Reason: reasonAlreadyServed}
	}
	s.limited = v.State == StateOnline && j.Limited
	v.Limited = s.limited
	// What is said of a service that the keeper has not told of yet is no record: the
	// next warden would take it for the verdict on a run that goes on.
	changed := s.reported && (v != s.verdict || !s.recorded)
	s.recorded = s.recorded || s.reported
	s.verdict = v
	m.publish(folder, v)
	if !en || !f.PathPresent(folder) {
		if changed {
			m.save(folder)
		}
		return
	}

	if v.State == StateOnline {
		if s.trial || s.needs != "" {
			m.release(folder)
		}
		if s.downEmitted {
			m.c.Resolve(codeFolderDown, folder, "")
			m.c.Emit(codeFolderRecovered, events.Occurrence{Folder: folder})
		}
		s.notOnline, s.downEmitted, s.offline, s.ordered, s.recovering = time.Time{}, false, time.Time{}, false, false
		s.netTrial = false
		m.dropRestart(folder)
		s.lastOutput, s.outputLogged, s.lastEnd = "", false, ""
		s.seen = now
		if changed {
			m.save(folder)
		}
		m.firstEnable(folder)
		return
	}
	if changed {
		m.save(folder)
	}
	if s.notOnline.IsZero() {
		s.notOnline = now
	}
	if v.State != StateNeedsAction && v.Reason != reasonAlreadyServed && !s.downEmitted && now.Sub(s.notOnline) >= keyDownEventAfter.Get(m.c.Settings()) {
		s.downEmitted = true
		// The operational log has the service's ends but not why; the service
		// log holds the output of a run that ended by itself, and the debug
		// log what a running service that never registered wrote. Both stay
		// in the fields; the text quotes the last line of output.
		log := m.c.Services().DebugLog(folder)
		if s.outputLogged {
			log = m.c.Layout().ServiceLog(ipc.Folder(folder).Parts())
		}
		how := describe(v)
		if v.State == StateStarting && s.lastEnd != "" {
			how = reasonText(s.lastEnd) // restarted after an end: how it ended
		}
		fields := map[string]string{"state": v.State, "reason": v.Reason, "how": how,
			"since": s.notOnline.UTC().Format(time.RFC3339), "log": log}
		form := ""
		switch {
		case m.heldUnreachable(folder) && v.Reason == reasonUnreachable:
			// Stopped while the network is gone (its trial starts end at
			// once): started again once the network is back.
			form = formNetwork
		case v.Reason == ipc.ReasonStartRefused:
			// It printed nothing: what is kept is an earlier run's.
		case s.lastOutput != "":
			form, fields["output"] = formOutput, s.lastOutput
		case s.outputLogged:
			form = formNoOutput
		case s.pid != 0 && v.Reason == reasonUnreachable:
			// A running service is restarted once the network is back.
			form = formNetwork
		}
		m.c.Emit(codeFolderDown, events.Occurrence{Folder: folder, Form: form, Fields: fields})
	}
	m.policy(folder, v, p)
}

// describe says in words how a folder is not online: its reason ("exit 1",
// "not online after start"), else its state.
func describe(v facts.Verdict) string {
	switch v.Reason {
	case "":
		return strings.ReplaceAll(v.State, "_", " ")
	case reasonNotOnline:
		return "running, never registered"
	}
	return reasonText(v.Reason)
}

// reasonText is a reason code in the words of an event.
func reasonText(reason string) string {
	if reason == ipc.ReasonStartRefused || strings.HasPrefix(reason, "waiting_") {
		return textfmt.StateReasons[reason]
	}
	return strings.ReplaceAll(reason, "_", " ")
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// unarranged tells whether a run ended without nestbox asking: the keeper's
// report says whether it was asked to end the run. A keeper of an earlier
// build does not say; then only the stops this module asked for are known.
func (m *Module) unarranged(folder string, pid int, p ipc.ServiceProc) bool {
	s := m.state(folder)
	if p.State != ipc.StateExited && p.State != ipc.StateBackoff {
		return false
	}
	return !p.Asked && s.stopAsked != pid
}
