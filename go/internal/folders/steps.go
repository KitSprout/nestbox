package folders

import (
	"strconv"
	"strings"

	"nestbox/internal/core/change"
)

// step is one recorded step of a change that has several.
type step struct {
	name string
	run  func(done func(error))
}

// runSteps carries out the steps after the one the change's record names,
// recording each when it is done, so an interrupted change resumes at its
// first unfinished step and never repeats one. A step's error fails the
// change, which the core retries from that step. entered is told each step
// as it begins; finish runs when every step is done.
func (m *Module) runSteps(a *change.Applying, steps []step, entered func(name string), finish func()) {
	from := 0
	if p := a.Progress(); p != "" {
		for i, s := range steps {
			if s.name == p {
				from = i + 1
			}
		}
	}
	var next func(i int)
	next = func(i int) {
		if i == len(steps) {
			finish()
			return
		}
		entered(steps[i].name)
		steps[i].run(func(err error) {
			if err != nil {
				a.Fail(err)
				return
			}
			a.Step(steps[i].name)
			next(i + 1)
		})
	}
	next(from)
}

// joinItems writes a list of affected items as one text; a list too long for
// the session-start text is given as a count.
func joinItems(items []string) string {
	s := strings.Join(items, "; ")
	if len(s) > expiryTextMax {
		return itemsCount(len(items))
	}
	return s
}

func itemsCount(n int) string {
	if n == 1 {
		return "1 item"
	}
	return strconv.Itoa(n) + " items"
}
