package inbox_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"nestbox/internal/ipc"
)

// A program on a channel lives through random days: it takes its items, puts them off, fails
// them or says nothing; it is killed, its warden is restarted, the user turns it off and on.
// Whatever happens, no item is lost, none that it took comes again, none goes before one that
// waits or was put off, and it never has more than its window.
func TestNoItemIsLostDoubledOrOutOfOrderWhateverHappens(t *testing.T) {
	t.Parallel()
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			liveOnAChannel(t, rand.New(rand.NewPCG(seed, 7)))
		})
	}
}

func liveOnAChannel(t *testing.T, r *rand.Rand) {
	w := newChannelled(t)
	const window = 3
	x := newTalker(w, "mail", window, false)
	var (
		sent    []string // the ids, in their order
		text    int      // how many lines were looked at
		has     []string // what the program has now
		given   = map[string]int{}
		faults  = map[string]int{}
		taken   = map[string]bool{}
		putOff  = map[string]bool{}
		history []string
	)
	note := func(format string, a ...any) { history = append(history, fmt.Sprintf(format, a...)) }
	short := func(id string) string { return fmt.Sprint("i", slices.Index(sent, id)) }
	reads := func() {
		all := w.h.Keeper.Sent(ipc.TypeChannelIn)
		for _, m := range all[text:] {
			var e struct{ Type, ID string }
			if err := json.Unmarshal([]byte(m.Line), &e); err != nil {
				t.Fatal(err)
			}
			switch e.Type {
			case "hello":
				has = nil
				note("hello")
			case "item":
				at := slices.Index(sent, e.ID)
				note("gets %s", short(e.ID))
				if taken[e.ID] || slices.Contains(has, e.ID) {
					t.Fatalf("%s comes again: %v", short(e.ID), history)
				}
				for _, before := range sent[:max(at, 0)] {
					over := taken[before] || w.state(before) == "failed"
					if putOff[before] && !over || !over && given[before] == 0 {
						t.Fatalf("%s comes before %s was taken: %v", short(e.ID), short(before), history)
					}
				}
				given[e.ID]++
				if has = append(has, e.ID); len(has) > window {
					t.Fatalf("it has %d: %v", len(has), history)
				}
			}
		}
		text = len(all)
	}
	says := func(id, outcome string) {
		note("%s is %s", short(id), outcome)
		has = slices.DeleteFunc(has, func(o string) bool { return o == id })
		switch outcome {
		case "done":
			taken[id] = true
		case "later":
			putOff[id] = true
		case "failed":
			faults[id]++
		}
		x.acks(id, outcome)
		reads()
	}
	x.opens()
	for range 70 {
		reads()
		switch n := r.IntN(20); {
		case n < 5:
			sent = append(sent, "") // so that it has its place before it goes
			d := w.mustSend("a", "extension:mail", "x")
			sent[len(sent)-1] = d
			note("sent %s", short(d))
			w.h.Advance(2 * time.Second)
		case n < 11 && len(has) > 0:
			says(has[r.IntN(len(has))], "done")
		case n == 11 && len(has) > 0:
			says(has[r.IntN(len(has))], "later")
		case n == 12 && len(has) > 0:
			says(has[r.IntN(len(has))], "failed")
		case n == 13:
			note("the warden restarts")
			var acked string
			if len(has) > 0 && r.IntN(2) == 0 { // it takes one while there is no warden
				acked = has[r.IntN(len(has))]
			}
			w.h.Restart()
			if reads(); acked != "" {
				note("%s is done meanwhile", short(acked))
				taken[acked] = true
				x.acks(acked, "done")
			}
			x.opens()
		case n == 14:
			note("it is killed")
			if len(has) > 0 {
				faults[has[0]]++
			}
			w.h.Keeper.ExitOf(x.svc, 1)
			w.h.Settle()
			reads()
			x.opens()
		case n == 15:
			note("off and on")
			x.off = true
			x.agreed()
			w.h.Advance(time.Duration(r.IntN(100)) * time.Second)
			x.off = false
			x.agreed()
			reads()
			x.opens()
		default: // no item is with it for longer than it may take
			w.h.Advance(time.Duration(r.IntN(8)) * time.Second)
		}
	}
	for i := 0; i < 400 && slices.ContainsFunc(sent, func(id string) bool { return w.state(id) == "unread" }); i++ {
		if reads(); len(has) > 0 {
			says(has[0], "done")
			continue
		}
		w.h.Advance(time.Minute)
	}
	for _, id := range sent {
		switch s := w.state(id); {
		case s == "read" && taken[id], s == "failed" && faults[id] > 1:
		default:
			t.Errorf("%s is %s, taken %v, failed %d times, given %d times: %v", short(id), s, taken[id], faults[id], given[id], history)
		}
	}
}
