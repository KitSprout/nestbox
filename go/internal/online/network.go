package online

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/online/netprobe"
)

// runProbe probes the backend in a worker, every online.probe_interval.
func (m *Module) runProbe() {
	defer m.c.At(m.c.Now().Add(keyProbeInterval.Get(m.c.Settings())), core.Observe, "online.probe", m.runProbe)
	m.probeOnce(m.probeState == probeUnknown, false)
}

// probeOnce probes the backend once in a worker. first is this warden's
// first probe: when it fails (a host whose network comes up seconds after
// boot), the probe is tried again (retry) every bootProbeRetryDelay, up to
// bootProbeRetries times, and the running services are judged at once when
// one of these succeeds, so a service that registered meanwhile does not
// read down until the next regular probe and judgement.
func (m *Module) probeOnce(first, retry bool) {
	if m.probeRunning {
		return
	}
	m.probeRunning = true
	core.Go(m.c, "online.probe", 2*netprobe.DefaultTimeout, m.proxy(), func(ctx context.Context, proxy string) (struct{}, error) {
		return struct{}{}, m.probe(ctx, proxy)
	}, func(_ struct{}, err error) {
		m.probeRunning = false
		m.probed(err)
		switch {
		case !first && !retry:
		case err == nil && retry:
			m.judgeRunningNow()
		case err != nil && m.bootRetries < bootProbeRetries:
			m.bootRetries++
			m.retryProbe()
		}
	})
}

// retryProbe probes again after bootProbeRetryDelay while the probe fails.
func (m *Module) retryProbe() {
	m.c.At(m.c.Now().Add(bootProbeRetryDelay), core.Observe, "online.probe", func() {
		switch {
		case m.probeState != probeFailed:
		case m.probeRunning:
			m.retryProbe() // a regular probe is under way
		default:
			m.probeOnce(false, true)
		}
	})
}

// judgeRunningNow judges every running service at once.
func (m *Module) judgeRunningNow() {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if p, ok := m.c.Servers().State(folder); ok && p.State == ipc.StateRunning {
			m.readOutput(folder, 0, time.Time{}, p)
		}
	}
}

// proxy is the HTTPS proxy the services use, from the first folder that has
// one: the env block of its Claude Code settings files, highest level first,
// as Claude Code sets those over its process environment; else the
// environment the keeper starts it with.
func (m *Module) proxy() string {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		sp, has := m.c.Servers().Spec(folder)
		if !has {
			continue
		}
		if sp.Cwd != "" {
			if set, err := ccsettings.NewLocator(m.c.Layout(), runtime.GOOS).Files(sp.Cwd); err == nil {
				for _, c := range ccsettings.ReadAll(set) {
					var doc struct {
						Env map[string]any `json:"env"`
					}
					if !c.Exists || json.Unmarshal(c.Data, &doc) != nil {
						continue
					}
					for _, k := range proxyVars {
						if v, _ := doc.Env[k].(string); v != "" {
							return v
						}
					}
				}
			}
		}
		for _, kv := range sp.Env {
			k, v, _ := strings.Cut(kv, "=")
			if slices.Contains(proxyVars, k) && v != "" {
				return v
			}
		}
	}
	return ""
}

// proxyVars name the HTTPS proxy.
var proxyVars = []string{"HTTPS_PROXY", "https_proxy"}

func (m *Module) probed(err error) {
	was := m.probeState
	m.c.Publish(facts.SetNetwork(err == nil))
	if err != nil {
		m.probeState = probeFailed
		if was != probeFailed {
			m.c.Log().Warn("online.probe", "probe_failed", "the backend cannot be reached", "error", err.Error())
		}
		return
	}
	m.probeState = probeOK
	// Held by this warden or an earlier one: the probe ends the hold.
	started := m.releaseUnreachable()
	if was != probeFailed {
		return
	}
	m.c.Log().Info("online.probe", "the backend can be reached again")
	grace := m.c.Now().Add(keyRecoveryGrace.Get(m.c.Settings()))
	for folder, s := range m.f {
		if s.verdict.State != StateOnline && !started[folder] {
			s.recovering, s.graceUntil = true, grace
			m.c.At(grace, core.Judge, "online.recovery", func() { m.recovered(folder) })
		}
	}
}

