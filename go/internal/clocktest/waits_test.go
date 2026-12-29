package clocktest

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUntilWaitsAndSaysWhatDidNotCome(t *testing.T) {
	t.Parallel()
	var there atomic.Bool
	go there.Store(true)
	Until("the other goroutine", there.Load)
	defer func() {
		if got := fmt.Sprint(recover()); got != "clocktest: waited 1ms for a word" {
			t.Errorf("it ends with %q", got)
		}
	}()
	until(time.Millisecond, "a word", func() bool { return false })
}

// noted is a test that notes how it was failed.
type noted struct {
	testing.TB
	said string
}

func (n *noted) Helper()                   {}
func (n *noted) Fatalf(f string, a ...any) { n.said = fmt.Sprintf(f, a...); panic(n) }

func failure(run func(t testing.TB)) (said string) {
	n := &noted{}
	defer func() { _ = recover(); said = n.said }()
	run(n)
	return ""
}

func TestReceiveWaitsAndSaysWhatDidNotCome(t *testing.T) {
	t.Parallel()
	ch := make(chan int)
	go func() { ch <- 7; close(ch) }()
	if a, b := Receive(t, "a number", ch), Receive(t, "the end", ch); a != 7 || b != 0 {
		t.Errorf("received %d and %d", a, b)
	}
	if got := failure(func(t testing.TB) { receive(t, time.Millisecond, "a number", make(chan int)) }); got != "waited 1ms for a number" {
		t.Errorf("it ends with %q", got)
	}
}

func TestLinesEndWithWhatCouldNotBeRead(t *testing.T) {
	t.Parallel()
	all := []string{"one", "two"}
	read := func() (string, error) {
		if len(all) == 0 {
			return "ha", errors.New("closed")
		}
		s := all[0]
		all = all[1:]
		return s, nil
	}
	next := Lines(t, "the program's word", read)
	if a, b := next(), next(); a != "one" || b != "two" {
		t.Errorf("read %q and %q", a, b)
	}
	if got := failure(func(t testing.TB) { Lines(t, "its word", read)() }); !strings.Contains(got, `its word: after "ha": closed`) {
		t.Errorf("it ends with %q", got)
	}
}
