package clocktest

import (
	"fmt"
	"runtime/debug"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// A test that waits for something real, a program or another goroutine, waits by
// one of these: what does not come ends the test with what it waited for, in
// place of the package's limit with none.

// Patience is how long a test waits for something real, in real time: generous
// for a loaded host, and reached only by a test that would never finish.
const Patience = 2 * time.Minute

// untilPause is the time between two looks of Until.
const untilPause = 100 * time.Microsecond

// Until looks again and again until ok holds. After Patience it panics with
// what, since it may stand in any goroutine, where t.Fatal would end that one
// alone and leave the test waiting.
func Until(what string, ok func() bool) { until(Patience, what, ok) }

func until(limit time.Duration, what string, ok func() bool) {
	real := clock.Real()
	for end := real.Now().Add(limit); !ok(); {
		if !real.Now().Before(end) {
			debug.SetTraceback("all") // what was waited for stands in another goroutine
			panic(fmt.Sprintf("clocktest: waited %s for %s", limit, what))
		}
		<-real.NewTimer(untilPause).C()
	}
}

// Receive is the next value of ch, or the zero value once it is closed. After
// Patience it fails the test with what; it stands in the test's own goroutine.
func Receive[T any](t testing.TB, what string, ch <-chan T) T {
	t.Helper()
	return receive(t, Patience, what, ch)
}

func receive[T any](t testing.TB, limit time.Duration, what string, ch <-chan T) (v T) {
	t.Helper()
	late := clock.Real().NewTimer(limit)
	defer late.Stop()
	select {
	case v = <-ch:
	case <-late.C():
		t.Fatalf("waited %s for %s", limit, what)
	}
	return v
}

// Lines gives the lines that read reads one by one, each once it is there, for a
// program that tells the test something and may never come to it.
func Lines(t testing.TB, what string, read func() (string, error)) func() string {
	type line struct {
		text string
		err  error
	}
	return func() string {
		t.Helper()
		got := make(chan line, 1)
		go func() { s, err := read(); got <- line{s, err} }()
		l := Receive(t, what, got)
		if l.err != nil {
			t.Fatalf("%s: after %q: %v", what, l.text, l.err)
		}
		return l.text
	}
}
