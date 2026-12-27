package online

import (
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
)

// Folder states the module gives (the others, disabled and missing, are the
// folder list's; unknown is the status module's).
const (
	StateOnline      = "online"
	StateStarting    = "starting"
	StateDown        = "down"
	StateNeedsAction = "needs_action"
)

// Reason codes the module gives.
const (
	reasonStopped           = "stopped"
	reasonUnreachable       = "unreachable"
	reasonNotOnline         = "not_online_after_start"
	reasonCannotRegister    = "cannot_register"
	reasonLoginInvalid      = NeedLogin
	reasonRCDisabled        = NeedDisabled
	reasonRCEnv             = NeedEnv
	reasonTrustRefused      = NeedTrust
	reasonClaudeUnavailable = "claude_unavailable"
	reasonAlreadyServed     = facts.ReasonAlreadyServed
)

// Exit codes of a service (Claude Code 2.1.325 on).
const (
	exitCannotRegister = 69
)

// The fixed values of the online judgement.
const (
	// signalInterval is the time between judgements of each service.
	//
	//nestbox:fixed signal_interval
	signalInterval = 30 * time.Second
	// failureLineWindow: a failure line this recent, with nothing after it
	// that shows it is over, keeps a service from being online; it is also
	// how old the newest heartbeat may be before the heartbeats count as stale.
	//
	//nestbox:fixed failure_line_window
	failureLineWindow = 3 * time.Minute
	// staleLogAfter is how old the newest heartbeat must be before the log
	// says so. An idle session sends one about every five minutes, so an age
	// past failureLineWindow alone is nothing unusual.
	//
	//nestbox:fixed stale_heartbeat_logged
	staleLogAfter = 10 * time.Minute
	// youngProcessAge: sessions younger than this are not counted.
	//
	//nestbox:fixed young_process_age
	youngProcessAge = 60 * time.Second
	// trialStartInterval spaces the trial starts of a held folder whose
	// cause shows only by starting.
	//
	//nestbox:fixed trial_start_interval
	trialStartInterval = 5 * time.Minute
	// bootProbeRetryDelay is how soon a warden's first probe that fails is
	// tried again, so a network that comes up seconds after boot is seen before
	// the next regular probe.
	//
	//nestbox:fixed first_probe_retry
	bootProbeRetryDelay = 5 * time.Second
	// bootProbeRetries is how many times it is tried again.
	//
	//nestbox:fixed first_probe_retries
	bootProbeRetries = 10
	// unreachableStopAfter: a service whose own text shows it cut off from
	// the backend this long, by its own clock where it says, is stopped
	// normally (and held while the probe fails). Claude Code gives up by
	// itself about 10 minutes after it loses the backend and may then drop
	// its environment, so that the next start is a new computer in the app;
	// a normal stop keeps the environment.
	//
	//nestbox:fixed unreachable_stop_after
	unreachableStopAfter = 8 * time.Minute
)

// probeState is the latest probe result.
type probeState int

const (
	probeUnknown probeState = iota
	probeOK
	probeFailed
)

// inputs are the signals of one running service at one judgement.
type inputs struct {
	Now     time.Time
	Started time.Time // when the run started
	Probe   probeState
	Line    StatusLine // the newest status line of this run's output
	HasLine bool
	// Connected: the run printed a connected status line at some point.
	Connected bool
	Debug     debugSignals
	Wait      time.Duration // how long a started service may take to register; zero is api.OnlineWait
}

// judgement is the verdict on one running service.
type judgement struct {
	State, Reason string
	Limited       bool // only the process and the probe could be read
	Registered    bool
}

// cutOff reports whether a running service's own text shows it cut off from
// the backend (a Reconnecting or gave-up status line, or, without a Connected
// one, a failure line within failureLineWindow), and since when by the service's own clock: the
// debug log's connection leaving the connected state, or the status line's
// "disconnected 9m 29s", the earlier of the two; zero when neither says.
func cutOff(in inputs) (bool, time.Time) {
	lineCut := in.HasLine && (in.Line.Kind == KindReconnecting || in.Line.Kind == KindGaveUp)
	// A Connected status line wins over a session's failure line: the
	// service itself says it is connected.
	if in.HasLine && in.Line.Kind == KindConnected ||
		!lineCut && (in.Debug.LastFailure.IsZero() || in.Now.Sub(in.Debug.LastFailure) >= failureLineWindow) {
		return false, time.Time{}
	}
	since := in.Debug.CutSince
	if in.HasLine && in.Line.Kind == KindReconnecting {
		if d, ok := disconnectedFor(in.Line.Text); ok {
			if t := in.Now.Add(-d); since.IsZero() || t.Before(since) {
				since = t
			}
		}
	}
	return true, since
}

// disconnectedFor reads how long a Reconnecting status line says the service
// has been disconnected: "Reconnecting · retrying in 36.9s · disconnected
// 9m 29s" is 9m29s.
func disconnectedFor(text string) (time.Duration, bool) {
	_, after, ok := strings.Cut(text, "disconnected ")
	if !ok {
		return 0, false
	}
	var b strings.Builder
	for _, f := range strings.Fields(after) {
		if f == "" || !strings.ContainsAny(f[len(f)-1:], "hms") {
			break
		}
		b.WriteString(f)
	}
	d, err := time.ParseDuration(b.String())
	return d, err == nil
}

// judge applies the online rule to a running service: online when it
// registered, the probe succeeds, its status line is neither reconnecting
// nor given up, no failure line still standing (debugSignals.LastFailure) is
// younger than failureLineWindow, and, while the heartbeats are stale, none is
// newer than every heartbeat. Stale heartbeats alone never make it offline. A run that has
// not registered is starting for api.OnlineWait, then down; unless nothing of its
// text can be read while the probe answers, when it is online and limited.
func judge(in inputs) judgement {
	registered := in.Debug.Registered || in.Connected || (in.HasLine && in.Line.Kind == KindConnected) ||
		!in.Debug.LastHeartbeat.IsZero()
	readable := in.HasLine || in.Debug.Readable
	wait := in.Wait
	if wait <= 0 {
		wait = api.OnlineWait
	}
	j := judgement{Registered: registered}
	if in.Probe == probeFailed {
		j.State, j.Reason = StateDown, reasonUnreachable
		return j
	}
	if !registered {
		switch {
		case in.Now.Sub(in.Started) < wait:
			j.State = StateStarting
		case !readable && in.Probe == probeOK:
			j.State, j.Limited = StateOnline, true
		default:
			j.State, j.Reason = StateDown, reasonNotOnline
		}
		return j
	}
	stale := in.Debug.Owing && (in.Debug.LastHeartbeat.IsZero() || in.Now.Sub(in.Debug.LastHeartbeat) > failureLineWindow)
	switch {
	case in.HasLine && (in.Line.Kind == KindReconnecting || in.Line.Kind == KindGaveUp),
		!in.Debug.LastFailure.IsZero() && in.Now.Sub(in.Debug.LastFailure) < failureLineWindow,
		stale && in.Debug.LastFailure.After(in.Debug.LastHeartbeat):
		j.State, j.Reason = StateDown, reasonUnreachable
	default:
		j.State = StateOnline
	}
	return j
}
