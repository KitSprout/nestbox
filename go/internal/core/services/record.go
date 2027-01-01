// Package services keeps one record of each service, whatever its kind: when its
// last run began, when and how a run last ended, how often it was started again
// after it had ended by itself since it was last started on purpose, and how many
// runs in a row were short. The core gives it what the keeper says of the services
// (Book).
package services

import (
	"time"

	"nestbox/internal/ipc"
)

// Stable is the normal running after which a run is not a short one: the time after
// which the keeper's restart delays begin anew.
var Stable = time.Duration(ipc.DefaultRestart().StableAfter)

// Record is what is known of a service's runs. What nobody saw is left as it was:
// a run whose end was not told leaves the end of the one before it.
type Record struct {
	Service ipc.Service
	// Started is when the last run began; zero before any did.
	Started time.Time
	// Ended is when a run last ended, as far as that was told, with its exit code or
	// the signal that ended it; Asked says that the keeper was asked to end it.
	Ended    time.Time
	ExitCode *int
	Signal   string
	Asked    bool
	// Restarts counts the starts that followed a run which had ended by itself, since
	// the start on purpose (added, set, updated or restarted by the user). One that
	// nestbox or the computer brought about, for a new version, after a boot or once
	// the network was back, is none. A start that the system refused counts as a run
	// that ended by itself.
	Restarts int
	// ShortEnds counts the runs in a row that ended by themselves before Stable.
	ShortEnds int

	// onPurpose: the next start is one on purpose.
	onPurpose bool
	// pid is the run under way, 0 for none. The keeper named by keeper is the
	// parent of every run, so its services never have one pid twice at a time.
	pid    int
	keeper string
	// total is the keeper's own count of restarts when it was last heard. It grows by
	// one for each run that ends by itself, also for one that no warden heard of,
	// and begins at 0 with each keeper.
	total int
	next  next
}

// next is what the record knows of the start to come.
type next string

const (
	nextOpen    next = ""        // nothing: it counts for nothing
	nextDue     next = "due"     // the run ended by itself, and the keeper has not counted a restart for it
	nextCounted next = "counted" // the keeper has counted it, and so has the record
)

// same reports whether a and b say the same, so that nothing is written.
func (r Record) same(b Record) bool {
	code := r.ExitCode == nil && b.ExitCode == nil || r.ExitCode != nil && b.ExitCode != nil && *r.ExitCode == *b.ExitCode
	times := r.Started.Equal(b.Started) && r.Ended.Equal(b.Ended)
	r.ExitCode, r.Started, r.Ended = b.ExitCode, b.Started, b.Ended
	return code && times && r == b
}

// report is one state of a service as the record takes it.
type report struct {
	ipc.ServiceProc
	keeper string    // the keeper whose count Restarts is; "" for the one the record knows
	now    time.Time // by the calendar
	// ran is how long the run under way has lasted by the warden's clock; below 0
	// when that is not known.
	ran time.Duration
	// first: there is no record yet. taken: the service was there before the
	// record, so that what the keeper has counted so far belongs to it.
	first, taken bool
}

// ends reports whether the state says how a run ended.
func (p report) ends() bool {
	return p.State != ipc.StateRunning && p.State != ipc.StateStarting && (p.ExitCode != nil || p.Signal != "")
}

func (p report) refused() bool {
	return p.State == ipc.StateExited && p.ExitCode != nil && *p.ExitCode == ipc.ExitStartRefused && p.Signal == ""
}

// at is when the state began, to the millisecond, as the table holds it.
func (p report) at() time.Time {
	if p.Since.IsZero() {
		return milli(p.now)
	}
	return milli(p.Since)
}

// hear takes a state the keeper reports. The same state told again changes nothing.
func (r *Record) hear(p report) {
	if !p.first && (p.keeper != "" && r.keeper != "" && p.keeper != r.keeper || p.Restarts < r.total) {
		// Another keeper: every run of the one before is over, and how it ended is not
		// known. This one began the service before it counted any restart.
		// A start that the one before had counted and not made is that first one.
		r.pid, r.total = 0, 0
		if p.Restarts > 0 && r.next != nextCounted {
			if r.next == nextDue {
				r.Restarts++
			}
			r.next = nextOpen
		}
	}
	if p.keeper != "" {
		r.keeper = p.keeper
	}
	if p.first && !p.taken {
		r.total = p.Restarts
	}
	// Each restart the keeper counted since is a run that ended by itself; those
	// beyond the one that is due were not told.
	counted := p.Restarts - r.total
	untold := counted
	if counted > 0 {
		if r.next == nextDue {
			untold--
		}
		r.Restarts += counted
		r.total, r.next = p.Restarts, nextCounted
	}
	known := r.pid != 0
	last := p.State == ipc.StateBackoff && untold > 0 // the state tells the end of the last of them
	if last && untold == 1 && known {
		untold = 0 // the run the record knows
		r.end(p, p.at().Sub(r.Started))
		r.next = nextCounted
	} else if untold > 0 {
		p.ran = -1 // of a run that was not told
		if !r.Started.IsZero() && p.now.Sub(r.Started) < Stable {
			r.ShortEnds += untold // there was no time for a longer one
			p.ran = 0
		}
		if last {
			r.told(p)
			r.pid = 0
		}
	}
	switch {
	case p.State == ipc.StateRunning:
		if p.PID == r.pid {
			return
		}
		r.begin(p.first, untold)
		r.pid, r.Started = p.PID, milli(p.Start)
		if p.Start.IsZero() {
			r.Started = p.at()
		}
	case p.State == ipc.StateStarting:
	case p.refused() && (counted > 0 || !p.at().Equal(r.Ended)): // two can fall into one millisecond
		r.begin(p.first, untold)
		r.end(p, 0)
	case r.pid != 0 && p.ends():
		r.end(p, p.ran)
	case r.pid != 0 || p.first && p.ends():
		if p.first {
			r.told(p)
		}
		r.pid = 0
	}
}

// begin counts a start, untold being the runs that ended by themselves before it
// and were not told.
func (r *Record) begin(first bool, untold int) {
	switch {
	case r.onPurpose:
		r.onPurpose, r.Restarts = false, max(untold, 0)
		if r.Restarts == 0 {
			r.ShortEnds = 0
		}
	case !first && r.next == nextDue:
		r.Restarts++
	}
	r.next = nextOpen
}

// end takes the end of the run under way, or of a start that was refused, after it
// ran for ran; below 0 when that is not known.
func (r *Record) end(p report, ran time.Duration) {
	r.told(p)
	r.pid, r.next = 0, nextOpen
	if !p.Asked {
		r.next = nextDue
	}
	switch {
	case ran >= Stable:
		r.ShortEnds = 0
	case ran >= 0 && !p.Asked:
		r.ShortEnds++
	}
}

func (r *Record) told(p report) {
	r.Ended, r.ExitCode, r.Signal, r.Asked = p.at(), p.ExitCode, p.Signal, p.Asked
}

// purpose says that the user has the service start: the figures begin anew, and the
// start that follows is no restart.
func (r *Record) purpose() { r.onPurpose, r.Restarts, r.ShortEnds = true, 0, 0 }

func milli(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }
