// Package rollout decides how a verified Claude Code version is taken into
// use: one idle folder first, the canary, restarted on the new version; once
// it is online (and, for the canary, its sessions' hooks reach nestbox)
// the other folders follow one at a time, each when it is idle. A switched
// service that does not run or does not connect sends every switched service
// back to the previous version, and the version is bad; one whose cause only
// a person can fix, whose hooks stay silent or that runs limited holds the
// version instead. The package only decides: Step takes the stored state and
// what the module observed and returns the new state and the effects the
// module carries out.
package rollout

import (
	"slices"
	"time"

	"nestbox/internal/clock"
)

// Stage is where a rollout stands.
type Stage string

const (
	Canary  Stage = "canary"   // the canary is picked, switched and judged
	Rolling Stage = "rollout"  // the canary passed: the rest follow one at a time
	Back    Stage = "rollback" // a switched service failed: every switched one goes back
)

// Version states the rollout sets.
const (
	StateVerified = "verified"
	StateCanary   = "canary"
	StateActive   = "active"
	StateBad      = "bad"
	StateHeld     = "held"
)

// Reasons for a bad or held version.
const (
	ReasonDidNotRun    = "did_not_run"    // the switched service does not run
	ReasonNotOnline    = "not_online"     // it runs but is not online in time
	ReasonLimited      = "limited"        // online, its status lines unreadable
	ReasonNoHookSignal = "no_hook_signal" // online, its sessions send no hook signal
	// ReasonUnreachable is the online verdict's reason for a service that
	// cannot reach the service.
	ReasonUnreachable = "unreachable"
	// ReasonAlreadyServed is the online verdict's reason for a service that
	// Claude Code refuses for now, as it still holds the folder as served
	// (facts.ReasonAlreadyServed).
	ReasonAlreadyServed = "already_served"
)

// State is a rollout in progress, stored by the module; the zero value is
// no rollout.
type State struct {
	Version  string `json:"version"`
	Previous string `json:"previous"`
	Stage    Stage  `json:"stage"`
	// Moving is the folder whose switch is ordered or being judged; At is
	// when its switch was carried out, zero while it waits for idle.
	Moving string    `json:"moving,omitempty"`
	At     time.Time `json:"at,omitzero"`
	// Switched are the folders whose services run Version.
	Switched []string `json:"switched,omitempty"`
	// Delayed are the folders told that their switch waits.
	Delayed []string `json:"delayed,omitempty"`
	// Waiting is when the folders not yet switched began to wait, by the
	// calendar: it is told after days.
	Waiting   time.Time `json:"waiting"`
	Reason    string    `json:"reason,omitempty"`
	StartedAt time.Time `json:"started_at"`
	// Forced says Moving's switch was ordered to be carried out at once,
	// not once idle.
	Forced bool `json:"forced,omitempty"`
	// Now says the user asked for this version without waiting for idle.
	Now bool `json:"now,omitempty"`
}

// New begins moving the services from previous onto version.
func New(version, previous string, now time.Time) State {
	return State{Version: version, Previous: previous, Stage: Canary, Waiting: clock.Calendar(now), StartedAt: now}
}

// Over reports whether no rollout is in progress.
func (s State) Over() bool { return s.Version == "" }

// VersionFor is the version the folder's service is to run: the rollout's
// for a switched folder, else other (the version in use).
func (s State) VersionFor(folder, other string) string {
	if !s.Over() && slices.Contains(s.Switched, folder) {
		return s.Version
	}
	return other
}

