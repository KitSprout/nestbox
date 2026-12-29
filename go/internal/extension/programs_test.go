package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/progtest"
	"nestbox/internal/proc"
)

// shell is a run of body with /bin/sh as an extension's program, apart, on a clock that stands still until the test moves it.
func shell(t *testing.T, body string) (Program, *clocktest.Fake) {
	t.Helper()
	clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	return Program{Name: "sh", Args: []string{"/bin/sh", "-c", body}, Environ: os.Environ(), Apart: true, Clock: clk}, clk
}

type did struct {
	res Result
	err error
}

func doing(ctx context.Context, r Program) <-chan did {
	got := make(chan did, 1)
	go func() { res, err := r.Do(ctx); got <- did{res, err} }()
	return got
}

// At its limit a program is asked with SIGTERM, when its caller is gone with
// SIGINT, and killed once the grace is over; apart with what it started, else
// alone.
func TestAProgramIsAskedToEndAndThenKilled(t *testing.T) {
	t.Parallel()
	progtest.Interruptible(t)
	// It does not wait for the sleep: a shell can miss a signal that comes just
	// before it waits, and would hear it only when that sleep is over.
	const body = `trap 'echo TERM' TERM; trap 'echo INT' INT
sleep 300 2>/dev/null >&2 & echo $!; i=0; while [ $i -lt 1000 ]; do i=$((i+1)); sleep 0.05; done`
	for _, apart := range []bool{true, false} {
		for _, limit := range []bool{true, false} {
			t.Run(fmt.Sprintf("apart %v, limit %v", apart, limit), func(t *testing.T) {
				t.Parallel()
				r, clk := shell(t, body)
				w, next := progtest.Said(t)
				r.Stdout, r.Apart = w, apart
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				want := "INT"
				if limit {
					r.Timeout, want = time.Minute, "TERM"
				}
				got := doing(ctx, r)
				left := progtest.Child(t, next())
				if limit {
					clk.BlockUntil(1)
					clk.Advance(r.Timeout)
				} else {
					cancel()
				}
				if sig := next(); sig != want {
					t.Errorf("got %s first, want %s", sig, want)
				}
				clk.BlockUntil(1)
				select {
				case d := <-got:
					t.Errorf("ended before the grace was over: %+v", d)
				default:
				}
				clk.Advance(StopGrace)
				d := clocktest.Receive(t, "the end of the run", got)
				if d.err != nil || d.res.TimedOut != limit || d.res.Stopped == limit || d.res.Code != 1 {
					t.Errorf("%+v", d)
				}
				if apart {
					progtest.Gone(t, "what it started", left)
				} else if !progtest.Runs(left) {
					t.Error("what it started was ended with it")
				}
			})
		}
	}
}

// A program that ends when it is asked is not waited for longer, and what it
// started and left ends with it; past its caller's time it was stopped.
func TestAProgramThatEndsWhenAskedLeavesNothing(t *testing.T) {
	t.Parallel()
	progtest.Interruptible(t)
	r, clk := shell(t, "sleep 300 >/dev/null 2>&1 & echo $!; wait")
	w, next := progtest.Said(t)
	r.Stdout = w
	ctx, cancel := clock.WithTimeout(context.Background(), clk, time.Minute)
	defer cancel()
	got := doing(ctx, r)
	left := progtest.Child(t, next())
	clk.Advance(time.Minute)
	if d := clocktest.Receive(t, "the end of the run", got); d.err != nil || !d.res.Stopped || d.res.TimedOut || d.res.Code != 1 {
		t.Errorf("%+v", d)
	}
	progtest.Gone(t, "what it started", left)
}

// A terminal is handed to the program itself, on all three streams.
func TestAProgramGetsTheTerminal(t *testing.T) {
	t.Parallel()
	master, tty, err := proc.OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer tty.Close()
	r, _ := shell(t, "test -t 0 && test -t 1 && test -t 2")
	r.Apart, r.Stdin, r.Stdout, r.Stderr = false, tty, tty, tty
	if res, err := r.Do(context.Background()); err != nil || res.Code != 0 {
		t.Errorf("%+v %v", res, err)
	}
}

// A program that ends by itself has ended as it says, and what it left running
// goes on, whether that holds its output or not.
func TestWhatAProgramLeavesRunningGoesOn(t *testing.T) {
	progtest.During(t, &pipeGrace, progtest.Short)
	progtest.Together(t, func(t *testing.T, code int, body string) {
		for _, apart := range []bool{true, false} {
			r, _ := shell(t, body)
			r.Apart = apart
			res, err := r.Do(context.Background())
			if err != nil || res.Code != code || res.TimedOut || res.Stopped {
				t.Errorf("apart %v: %+v %v, want %d", apart, res, err, code)
			}
			if left := progtest.Child(t, string(res.Stdout)); !progtest.Runs(left) {
				t.Errorf("apart %v: what it left running was ended", apart)
			}
		}
	})
}

