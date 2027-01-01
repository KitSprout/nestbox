package fakeclaude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
)

// TestProcess is the process of the test that wrote a control file. Whatever the
// stand-in runs under that file ends once it is gone: a test run that is killed
// cleans nothing up, and what it started would run on.
type TestProcess struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Run     string    `json:"run,omitempty"`
}

var thisProcess = sync.OnceValue(func() *TestProcess {
	i, err := proc.System().Get(os.Getpid())
	if err != nil {
		return nil
	}
	return &TestProcess{PID: i.PID, Started: i.Start, Run: i.Run}
})

// MarshalJSON writes a control file's content, with the process that writes it
// where Test names none.
func (c Control) MarshalJSON() ([]byte, error) {
	type plain Control
	if c.Test == nil {
		c.Test = thisProcess()
	}
	return json.Marshal(plain(c))
}

// testLook is how often a process of the stand-in looks whether its test still
// runs.
const testLook = 500 * time.Millisecond

// endWith ends this process once p is gone. A look that fails for another reason
// says nothing.
func endWith(p *TestProcess) {
	if p == nil {
		return
	}
	go func() {
		for {
			i, err := proc.System().Get(p.PID)
			if errors.Is(err, proc.ErrNotFound) || err == nil && (i.Ended || !i.Is(p.Started, p.Run)) {
				os.Exit(1)
			}
			_ = clock.Sleep(context.Background(), clock.Real(), testLook)
		}
	}()
}