// Folder is what the module observed of one enabled folder.
type Folder struct {
	Name  string
	Entry bool
	Idle  bool
	// Sessions says a session is open there: it comes back with the service,
	// and its hooks show that the version still loads nestbox's plugin.
	Sessions bool
	Running  bool   // the keeper reports its service running
	Version  string // the version of the spec its service runs
	Online   string // the online verdict's state
	Reason   string // and its reason
	Limited  bool   // online on process and probe only
	// Held says a hold keeps its service from starting: it is never picked,
	// and the rollout does not wait for it; it takes the version in use at
	// its next start.
	Held bool
	// HeldElsewhere says a hold whose cause is not the service's own (the
	// folder list's, the login's) is among them: it says nothing of the
	// version, so a switched folder's wait is extended while it lasts.
	HeldElsewhere bool
	// Hook says a hook signal of its sessions came since the switch;
	// HookSilent that a session of this run is known to send none.
	Hook       bool
	HookSilent bool
}

// Obs is one observation of the host.
type Obs struct {
	Now     time.Time
	Folders []Folder // the enabled folders
	// OnlineWait is how long a switched service has to come online;
	// DelayAfter how long a switch may wait on a busy folder before it is
	// told.
	OnlineWait time.Duration
	DelayAfter time.Duration
	// Immediate says services switch without waiting for idle, one at a
	// time, a busy one interrupted.
	Immediate bool
}

func (o Obs) folder(name string) (Folder, bool) {
	for _, f := range o.Folders {
		if f.Name == name {
			return f, true
		}
	}
	return Folder{}, false
}

// Kind is what an effect does.
type Kind int

const (
	Switch     Kind = iota + 1 // order Folder onto Version once it is idle
	Cancel                     // drop Folder's ordered switch
	Return                     // order Folder back to Version once idle, or at once (Now)
	SetState                   // Version's state is State, with Reason
	RolledBack                 // tell that the switch of Folder failed and was rolled back
	Delayed                    // tell that Folder's switch waits on its being busy
	Undelayed                  // Folder's waiting switch is over
	Finished                   // the rollout is over
)

// Effect is one thing the module carries out.
type Effect struct {
	Kind    Kind
	Folder  string
	Version string
	State   string
	Reason  string
	Now     bool
}

// Step advances the rollout by one observation.
func Step(s State, o Obs) (State, []Effect) {
	if s.Over() {
		return s, nil
	}
	s = clone(s)
	var effs []Effect
	if s.Stage == Back {
		s.Switched = listedOnly(s.Switched, o)
		if len(s.Switched) == 0 {
			return State{}, []Effect{{Kind: Finished, Version: s.Version}}
		}
		return s, nil
	}
	if s.Moving != "" {
		f, listed := o.folder(s.Moving)
		switch {
		case !listed || (f.Held && s.At.IsZero()):
			// Disabled, removed or held meanwhile: no verdict, another is
			// picked.
			if s.At.IsZero() {
				effs = append(effs, Effect{Kind: Cancel, Folder: s.Moving})
			}
			s.Moving, s.At = "", time.Time{}
		case s.At.IsZero():
			if o.Immediate && !s.Forced {
				// The mode changed while the switch waited for idle.
				s.Forced = true
				return s, []Effect{{Kind: Switch, Folder: s.Moving, Version: s.Version, Now: true}}
			}
			return s, nil // its switch waits for idle
		default:
			var done bool
			var more []Effect
			s, done, more = judge(s, f, o)
			effs = append(effs, more...)
			if !done {
				return s, effs
			}
		}
	}
	if s.Stage == Back {
		return s, effs
	}
	var rest []Folder
	held := false
	for _, f := range o.Folders {
		switch {
		case slices.Contains(s.Switched, f.Name):
		case f.Held:
			held = true
		default:
			rest = append(rest, f)
		}
	}
	if len(rest) == 0 {
		if s.Stage == Canary && held {
			return s, effs // no canary can be tried until a hold ends
		}
		return State{}, append(effs, Effect{Kind: SetState, Version: s.Version, State: StateActive},
			Effect{Kind: Finished, Version: s.Version})
	}
	if next, ok := pick(s.Stage, rest, o.Immediate); ok {
		s.Moving, s.At, s.Forced = next, time.Time{}, o.Immediate
		effs = append(effs, Effect{Kind: Switch, Folder: next, Version: s.Version, Now: o.Immediate})
		if s.Stage == Canary {
			effs = append(effs, Effect{Kind: SetState, Version: s.Version, State: StateCanary})
		}
	}
	if !o.Immediate && !o.Now.Before(s.Waiting.Add(o.DelayAfter)) {
		for _, f := range rest {
			if !f.Idle && !slices.Contains(s.Delayed, f.Name) {
				s.Delayed = append(s.Delayed, f.Name)
				effs = append(effs, Effect{Kind: Delayed, Folder: f.Name, Version: s.Version})
			}
		}
	}
	return s, effs
}

