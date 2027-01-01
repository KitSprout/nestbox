// Package whenidle holds the actions a module asks the core to carry out once
// a service is idle (Services().WhenIdle), the waiting actions the core keeps,
// and the notification of a restart the core carries out.
package whenidle

import (
	"encoding/json"
	"time"

	"nestbox/internal/ipc"
)

// ActionKind is what a waiting action does.
type ActionKind string

const (
	// Restart restarts the service through the keeper, with its
	// newly built spec when that changed.
	Restart ActionKind = "restart"
	// Stop stops the service gracefully through the keeper.
	Stop ActionKind = "stop"
	// Apply runs the module's named callback, which puts new launch-spec
	// inputs in place, then sends the service's spec; a changed spec
	// restarts the service, an unchanged one leaves it as it is.
	Apply ActionKind = "apply"
	// Callback runs the module's named callback.
	Callback ActionKind = "callback"
)

// NotifyRestart is sent, with a Restarting, when the core carries out a
// restart, or an apply whose new spec replaces the running service, just
// before it goes to the keeper, and only when it starts a run: the module that
// records why a service restarted learns the reason of a restart another
// module ordered.
const NotifyRestart = "restart"

// Restarting is the data of NotifyRestart: the service, the module that
// ordered the restart and the reason it gave. Also holds the other restarts
// that were due at the same time, oldest first: one restart of the service
// carries them all out.
type Restarting struct {
	Service        ipc.Service
	Module, Reason string
	Also           []Restarting
}

// Action is something to do once a service is idle.
type Action struct {
	Kind   ActionKind
	Reason string          // a restart reason, shown in status while it waits
	Name   string          // the callback, for Apply and Callback
	Data   json.RawMessage // handed to the callback
	Now    bool            // carry it out at once
	Module string          // set by the core
	// OnPurpose: a Restart or an Apply that carries out what the user asked for, a
	// restart or a setting, and none that nestbox has a reason of its own for. The
	// service's record begins anew with it.
	OnPurpose bool
}

// Wait is an action waiting for its service to be idle.
type Wait struct {
	Service ipc.Service
	Action
	Since time.Time
}

// Same reports whether w and a are the same action of the same module: a
// newer one replaces the older one's reason and data.
func (w Wait) Same(a Action) bool {
	return w.Kind == a.Kind && w.Module == a.Module && w.Name == a.Name
}
