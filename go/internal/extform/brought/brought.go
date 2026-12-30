// Package brought follows what becomes of the extensions that the version switched to did
// not run, for the command that asked for the switch.
package brought

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/extform"
)

const (
	every = time.Second
	// unseen is how long a nestbox that answers may not know of the switch, away how long
	// none may answer.
	unseen = 10 * time.Second
	away   = time.Minute
	// saidAfter is after how long the wait is told, limit when it ends.
	saidAfter = 5 * time.Second
	limit     = 30 * time.Minute
)

// Follow is one such wait.
type Follow struct {
	Clock  clock.Clock
	Switch string                       // its id
	Ask    func() (api.Response, error) // extform.OpAfterSwitch, without arguments
	Say    func(line string)
	// Pause waits; false ends the wait, for one that the user ended.
	Pause func(time.Duration) bool
	// Scale is how much faster all of it is; 0 for as it is.
	Scale float64
}

func (f Follow) scaled(d time.Duration) time.Duration {
	if f.Scale > 0 {
		return time.Duration(float64(d) * f.Scale)
	}
	return d
}

// goesOn is said where the wait ends before the extensions were gone through.
const goesOn = "Their update goes on without this command; 'nestbox extensions' shows how they stand."

// Read is the answer to extform.OpAfterSwitch; false where there is none.
func Read(resp api.Response, err error) (a extform.AfterSwitch, ok bool) {
	return a, err == nil && resp.OK && resp.DecodeData(&a) == nil
}

// Rows says what became of each of the extensions names, as it is known, and gives it back.
func (f Follow) Rows(names []string) []extform.Brought {
	if len(names) == 0 {
		return nil
	}
	var rows []extform.Brought
	began := f.Clock.Now()
	answered, known, told := began, began, false
	for {
		resp, err := f.Ask()
		if err == nil && resp.Error != nil && resp.Error.Code == api.CodeUnknownOp {
			return nil // a nestbox of before
		}
		a, ok := Read(resp, err)
		now := f.Clock.Now()
		if ok {
			answered = now
		}
		if ok && a.Switch == f.Switch {
			known = now
			for _, r := range a.Rows { // a nestbox that was started again begins anew
				if !slices.ContainsFunc(rows, func(b extform.Brought) bool { return b.Name == r.Name }) {
					rows = append(rows, r)
					f.Say(r.Text)
				}
			}
			if a.Over {
				return rows
			}
		}
		switch {
		case now.Sub(answered) >= f.scaled(away), ok && now.Sub(known) >= f.scaled(unseen):
			f.Say("nestbox does not say what became of the extensions that rest; 'nestbox extensions' shows how they stand.")
			return rows
		case now.Sub(began) >= f.scaled(limit):
			f.Say(goesOn)
			return rows
		case !told && now.Sub(began) >= f.scaled(saidAfter):
			told = true
			f.Say("Updating the extensions that rest: " + strings.Join(names, ", ") + ".")
		}
		if !f.Pause(f.scaled(every)) {
			f.Say(goesOn)
			return rows
		}
	}
}
