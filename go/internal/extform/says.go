package extform

import (
	"time"

	"nestbox/internal/manifest/envelope"
)

// Says is what an extension last said of itself: by its health check, or on the channel
// of its background service.
type Says struct {
	Health *Health `json:"health,omitempty"`
	Page   string  `json:"page,omitempty"` // where its page is, said on the channel
	// Run is the process of the service that said it, 0 for the health check. What a run
	// said counts while that runs: the next one says it anew.
	Run int `json:"run,omitempty"`
	// Began is when that run began: another one can have the same process number.
	Began time.Time `json:"began,omitzero"`
	// Revision is that of the row for which the health check ran: what it said of the
	// extension as it was before a change does not count after it.
	Revision int64 `json:"revision,omitempty"`
}

// Health is how an extension said that it stands.
type Health struct {
	State   string    `json:"state"` // HealthOK or HealthProblem
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// The states of Health; HealthChecking is shown while the first check runs.
const (
	HealthOK       = envelope.HealthOK
	HealthProblem  = envelope.HealthProblem
	HealthChecking = "checking"
)

// HealthNote is how an extension said that it stands, for whoever shows it.
type HealthNote struct {
	Last     *Health // nil while it said nothing
	Checking bool    // its check runs now
}
