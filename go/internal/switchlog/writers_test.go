package switchlog

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// A hundred writes at once, on a busy computer, can keep one of the writers waiting for
// longer than the few of a switch ever do; without its turn it writes over the others.
func init() { logLockWait = time.Minute }

// The keeper notes the end of a switch while the new warden adds what it did after the
// conversion: neither takes away what the other wrote.
func TestTwoWritersOfTheLogKeepEachOthersLines(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	const each = 25
	var all sync.WaitGroup
	for w := range 4 {
		all.Go(func() {
			for i := range each {
				what := fmt.Sprintf("%d/%d", w, i)
				if w == 0 {
					if err := note(lay, clock.Real(), &Journal{ID: "sw-1"}, func(log *logx.Logger) { log.Info(opEnd, "ended") }); err != nil {
						t.Error(err)
					}
				} else if err := WriteRecord(lay, clock.Real(), "sw-1", "0.5.0", []Line{{What: what, Entries: 1}}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	all.Wait()
	if lines, err := ReadRecord(lay, "sw-1"); err != nil || len(lines) != 3*each {
		t.Errorf("%d lines of %d, %v", len(lines), 3*each, err)
	}
}