func TestAProgramApartHasAGroupOfItsOwn(t *testing.T) {
	t.Parallel()
	for _, apart := range []bool{true, false} {
		r, _ := shell(t, "echo $$; ps -o pgid= -p $$")
		r.Apart = apart
		res, err := r.Do(context.Background())
		var pid, group int
		if _, serr := fmt.Sscan(string(res.Stdout), &pid, &group); err != nil || serr != nil {
			t.Fatalf("%+v %v %v", res, err, serr)
		}
		if want := map[bool]int{true: pid, false: syscall.Getpgrp()}[apart]; group != want {
			t.Errorf("apart %v: group %d, want %d (program %d)", apart, group, want, pid)
		}
	}
}

// More than nestbox keeps is an error of a program that succeeded; one that
// failed has failed, and what it says on its error output is only cut.
func TestAProgramThatPrintsMoreThanIsKept(t *testing.T) {
	if s := (&OutputError{}).Error(); s != "it printed more than 32 MB" {
		t.Errorf("the reason: %q", s)
	}
	progtest.During(t, &outputMax, 1000)
	for body, want := range map[string]struct {
		code, kept int
		over       bool
	}{
		"head -c %d /dev/zero":               {0, outputMax, false},
		"head -c %d /dev/zero; echo":         {1, outputMax, true},
		"head -c %d /dev/zero; echo; exit 3": {3, outputMax, false},
		"head -c %d /dev/zero >&2; echo >&2": {0, 0, false},
	} {
		r, _ := shell(t, fmt.Sprintf(body, outputMax))
		res, err := r.Do(context.Background())
		var over *OutputError
		if errors.As(err, &over) != want.over || !want.over && err != nil || res.Code != want.code || len(res.Stdout) != want.kept || len(res.Stderr) > outputMax {
			t.Errorf("%s: code %d, %d and %d bytes, %v", body, res.Code, len(res.Stdout), len(res.Stderr), err)
		}
	}
}

// Where its output cannot be passed on a program that ends well has failed.
func TestAProgramWhoseOutputIsNotTakenFailed(t *testing.T) {
	t.Parallel()
	for body, code := range map[string]int{"echo x": 1, "echo x; exit 3": 3} {
		r, _ := shell(t, body)
		r.Stdout = progtest.Refusing{}
		if res, err := r.Do(context.Background()); err != nil || res.Code != code {
			t.Errorf("%s: %+v %v, want %d", body, res, err, code)
		}
	}
}

// One writer for both outputs gets them in the order written.
func TestAProgramsOutputsIntoOneWriterKeepTheirOrder(t *testing.T) {
	t.Parallel()
	r, _ := shell(t, "for i in 1 2 3; do echo o$i; echo e$i >&2; done")
	var both strings.Builder
	r.Stdout, r.Stderr = &both, &both
	if res, err := r.Do(context.Background()); err != nil || res.Code != 0 || both.String() != "o1\ne1\no2\ne2\no3\ne3\n" {
		t.Errorf("%q %+v %v", both.String(), res, err)
	}
}

func TestAProgramGetsWhatItIsGivenToRead(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.WriteString(f, "a file"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	for want, in := range map[string]io.Reader{"": nil, "bytes": bytes.NewReader([]byte("bytes")), "a file": f} {
		r, _ := shell(t, "cat")
		r.Stdin = in
		if res, err := r.Do(context.Background()); err != nil || res.Code != 0 || string(res.Stdout) != want {
			t.Errorf("%q: %+v %v", want, res, err)
		}
	}
}

func TestAProgramThatDoesNotStart(t *testing.T) {
	t.Parallel()
	r, _ := shell(t, "")
	r.Name, r.Args = "/no/such/program", []string{"/no/such/program"}
	if res, err := r.Do(context.Background()); err == nil || err.Error() != "/no/such/program could not be started: no such file or directory" || res.Code != 1 {
		t.Errorf("a file that is not there: %+v %v", res, err)
	}
	r.Name, r.Args = "no-such-program-here", []string{"no-such-program-here"}
	if _, err := r.Do(context.Background()); err == nil ||
		err.Error() != `no-such-program-here could not be started: exec: "no-such-program-here": executable file not found in $PATH` {
		t.Errorf("a name that is not in PATH: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, _ = shell(t, "sleep 300")
	if res, err := r.Do(ctx); err != nil || !res.Stopped || res.Code != 1 {
		t.Errorf("stopped before it began: %+v %v", res, err)
	}
}

func TestTheExitCodesOfAProgram(t *testing.T) {
	t.Parallel()
	r, _ := shell(t, "")
	for code, want := range map[string]int{"exit 0": 0, "exit 2": 2, "exit 3": 3, "exit 4": 1, "exit 5": 1, "exit 6": 6, "exit 7": 7, "exit 42": 1, "kill -9 $$": 1} {
		r.Args = []string{"/bin/sh", "-c", code}
		if res, err := r.Do(context.Background()); err != nil || res.Code != want {
			t.Errorf("%s: %+v %v, want %d", code, res, err, want)
		}
	}
}
