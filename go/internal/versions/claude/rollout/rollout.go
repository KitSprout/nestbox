// Package rollout decides how a verified Claude Code version is taken into
// use: one idle folder first, the canary, restarted on the new version; once
// it is online (and, for the canary, its sessions' hooks reach nestbox)
// the other folders follow one at a time, each when it is idle. In an update that
// the user asked for they follow all at once, that of the folder that asked last,
// when the others are done. A switched
// service that does not run or does not connect sends every switched service
// back to the previous version, and the version is bad; one whose cause only
// a person can fix, whose hooks stay silent or that runs limited holds the
// version instead. Each is judged by a run that began after its switch, never
// by the one that the switch replaces; a switch that no new run follows is taken
// back and ordered again. A service is back once a run of the previous version
// has taken the place of the one that failed. The package only decides: Step takes the stored state and
// what the module observed and returns the new state and the effects the
// module carries out.
package rollout

import (
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// Stage is where a rollout stands.
type Stage string

const (
	Canary  Stage = "canary"   // the canary is picked, switched and judged
	Rolling Stage = "rollout"  // the canary passed: the rest follow
	Back    Stage = "rollback" // a switched service failed: every switched one goes back
)

// Reasons for a bad or held version.
const (
	ReasonDidNotRun    = items.DidNotRun  // the switched service does not run
	ReasonNotOnline    = items.NotOnline  // it runs but is not online in time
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

// Run names one run of a folder's service, as facts.Run does.
type Run struct {
	PID   int       `json:"pid,omitempty"`
	Start time.Time `json:"start,omitzero"`
	Name  string    `json:"name,omitempty"`
}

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
	// Replaced is the run that Moving's switch replaces: the one that ran, or
	// had ended last, when it was carried out. It says nothing of Version.
	Replaced Run `json:"replaced,omitzero"`
	// Arrived says that another run came: from then on At is when it was first
	// seen, so that it has the whole wait, however long the one before took to go.
	Arrived bool `json:"arrived,omitempty"`
	// Switched are the folders whose services run Version.
	Switched []string `json:"switched,omitempty"`
	// Returning are the folders whose return was carried out once, and that have
	// no new run yet.
	Returning []Returning `json:"returning,omitempty"`
	// Delayed are the folders told that their switch waits.
	Delayed []string `json:"delayed,omitempty"`
	// Again are the folders whose switch brought no new run and was taken back,
	// the latest last: they are ordered again after every other.
	Again []string `json:"again,omitempty"`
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
	// By is who asked for this version; nil for one that came by itself.
	By *switchlog.Asker `json:"by,omitempty"`
	// Together are the folders whose switches were ordered at one time, each
	// until it is judged; Moving is none of them.
	Together []Moved `json:"together,omitempty"`
	// Done says that the version has passed wherever it could be tried and that
	// nothing is left but the folder that asked, or one that could not be
	// restarted: how the update ended is told by then.
	Done bool `json:"done,omitempty"`
	// First is the folder that tried the version, once that was judged.
	First string `json:"first,omitempty"`
	// ID names the switch in the journal; "" where that has no record of it.
	ID string `json:"id,omitempty"`
	// Lent says that Moving's service was switched together with a new nestbox, by
	// which it is judged.
	Lent bool `json:"lent,omitempty"`
	// All says that every service was started on Version together with a new nestbox;
	// each is judged from the next Resume on.
	All bool `json:"all,omitempty"`
	// Tried is the folder whose service did not come online with Version and a new
	// nestbox, for the reason Failed, and is started once more with Previous: that tells
	// whose fault it is.
	Tried  string `json:"tried,omitempty"`
	Failed string `json:"failed,omitempty"`
}

// Moved is one of the folders switched together: At, Replaced and Arrived are its own,
// as State has them for Moving.
type Moved struct {
	Folder   string    `json:"folder"`
	At       time.Time `json:"at,omitzero"`
	Replaced Run       `json:"replaced,omitzero"`
	Arrived  bool      `json:"arrived,omitempty"`
}

// Returning is a folder on its way back to the previous version.
type Returning struct {
	Folder string `json:"folder"`
	// At is when its return was carried out, zero while it is ordered again and
	// waits for idle.
	At time.Time `json:"at,omitzero"`
	// Replaced is the run that the return replaces.
	Replaced Run `json:"replaced,omitzero"`
}

// New begins moving the services from previous onto version.
func New(version, previous string, now time.Time) State {
	return State{Version: version, Previous: previous, Stage: Canary, Waiting: clock.Calendar(now), StartedAt: now}
}

// Anew is the rollout s begun anew at now, with nothing switched: what the user asked for
// of it stays.
func Anew(s State, now time.Time) State {
	n := New(s.Version, s.Previous, now)
	n.Now, n.By, n.ID = s.Now, s.By, s.ID
	return n
}

// Lend has the folder's service, whose run is replaced, run the version by the hand of a
// switch of nestbox.
func Lend(s State, folder string, replaced Run, now time.Time) State {
	s = clone(s)
	s.Moving, s.At, s.Replaced, s.Arrived, s.Forced, s.Lent = folder, now, replaced, false, false, true
	s.Switched = append(s.Switched, folder)
	return s
}

// PassedLent is s once the folder that was lent the version has passed at now.
func PassedLent(s State, now time.Time) State {
	s = clone(s)
	s.Stage, s.Waiting, s.First, s.Lent = Rolling, now, s.Moving, false
	s.unmove()
	return s
}

// Pause drops the switches that are ordered and not carried out, while services are
// switched for something else.
func Pause(s State) (State, []Effect) {
	s = clone(s)
	var effs []Effect
	for _, m := range slices.Clone(s.moves()) {
		if !m.At.IsZero() {
			continue
		}
		effs = append(effs, Effect{Kind: Cancel, Folder: m.Folder})
		if m.Folder == s.Moving {
			s.unmove()
		}
		s.Together = slices.DeleteFunc(s.Together, func(x Moved) bool { return x.Folder == m.Folder })
	}
	return s, effs
}

// GoesBack is the rollout s that has failed in the folder that was lent the version, the only
// one that runs it.
func GoesBack(s State) State {
	s = clone(s)
	s.First, s.Lent = s.Moving, false
	s.unmove()
	return s
}

// Over reports whether no rollout is in progress.
func (s State) Over() bool { return s.Version == "" }

// Ordered says whether the folder's switch is ordered or being judged.
func (s State) Ordered(folder string) bool {
	return !s.Over() && slices.ContainsFunc(s.moves(), func(m Moved) bool { return m.Folder == folder })
}

// Judged is the folder's switch that was carried out and has no verdict yet; false
// where there is none.
func (s State) Judged(folder string) (Moved, bool) {
	for _, m := range s.moves() {
		if !s.Over() && m.Folder == folder && !m.At.IsZero() {
			return m, true
		}
	}
	return Moved{}, false
}

// AnyJudged says whether a switch was carried out and has no verdict yet.
func (s State) AnyJudged() bool {
	return !s.Over() && slices.ContainsFunc(s.moves(), func(m Moved) bool { return !m.At.IsZero() })
}

// moves are the switches ordered or being judged.
func (s State) moves() []Moved {
	if s.Moving == "" {
		return s.Together
	}
	return append([]Moved{{Folder: s.Moving, At: s.At, Replaced: s.Replaced, Arrived: s.Arrived}}, s.Together...)
}

// asker is the folder that asked for the version, whose service is switched last; ""
// for none.
func (s State) asker() string {
	if s.By == nil {
		return ""
	}
	return s.By.Folder
}

// VersionFor is the version the folder's service is to run: the rollout's
// for a switched folder, else other (the version in use).
func (s State) VersionFor(folder, other string) string {
	if !s.Over() && (s.All || slices.Contains(s.Switched, folder)) {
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
	Process  Run    // the run it reports, while one runs
	Version  string // the version of the spec the keeper holds for its service
	Run      Run    // the run the online verdict is about; zero when none is known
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
	// Hook says a hook signal of its sessions came since the switch, in the run
	// that runs now; HookSilent that a session of this run is known to send none.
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
	// Immediate says services switch without waiting for idle, a busy one
	// interrupted: one at a time, or together where the user asked for it (State.Now).
	Immediate bool
	// NoWayBack says that the version before cannot run any more.
	NoWayBack bool
	// Later says that no service is to be switched now: none is picked, so that the one
	// that is idle afterwards is.
	Later bool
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
	Passed                     // Folder's service, on Version, passed
	Stays                      // Folder's service, on Version, failed for Reason, and there is no way back
	TakenBack                  // Folder's switch brought no new run: it waits again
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
		return back(s, o)
	}
	if s.Moving != "" && s.Now && o.Immediate && s.At.IsZero() && !s.Forced && (s.Stage == Rolling || s.Moving == s.asker()) {
		// Asked for while it waited for idle: it goes with the others, and the folder
		// that asked is not the one to try the version where another can.
		effs = append(effs, Effect{Kind: Cancel, Folder: s.Moving})
		s.unmove()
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
			s.unmove()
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
	if len(s.Together) > 0 {
		var more []Effect
		s, more = judgeTogether(s, o)
		if effs = append(effs, more...); s.Stage == Back || len(s.Together) > 0 {
			return s, effs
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
		return State{}, append(effs, Effect{Kind: SetState, Version: s.Version, State: items.InUse},
			Effect{Kind: Finished, Version: s.Version})
	}
	if s.Stage == Rolling && s.Now && o.Immediate {
		var more []Effect
		s, more = orderTogether(s, rest)
		effs = append(effs, more...)
	} else if next, ok := pickAfter(s, rest, o.Immediate); ok && !o.Later {
		s.Moving, s.At, s.Forced = next, time.Time{}, o.Immediate
		effs = append(effs, Effect{Kind: Switch, Folder: next, Version: s.Version, Now: o.Immediate})
		if s.Stage == Canary {
			effs = append(effs, Effect{Kind: SetState, Version: s.Version, State: items.Trial})
		}
	}
	if !o.Now.Before(s.Waiting.Add(o.DelayAfter)) {
		for _, f := range rest {
			waits := !o.Immediate && !f.Idle || slices.Contains(s.Again, f.Name)
			if waits && !slices.Contains(s.Delayed, f.Name) {
				s.Delayed = append(s.Delayed, f.Name)
				effs = append(effs, Effect{Kind: Delayed, Folder: f.Name, Version: s.Version})
			}
		}
	}
	return s, effs
}

// orderTogether orders the switch of every folder of rest at once. That of the folder that
// asked waits until each of the others is on the version or could not be restarted.
func orderTogether(s State, rest []Folder) (State, []Effect) {
	asker := s.asker()
	fresh := func(f Folder) bool { return !slices.Contains(s.Again, f.Name) }
	others := slices.ContainsFunc(rest, func(f Folder) bool { return f.Name != asker && fresh(f) })
	last := !others && slices.ContainsFunc(rest, func(f Folder) bool { return f.Name == asker && fresh(f) })
	s.Done = s.Done || !others
	var effs []Effect
	for _, f := range rest {
		if others && f.Name == asker || last && f.Name != asker {
			continue
		}
		s.Together = append(s.Together, Moved{Folder: f.Name})
		effs = append(effs, Effect{Kind: Switch, Folder: f.Name, Version: s.Version, Now: true})
	}
	return s, effs
}

// judgeTogether looks at each of the folders switched together; one that fails takes the
// version back from all of them. Those that are done with are no longer in Together.
func judgeTogether(s State, o Obs) (State, []Effect) {
	var effs []Effect
	for _, m := range slices.Clone(s.Together) {
		f, listed := o.folder(m.Folder)
		if m.At.IsZero() && listed && !f.Held {
			continue // about to be carried out
		}
		s.Together = slices.DeleteFunc(s.Together, func(x Moved) bool { return x.Folder == m.Folder })
		if !listed || m.At.IsZero() { // disabled, removed or held meanwhile
			if m.At.IsZero() {
				effs = append(effs, Effect{Kind: Cancel, Folder: m.Folder})
			}
			continue
		}
		s.Moving, s.At, s.Replaced, s.Arrived = m.Folder, m.At, m.Replaced, m.Arrived
		var done bool
		var more []Effect
		s, done, more = judge(s, f, o)
		if effs = append(effs, more...); s.Stage == Back {
			return s, effs
		}
		if !done {
			s.Together = append(s.Together, Moved{Folder: m.Folder, At: s.At, Replaced: s.Replaced, Arrived: s.Arrived})
		}
		s.unmove()
	}
	return s, effs
}

// judge looks at the switched folder being judged; done says it passed and
// the next one may be picked.
func judge(s State, f Folder, o Obs) (State, bool, []Effect) {
	if f.HeldElsewhere || outage(s, f, o) {
		// Not the version's cause: the wait starts again once it is over.
		s.At = o.Now
		return s, false, nil
	}
	waited := !o.Now.Before(s.At.Add(o.OnlineWait))
	if !ofVersion(s, f) {
		switch {
		case !waited:
		case f.Running && f.Version == s.Version:
			// The switch is under way: the service before is still ending, or
			// the new one has no verdict yet.
			s.At = o.Now
		default:
			return takeBack(s)
		}
		return s, false, nil
	}
	if !s.Arrived {
		s.Arrived, s.At, waited = true, o.Now, false
	}
	s, effs := arrived(s, f.Name)
	s, done, more := verdict(s, f, o, waited)
	return s, done, append(effs, more...)
}

// ofVersion reports whether the folder's online verdict is about a run of the
// rollout's version: the keeper has the switched spec, and the run is another
// than the one replaced, whether it runs or has ended.
func ofVersion(s State, f Folder) bool {
	return f.Version == s.Version && f.Run != (Run{}) && !f.Run.Same(s.Replaced)
}

// Same reports whether two names are of one run: by the name of its start where
// both have one, else by the start time, which two wardens can read a little apart.
func (r Run) Same(x Run) bool {
	return r == x || r.PID != 0 && r.PID == x.PID && proc.Info{Start: r.Start, Run: r.Name}.Is(x.Start, x.Name)
}

// arrived notes that the folder's switch brought a new run.
func arrived(s State, folder string) (State, []Effect) {
	if !slices.Contains(s.Again, folder) {
		return s, nil
	}
	s.Again = without(s.Again, folder)
	if !slices.Contains(s.Delayed, folder) {
		return s, nil
	}
	s.Delayed = without(s.Delayed, folder)
	return s, []Effect{{Kind: Undelayed, Folder: folder}}
}

// takeBack takes back a switch that no new run followed, as when no launch spec
// could be built for it: no fault of the version. The folder waits with the
// others again, behind them.
func takeBack(s State) (State, bool, []Effect) {
	folder := s.Moving
	s.Switched = without(s.Switched, folder)
	s.Again = append(without(s.Again, folder), folder)
	s.unmove()
	return s, true, []Effect{{Kind: TakenBack, Folder: folder, Version: s.Version}}
}

// verdict judges the switched folder by the online verdict on its new run.
func verdict(s State, f Folder, o Obs, waited bool) (State, bool, []Effect) {
	if f.Reason == ReasonAlreadyServed {
		s.At = o.Now // not the version's cause either
		return s, false, nil
	}
	online := f.Online == "online" && f.Running && f.Run == f.Process
	switch {
	case online && f.Limited:
		return fail(s, items.Held, ReasonLimited, o)
	case online && s.Stage == Canary && f.HookSilent:
		return fail(s, items.Held, ReasonNoHookSignal, o)
	case online && (s.Stage != Canary || f.Hook || waited):
		// Passed; a canary with no session at all passes once the wait
		// is over, as nothing then shows its hooks failing.
		if s.Stage == Canary {
			s.Stage, s.Waiting, s.First = Rolling, clock.Calendar(o.Now), f.Name
		}
		s.unmove()
		return s, true, []Effect{{Kind: Passed, Folder: f.Name, Version: s.Version}}
	case f.Online == "needs_action" && f.Reason != "":
		return fail(s, items.Held, f.Reason, o)
	case waited && !f.Running:
		return fail(s, items.Bad, ReasonDidNotRun, o)
	case waited:
		return fail(s, items.Bad, ReasonNotOnline, o)
	}
	return s, false, nil
}

// Stuck reports whether nothing is left to switch but folders whose switch brought
// no new run: none has one yet, and that may last.
func Stuck(s State, o Obs) bool {
	if s.Over() || s.Stage == Back || len(s.Again) == 0 {
		return false
	}
	return !slices.ContainsFunc(o.Folders, func(f Folder) bool {
		switched := slices.Contains(s.Switched, f.Name) && !s.Ordered(f.Name)
		return !switched && !f.Held && !slices.Contains(s.Again, f.Name)
	})
}

// Outage reports whether the switched folder being judged gets no verdict
// because the host's network is down.
func Outage(s State, o Obs) bool {
	return slices.ContainsFunc(o.Folders, func(f Folder) bool {
		_, judged := s.Judged(f.Name)
		return judged && outage(s, f, o)
	})
}

// Suspended reports whether a switched service gets no verdict for a cause that can last: a
// hold of another module, or no network.
func Suspended(s State, o Obs) bool {
	return slices.ContainsFunc(o.Folders, func(f Folder) bool {
		_, judged := s.Judged(f.Name)
		return judged && (f.HeldElsewhere || outage(s, f, o))
	})
}

// Judging reports whether a switched service is being judged that is to have its verdict
// soon: not while another cause than the version keeps it from one, which can last, nor
// for one that could not be restarted before.
func Judging(s State, o Obs) bool {
	return s.Stage != Back && slices.ContainsFunc(o.Folders, func(f Folder) bool {
		_, judged := s.Judged(f.Name)
		return judged && !f.HeldElsewhere && f.Reason != ReasonAlreadyServed && !slices.Contains(s.Again, f.Name) && !outage(s, f, o)
	})
}

// outage reports whether the switched folder is unreachable while no service
// that is not being judged itself is online either: the host's network is down
// (the probe fails), which no version can be judged by.
func outage(s State, f Folder, o Obs) bool {
	if f.Online != "down" || f.Reason != ReasonUnreachable {
		return false
	}
	for _, x := range o.Folders {
		if _, judged := s.Judged(x.Name); x.Online == "online" && x.Name != f.Name && !judged {
			return false
		}
	}
	return true
}

// fail sends every switched service back and marks the version. Once the first folder has
// passed and the version before cannot run any more, there is nothing to go back to: the
// version stays, and the folder with it.
func fail(s State, state, reason string, o Obs) (State, bool, []Effect) {
	if o.NoWayBack && s.Stage == Rolling {
		folder := s.Moving
		s.unmove()
		return s, true, []Effect{{Kind: Stays, Folder: folder, Version: s.Version, Reason: reason}}
	}
	effs := []Effect{{Kind: SetState, Version: s.Version, State: state, Reason: reason},
		{Kind: RolledBack, Folder: s.Moving, Version: s.Version, Reason: reason}}
	if s.Stage == Canary {
		s.First = s.Moving
	}
	s.Stage, s.Reason = Back, reason
	s.unmove()
	for _, m := range s.Together {
		if m.At.IsZero() {
			effs = append(effs, Effect{Kind: Cancel, Folder: m.Folder})
		}
	}
	s.Together = nil
	effs = append(effs, returns(s, o)...)
	for _, d := range s.Delayed {
		effs = append(effs, Effect{Kind: Undelayed, Folder: d})
	}
	s.Delayed, s.Again = nil, nil
	return s, false, effs
}

func returns(s State, o Obs) []Effect {
	var effs []Effect
	for _, name := range s.Switched {
		effs = append(effs, returnOf(s, name, o))
	}
	return effs
}

// returnOf orders a folder's way back: at once where its service does not run, and where the
// user asked for the version, whatever its sessions do; but a held service that runs would
// not start again.
func returnOf(s State, folder string, o Obs) Effect {
	f, _ := o.folder(folder)
	return Effect{Kind: Return, Folder: folder, Version: s.Previous, Now: !f.Running || s.Now && !f.Held}
}

// back follows the folders on their way back; it is over once each has a run of the
// previous version. One whose return no new run followed in time, as when no launch
// spec could be built, is ordered back again: its service still runs, or would start
// with, the version that failed.
func back(s State, o Obs) (State, []Effect) {
	s.Switched, s.Returning = listedOnly(s.Switched, o), returningOnly(s.Returning, o)
	var effs []Effect
	left := s.Returning[:0]
	for _, r := range s.Returning {
		f, _ := o.folder(r.Folder)
		switch {
		case returned(s, r, f):
			continue
		case r.At.IsZero() || o.Now.Before(r.At.Add(o.OnlineWait)):
		case f.Version != s.Version:
			r.At = o.Now // the service before is still ending, or the new one starts
		default:
			r.At = time.Time{}
			effs = append(effs, returnOf(s, r.Folder, o))
		}
		left = append(left, r)
	}
	s.Returning = left
	if len(s.Switched)+len(s.Returning) == 0 {
		return State{}, []Effect{{Kind: Finished, Version: s.Version}}
	}
	return s, effs
}

// returned reports whether a folder is back: another run than the one replaced came
// with a spec of another version than the one that failed, whether it runs or has
// ended. One that is held and does not run takes the version in use at its next
// start.
func returned(s State, r Returning, f Folder) bool {
	if f.Held && !f.Running {
		return true
	}
	run := f.Process
	if !f.Running {
		run = f.Run
	}
	return f.Version != s.Version && run != (Run{}) && !run.Same(r.Replaced)
}

// pickAfter picks among the folders whose switch was not taken back before those
// whose was, these in the order in which it was; the folder that asked comes after the
// others of the first.
func pickAfter(s State, rest []Folder, immediate bool) (string, bool) {
	fresh := slices.DeleteFunc(slices.Clone(rest), func(f Folder) bool { return slices.Contains(s.Again, f.Name) })
	others := slices.DeleteFunc(slices.Clone(fresh), func(f Folder) bool { return f.Name == s.asker() })
	for _, from := range [][]Folder{others, fresh} {
		if next, ok := pick(s.Stage, from, immediate); ok {
			return next, true
		}
	}
	for _, name := range s.Again {
		i := slices.IndexFunc(rest, func(f Folder) bool { return f.Name == name })
		if i >= 0 && (rest[i].Idle || immediate) {
			return name, true
		}
	}
	return "", false
}

// pick chooses the next folder to switch: an idle one (any one when the
// switch is at once), and for the canary an ordinary folder before the entry,
// one with a session first.
func pick(stage Stage, rest []Folder, immediate bool) (string, bool) {
	if stage == Canary {
		for _, f := range rest {
			if (f.Idle || immediate) && f.Sessions && !f.Entry {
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
// folder, whose run then was replaced (zero when it had none, or one of the
// version already); ok is false for one the rollout no longer wants, whose spec
// then stays as it is.
func Applied(s State, kind, folder string, replaced Run, now time.Time) (State, bool) {
	if s.Over() {
		return s, false
	}
	s = clone(s)
	switch kind {
	case SwitchApplied:
		i := slices.IndexFunc(s.Together, func(m Moved) bool { return m.Folder == folder && m.At.IsZero() })
		switch {
		case s.Stage == Back || i < 0 && (s.Moving != folder || !s.At.IsZero()):
			return s, false
		case i >= 0:
			s.Together[i] = Moved{Folder: folder, At: now, Replaced: replaced}
		default:
			s.At, s.Replaced, s.Arrived, s.Forced = now, replaced, false, false
		}
		s.Switched = append(s.Switched, folder)
		if !slices.Contains(s.Again, folder) { // else it waits until a new run comes
			s.Delayed = without(s.Delayed, folder)
		}
		return s, true
	case ReturnApplied:
		again := slices.IndexFunc(s.Returning, func(r Returning) bool { return r.Folder == folder && r.At.IsZero() })
		if again < 0 && !slices.Contains(s.Switched, folder) {
			return s, false
		}
		s = Returned(s, folder)
		s.Returning = append(s.Returning, Returning{Folder: folder, At: now, Replaced: replaced})
		return s, true
	}
	return s, false
}

// Returned takes a folder out of a way back, as one whose service does not start with
// the previous version either.
func Returned(s State, folder string) State {
	s = clone(s)
	s.Switched = without(s.Switched, folder)
	s.Returning = slices.DeleteFunc(s.Returning, func(r Returning) bool { return r.Folder == folder })
	return s
}

// Due is when the rollout is to be looked at again with no other change:
// the end of the wait of the judged switch or of a return, or when a busy folder's switch has
// waited too long. Zero when nothing is due.
func Due(s State, o Obs) time.Time {
	var due time.Time
	at := func(t time.Time) {
		if due.IsZero() || t.Before(due) {
			due = t
		}
	}
	if s.Over() {
		return due
	}
	if s.Stage == Back {
		for _, r := range s.Returning {
			if !r.At.IsZero() {
				at(r.At.Add(o.OnlineWait))
			}
		}
		return due
	}
	for _, m := range s.moves() {
		if !m.At.IsZero() {
			at(m.At.Add(o.OnlineWait))
		}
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
// orders its returns again, but for one carried out, whose new run is waited for
// from now.
func Resume(s State, o Obs) (State, []Effect) {
	if s.Over() {
		return s, nil
	}
	s = clone(s)
	var effs []Effect
	if s.Stage == Back {
		s.Switched, s.Returning = listedOnly(s.Switched, o), returningOnly(s.Returning, o)
		effs = returns(s, o)
		for i, r := range s.Returning {
			if r.At.IsZero() {
				effs = append(effs, returnOf(s, r.Folder, o))
			} else {
				s.Returning[i].At = o.Now
			}
		}
		return s, effs
	}
	if s.All {
		s.All, s.Switched, s.Together = false, nil, nil
		first := s.Moving // of the stage Canary: online, and still to be judged by its hooks
		s.unmove()
		for _, f := range o.Folders {
			switch {
			case f.Held || f.Version != s.Version:
				continue
			case s.Stage == Canary && f.Name == first:
				s.Moving, s.At, s.Arrived = first, o.Now, true
			default:
				s.Together = append(s.Together, Moved{Folder: f.Name, At: o.Now})
			}
			s.Switched = append(s.Switched, f.Name)
		}
		if s.Stage == Canary && s.Moving == "" { // it is gone: another one is tried
			s = Anew(s, o.Now)
		}
		return s, nil
	}
	for _, name := range slices.Clone(s.Switched) {
		if f, ok := o.folder(name); ok && f.Version != s.Version {
			s.Switched = without(s.Switched, name)
			if name == s.Moving {
				s.At = time.Time{}
			}
			for i := range s.Together {
				if s.Together[i].Folder == name {
					s.Together[i].At = time.Time{}
				}
			}
		}
	}
	for _, m := range slices.Clone(s.Together) {
		i := slices.IndexFunc(s.Together, func(x Moved) bool { return x.Folder == m.Folder })
		if m.At.IsZero() {
			effs = append(effs, Effect{Kind: Cancel, Folder: m.Folder})
			s.Together = slices.Delete(s.Together, i, i+1)
			continue
		}
		s.Together[i].At = o.Now
	}
	if s.Moving != "" {
		if s.At.IsZero() {
			effs = append(effs, Effect{Kind: Cancel, Folder: s.Moving})
			if s.Stage == Canary {
				effs = append(effs, Effect{Kind: SetState, Version: s.Version, State: items.Verified})
			}
			s.unmove()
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

func returningOnly(returning []Returning, o Obs) []Returning {
	return slices.DeleteFunc(returning, func(r Returning) bool {
		_, ok := o.folder(r.Folder)
		return !ok
	})
}

func clone(s State) State {
	s.Switched, s.Delayed, s.Again = slices.Clone(s.Switched), slices.Clone(s.Delayed), slices.Clone(s.Again)
	s.Returning, s.Together = slices.Clone(s.Returning), slices.Clone(s.Together)
	return s
}

// unmove ends the switch or the judging of Moving.
func (s *State) unmove() {
	s.Moving, s.At, s.Replaced, s.Arrived = "", time.Time{}, Run{}, false
}

func without(list []string, name string) []string {
	return slices.DeleteFunc(list, func(x string) bool { return x == name })
}
