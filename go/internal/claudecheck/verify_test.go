package claudecheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"nestbox/internal/claudecli"
)

func TestVerifyPassesAGoodVersion(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.347", Auth: loggedIn})
	if err := Verify(context.Background(), c, mustVersion(t, "2.1.347"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPassesALoggedOutAccount(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.347", Auth: map[string]any{"loggedIn": false}, AuthExit: 1})
	if err := Verify(context.Background(), c, mustVersion(t, "2.1.347"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyFailures(t *testing.T) {
	want := mustVersion(t, "2.1.347")
	cases := map[string]fakeControl{
		"another version":       {Version: "2.1.348", Auth: loggedIn},
		"no version":            {VersionOutput: "\n", Auth: loggedIn},
		"auth status not JSON":  {Version: "2.1.347", AuthRaw: "logged in"},
		"no help":               {Version: "2.1.347", Auth: loggedIn, HelpText: "error: something went wrong\n"},
		"auth status exits two": {Version: "2.1.347", Auth: loggedIn, AuthExit: 2},
	}
	for name, ctl := range cases {
		c := newTestCLI(t, ctl)
		if err := Verify(context.Background(), c, want, nil); !errors.Is(err, ErrUnverified) {
			t.Errorf("%s: err = %v, want ErrUnverified", name, err)
		}
	}
}

func TestVerifyRefusesAVersionBelowTheMinimum(t *testing.T) {
	for _, v := range []string{"2.1.338", "2.0.999", "1.9.400"} {
		c := newTestCLI(t, fakeControl{Version: v, Auth: loggedIn})
		err := Verify(context.Background(), c, mustVersion(t, v), nil)
		if !errors.Is(err, ErrBelowMinimum) || !errors.Is(err, ErrUnverified) {
			t.Errorf("%s: err = %v", v, err)
		}
	}
}

func TestVerifyWithoutAnAnswerIsNoVerdict(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Version: "2.1.347", Auth: loggedIn, Hang: []string{"help"}, RecordDir: rec})
	errc := make(chan error, 1)
	go func() { err := Verify(context.Background(), c, mustVersion(t, "2.1.347"), nil); errc <- err }()
	// The version run has ended once the help run has recorded itself; the
	// one timer armed then is the help run's limit.
	waitForRecords(t, rec, 2)
	c.clk.BlockUntil(1)
	c.clk.Advance(time.Minute)
	err := <-errc
	if !errors.Is(err, claudecli.ErrNoAnswer) || errors.Is(err, ErrUnverified) {
		t.Fatalf("err = %v, want ErrNoAnswer alone", err)
	}
}

// cancelled is a Claude Code whose help run is cut off by its caller.
type cancelled struct {
	testCLI
	cancel context.CancelFunc
}

func (c cancelled) Short(ctx context.Context, args ...string) (claudecli.Printed, error) {
	c.cancel()
	return c.testCLI.Short(ctx, args...)
}

func TestVerifyThatIsCancelledIsNoVerdict(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.347", Auth: loggedIn})
	ctx, cancel := context.WithCancel(context.Background())
	err := Verify(ctx, cancelled{c, cancel}, mustVersion(t, "2.1.347"), nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnverified) {
		t.Fatalf("err = %v, want the cancel alone", err)
	}
}
