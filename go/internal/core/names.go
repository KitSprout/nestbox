package core

import (
	"nestbox/internal/core/holds"
	"nestbox/internal/core/loop"
	"nestbox/internal/core/requests"
)

// What a module names of the core's parts, which it does not import itself.

type (
	// Timer is a timer of the loop, Phase the order of what falls on the same moment.
	Timer = loop.Timer
	Phase = loop.Phase
	// Hold is one reason that keeps a service from being started.
	Hold = holds.Hold
	// Call is one operation call as a Handler sees it.
	Call          = requests.Call
	Handler       = requests.Handler
	Signal        = requests.Signal
	UpdateRequest = requests.UpdateRequest
)

// The phases (loop.Phase).
const (
	Observe = loop.Observe
	Judge   = loop.Judge
	Act     = loop.Act
	Report  = loop.Report
)

const (
	RunawayLimit = loop.RunawayLimit
	EntryFolder  = requests.EntryFolder
	CodeScope    = requests.CodeScope
)