// judge looks at the switched folder being judged; done says it passed and
// the next one may be picked.
func judge(s State, f Folder, o Obs) (State, bool, []Effect) {
	if f.HeldElsewhere || f.Reason == ReasonAlreadyServed || outage(s, f, o) {
		// Not the version's cause: the wait starts again once it is over.
		s.At = o.Now
		return s, false, nil
	}
	online := f.Online == "online"
	waited := !o.Now.Before(s.At.Add(o.OnlineWait))
	switch {
	case online && f.Limited:
		return fail(s, StateHeld, ReasonLimited, o)
	case online && s.Stage == Canary && f.HookSilent:
		return fail(s, StateHeld, ReasonNoHookSignal, o)
	case online && (s.Stage != Canary || f.Hook || waited):
		// Passed; a canary with no session at all passes once the wait
		// is over, as nothing then shows its hooks failing.
		if s.Stage == Canary {
			s.Stage, s.Waiting = Rolling, clock.Calendar(o.Now)
		}
		s.Moving, s.At = "", time.Time{}
		return s, true, nil
	case f.Online == "needs_action" && f.Reason != "":
		return fail(s, StateHeld, f.Reason, o)
	case waited && !f.Running:
		return fail(s, StateBad, ReasonDidNotRun, o)
	case waited:
		return fail(s, StateBad, ReasonNotOnline, o)
	}
	return s, false, nil
}

// Outage reports whether the switched folder being judged gets no verdict
// because the host's network is down.
func Outage(s State, o Obs) bool {
	f, ok := o.folder(s.Moving)
	return ok && !s.Over() && !s.At.IsZero() && outage(s, f, o)
}

// outage reports whether the switched folder is unreachable while no service
// on the version before is online either: the host's network is down
// (the probe fails), which no version can be judged by.
func outage(s State, f Folder, o Obs) bool {
	if f.Online != "down" || f.Reason != ReasonUnreachable {
		return false
	}
	for _, x := range o.Folders {
		if x.Online == "online" && !slices.Contains(s.Switched, x.Name) {
			return false
		}
	}
	return true
}

// fail sends every switched service back and marks the version.
func fail(s State, state, reason string, o Obs) (State, bool, []Effect) {
	effs := []Effect{{Kind: SetState, Version: s.Version, State: state, Reason: reason},
		{Kind: RolledBack, Folder: s.Moving, Version: s.Version, Reason: reason}}
	s.Stage, s.Reason, s.Moving, s.At = Back, reason, "", time.Time{}
	effs = append(effs, returns(s, o)...)
	for _, d := range s.Delayed {
		effs = append(effs, Effect{Kind: Undelayed, Folder: d})
	}
	s.Delayed = nil
	return s, false, effs
}

func returns(s State, o Obs) []Effect {
	var effs []Effect
	for _, name := range s.Switched {
		f, _ := o.folder(name)
		effs = append(effs, Effect{Kind: Return, Folder: name, Version: s.Previous, Now: !f.Running})
	}
	return effs
}

