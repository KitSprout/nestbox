package core

import (
	"time"

	"nestbox/internal/ipc"
)

// ServiceUnknown is the state of a service of which the keeper has not said it.
const ServiceUnknown = "unknown"

// ServiceState is how a service stands, in the words all kinds share, why, and since
// when; ServiceUnknown while the keeper has not said what runs.
func ServiceState(c Core, of ipc.Service) (state, reason string, since time.Time) {
	p, reported := c.Servers().StateOf(of)
	holds := c.Services().Holds(of)
	switch {
	case reported && (p.State == ipc.StateRunning || p.State == ipc.StateStarting):
		return p.State, "", p.Since
	case !reported && c.Facts().Keeper().Version == "":
		return ServiceUnknown, "", time.Time{}
	case len(holds) > 0:
		for _, h := range holds {
			if h.Reason == ipc.HoldOff {
				return ipc.HoldOff, "", h.Since
			}
		}
		return ipc.StateHeld, holds[0].Reason, holds[0].Since
	case c.Facts().WaitsFor(of) != "":
		return ipc.StateStarting, c.Facts().WaitsFor(of), time.Time{}
	case !reported, p.State == ipc.StateHeld:
		// Held by no hold of a module: its turn to start comes, as after an update,
		// when one service starts first.
		return ipc.StateStarting, "", time.Time{}
	case p.State == ipc.StateExited || p.State == ipc.StateBackoff:
		reason = p.EndReason()
	}
	return p.State, reason, p.Since
}
