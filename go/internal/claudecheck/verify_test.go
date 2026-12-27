package claudecheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"nestbox/internal/claudecli"
)

func TestVerifyPassesAGoodVersion(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.327", Auth: loggedIn})
	got, err := Verify(context.Background(), c, mustVersion(t, "2.1.327"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version.String() != "2.1.327" || len(got.Help.PermissionModes) != 6 {
		t.Errorf("verified %+v", got)
	}
}

func TestVerifyPassesALoggedOutAccount(t *testing.T) {
	c := newTestCLI(t, fakeControl{Version: "2.1.327", Auth: map[string]any{"loggedIn": false}, AuthExit: 1})
	if _, err := Verify(context.Background(), c, mustVersion(t, "2.1.327"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyFailures(t *testing.T) {
	want := mustVersion(t, "2.1.327")
	cases := map[string]fakeControl{
		"another version":       {Version: "2.1.328", Auth: loggedIn},
		"no version":            {VersionOutput: "\n", Auth: loggedIn},
		"no auth method":        {Version: "2.1.327", Auth: map[string]any{"loggedIn": true}},
		"auth status not JSON":  {Version: "2.1.327", AuthRaw: "logged in"},
		"no permission modes":   {Version: "2.1.327", Auth: loggedIn, HelpText: "  --name <n>\n  --remote-control-session-name-prefix <p>\n  --settings <f>\n  --debug-file <p>\n  --permission-mode <mode>  Mode\n  --capacity <n>\n  --spawn <m>\n"},
		"auth status exits two": {Version: "2.1.327", Auth: loggedIn, AuthExit: 2},
	}
	for _, o := range ServiceOptions {
		cases["help without "+o] = fakeControl{Version: "2.1.327", Auth: loggedIn, HelpOmit: []string{o + " "}}
	}
	for name, ctl := range cases {
		c := newTestCLI(t, ctl)
		if _, err := Verify(context.Background(), c, want, nil); !errors.Is(err, ErrUnverified) {
			t.Errorf("%s: err = %v, want ErrUnverified", name, err)
		}
	}
}

func TestVerifyRefusesAVersionBelowTheMinimum(t *testing.T) {
	for _, v := range []string{"2.1.320", "2.0.999", "1.9.400"} {
		c := newTestCLI(t, fakeControl{Version: v, Auth: loggedIn})
		_, err := Verify(context.Background(), c, mustVersion(t, v), nil)
		if !errors.Is(err, ErrBelowMinimum) || !errors.Is(err, ErrUnverified) {
			t.Errorf("%s: err = %v", v, err)
		}
	}
}

func TestVerifyWithoutAnAnswerIsNoVerdict(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Version: "2.1.327", Auth: loggedIn, Hang: []string{"help"}, RecordDir: rec})
	errc := make(chan error, 1)
	go func() { _, err := Verify(context.Background(), c, mustVersion(t, "2.1.327"), nil); errc <- err }()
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
	c := newTestCLI(t, fakeControl{Version: "2.1.327", Auth: loggedIn})
	ctx, cancel := context.WithCancel(context.Background())
	_, err := Verify(ctx, cancelled{c, cancel}, mustVersion(t, "2.1.327"), nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnverified) {
		t.Fatalf("err = %v, want the cancel alone", err)
	}
}