// pick chooses the next folder to switch: an idle one (any one when the
// switch is at once), and for the canary an ordinary folder before the entry,
// one with a session first.
func pick(stage Stage, rest []Folder, immediate bool) (string, bool) {
	if stage == Canary {
		for _, f := range rest {
			if f.Idle && f.Sessions && !f.Entry {
				return f.Name, true
			}
		}
	}
	for _, entryPass := range []bool{false, true} {
		for _, f := range rest {
			if (f.Idle || immediate) && (stage != Canary || f.Entry == entryPass) {
				return f.Name, true
			}
		}
		if stage != Canary {
			break
		}
	}
	return "", false
}

// SwitchApplied and ReturnApplied are the waiting actions the module carried
// out.
const (
	SwitchApplied = "switch"
	ReturnApplied = "return"
)

// Applied records that an ordered switch or return was carried out on the
// folder; ok is false for one the rollout no longer wants, whose spec then
// stays as it is.
func Applied(s State, kind, folder string, now time.Time) (State, bool) {
	if s.Over() {
		return s, false
	}
	s = clone(s)
	switch kind {
	case SwitchApplied:
		if s.Stage == Back || s.Moving != folder || !s.At.IsZero() {
			return s, false
		}
		s.At, s.Forced = now, false
		s.Switched = append(s.Switched, folder)
		s.Delayed = slices.DeleteFunc(s.Delayed, func(d string) bool { return d == folder })
		return s, true
	case ReturnApplied:
		if !slices.Contains(s.Switched, folder) {
			return s, false
		}
		s.Switched = slices.DeleteFunc(s.Switched, func(d string) bool { return d == folder })
		return s, true
	}
	return s, false
}

// Due is when the rollout is to be looked at again with no other change:
// the end of the judged switch's wait, or when a busy folder's switch has
// waited too long. Zero when nothing is due.
func Due(s State, o Obs) time.Time {
	var due time.Time
	at := func(t time.Time) {
		if due.IsZero() || t.Before(due) {
			due = t
		}
	}
	if s.Over() || s.Stage == Back {
		return due
	}
	if s.Moving != "" && !s.At.IsZero() {
		at(s.At.Add(o.OnlineWait))
	}
	if t := s.Waiting.Add(o.DelayAfter); t.After(o.Now) {
		at(t)
	}
	return due
}

// Resume re-derives a rollout after a warden restart from what the services
// run, so no trial is left half-judged: a switch carried out is judged
// again from now, one only ordered is dropped and the trial starts fresh, a
// recorded switch the service does not show is taken back, and a rollback
// orders its returns again.
func Resume(s State, o Obs) (State, []Effect) {
	if s.Over() {
		return s, nil
	}
	s = clone(s)
	var effs []Effect
	if s.Stage == Back {
		s.Switched = listedOnly(s.Switched, o)
		return s, returns(s, o)
	}
	for _, name := range slices.Clone(s.Switched) {
		if f, ok := o.folder(name); ok && f.Version != s.Version {
			s.Switched = slices.DeleteFunc(s.Switched, func(d string) bool { return d == name })
			if name == s.Moving {
				s.At = time.Time{}
			}
		}
	}
	if s.Moving != "" {
		if s.At.IsZero() {
			effs = append(effs, Effect{Kind: Cancel, Folder: s.Moving})
			if s.Stage == Canary {
				effs = append(effs, Effect{Kind: SetState, Version: s.Version, State: StateVerified})
			}
			s.Moving = ""
		} else {
			s.At = o.Now
		}
	}
	return s, effs
}

// listedOnly keeps the switched folders that are still enabled: a removed
// one has no service to send back, and a disabled one takes the version in
// use at its next start, so neither keeps a rollback open.
func listedOnly(switched []string, o Obs) []string {
	return slices.DeleteFunc(switched, func(name string) bool {
		_, ok := o.folder(name)
		return !ok
	})
}

func clone(s State) State {
	s.Switched, s.Delayed = slices.Clone(s.Switched), slices.Clone(s.Delayed)
	return s
}