// holdUnreachable holds a folder whose service has been cut off from the
// backend for unreachableStopAfter while the probe fails, and stops the
// service with a normal stop, so the keeper starts nothing while the network
// is gone: Claude Code's own give-up, about 10 minutes after it loses the
// backend, may drop its environment, and a start without the network only
// fails (exit 69). A shorter loss is left to Claude Code, which reconnects by
// itself.
func (m *Module) holdUnreachable(folder string, s *folderState) {
	m.c.Services().Hold(ipc.Folder(folder), reasonUnreachable)
	if s.pid != 0 {
		s.stopAsked = s.pid
		m.c.Servers().Stop(folder)
	}
	m.c.Log().Info("online.hold", "the service is stopped until the backend can be reached, before Claude Code gives up by itself",
		"folder", folder, "cut_since", s.cutFrom.UTC().Format(time.RFC3339))
	m.verdict(folder, judgement{State: StateDown, Reason: reasonUnreachable}, nil)
}

// trialUnreachable lets a folder held by holdUnreachable go for one start
// every trialStartInterval while the probe still fails, so a probe that fails
// while the network is back (a proxy or certificate only Claude Code knows)
// does not hold it for ever. The trial run is held again as soon as it starts,
// so that it is not started again when it ends without the network (exit
// 69); it is no restart unless it reaches the backend (trialConnected).
func (m *Module) trialUnreachable(folder string) {
	s := m.state(folder)
	if m.probeState != probeFailed || s.netTrial {
		return
	}
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		if h.Module != Name || h.Reason != reasonUnreachable || m.c.Now().Sub(h.Since) < trialStartInterval {
			continue
		}
		s.netTrial = true
		m.c.Log().Info("online.hold", "a trial start while the probe still fails", "folder", folder)
		m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	}
}

// releaseUnreachable ends the holds of holdUnreachable once the probe
// succeeds: the keeper starts each service again, recorded as
// network_recovered. It returns the folders.
func (m *Module) releaseUnreachable() map[string]bool {
	started := map[string]bool{}
	for _, folder := range m.c.Facts().Folders() {
		if !m.heldUnreachable(folder) {
			continue
		}
		if m.releaseHold(folder, m.state(folder)) {
			m.c.Log().Info("online.hold", "the backend can be reached; the service is started again", "folder", folder)
			started[folder] = true
		}
	}
	return started
}

// releaseHold ends the folder's hold of holdUnreachable; when nothing else
// holds the enabled folder, the keeper starts its service, recorded as
// network_recovered: a restart asked for during the hold is this start, so
// its waiting action goes. It reports whether a start follows.
func (m *Module) releaseHold(folder string, s *folderState) bool {
	m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	if en, _ := m.c.Facts().Enabled(folder); !en || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
		return false
	}
	if s.pid != 0 {
		// A trial run goes on: it is the start after the network's return.
		if s.netTrial {
			m.trialConnected(folder, s)
		}
		return false
	}
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	s.pending, s.pendingBy = restartNetworkRecovered, ""
	m.save(folder)
	return true
}

// trialConnected takes a trial run that reached the backend: the hold ends and
// the run is the folder's one restart after the network loss,
// network_recovered.
func (m *Module) trialConnected(folder string, s *folderState) {
	s.netTrial = false
	m.c.Services().Release(ipc.Folder(folder), reasonUnreachable)
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	s.lastRestart = restartRecord{At: s.started, Reason: restartNetworkRecovered}
	m.countRestart(folder, restartNetworkRecovered, false)
	m.save(folder)
	m.c.Log().Info("online.hold", "the trial start reached the backend; the hold ended", "folder", folder)
}

// heldUnreachable reports whether the folder is held by holdUnreachable.
func (m *Module) heldUnreachable(folder string) bool {
	for _, h := range m.c.Services().Holds(ipc.Folder(folder)) {
		if h.Module == Name && h.Reason == reasonUnreachable {
			return true
		}
	}
	return false
}

// recovered judges a folder once the grace after the network's return ends.
func (m *Module) recovered(folder string) {
	p, ok := m.c.Servers().State(folder)
	switch {
	case !ok:
	case p.State == ipc.StateRunning:
		m.readOutput(folder, 0, time.Time{}, p)
	default:
		m.verdict(folder, judgement{State: StateDown, Reason: exitReason(p, m.probeState)}, &p)
	}
}
