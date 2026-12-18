package claudecli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"nestbox/internal/logx"
)

const fakeURL = "https://claude.ai/oauth/authorize?code=true&client_id=fake&state=fake"

// giveCode runs Code on another goroutine and moves the fake clock past the
// pause between the code and its Enter.
func giveCode(t *testing.T, c testCLI, s LoginSession, code string) (LoginResult, error) {
	t.Helper()
	type out struct {
		res LoginResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := s.Code(context.Background(), logx.Secret(code))
		done <- out{res, err}
	}()
	c.clk.BlockUntil(2) // the end wait and the pause before the Enter
	c.clk.Advance(enterDelay)
	o := <-done
	return o.res, o.err
}

func TestRenewalReturnsTheURLAndTakesTheCode(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	s, url, err := c.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if url != fakeURL {
		t.Errorf("url %q", url)
	}
	res, err := giveCode(t, c, s, "good")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("result %+v, %v", res, err)
	}
	if len(c.logs.Find("claudecli", "login.code", "", "")) != 1 {
		t.Errorf("no log line for the renewal's end")
	}
}

func TestRenewalWithAWrongCodeFailsAndCountsOnlyLines(t *testing.T) {
	c := newTestCLI(t, fakeControl{Login: fakeLogin{FailLines: 3}})
	s, _, err := c.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := giveCode(t, c, s, "secret-wrong-code")
	if !errors.Is(err, ErrLoginFailed) || res.ExitCode != 1 {
		t.Fatalf("result %+v, %v", res, err)
	}
	if res.Lines < 4 {
		t.Errorf("lines %d, want at least the three details and the failure", res.Lines)
	}
	if strings.Contains(err.Error(), "secret-wrong-code") || strings.Contains(err.Error(), "detail") {
		t.Errorf("the error carries what was typed or printed: %v", err)
	}
	for _, r := range c.logs.Records() {
		if strings.Contains(fmt.Sprintf("%+v", r), "secret-wrong-code") {
			t.Errorf("a log record carries the code: %+v", r)
		}
	}
	if _, err := s.Code(context.Background(), "again"); err == nil {
		t.Error("a second code was taken")
	}
}

func TestRenewalThatEndsWithoutAURL(t *testing.T) {
	c := newTestCLI(t, fakeControl{Login: fakeLogin{ExitBeforeURL: true}})
	_, _, err := c.StartLogin(context.Background())
	if !errors.Is(err, ErrNoURL) || !strings.Contains(err.Error(), "cannot reach the login service") {
		t.Fatalf("err = %v", err)
	}
}

func TestRenewalWaitingForAURLEndsWithTheCaller(t *testing.T) {
	c := newTestCLI(t, fakeControl{Login: fakeLogin{NoURL: true}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := c.StartLogin(ctx); !errors.Is(err, ErrNoURL) {
		t.Fatalf("err = %v", err)
	}
}

func TestRenewalThatDoesNotEndAfterTheCode(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Login: fakeLogin{HangAfterCode: true}, RecordDir: rec})
	s, _, err := c.StartLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	type out struct {
		res LoginResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := s.Code(context.Background(), "good")
		done <- out{res, err}
	}()
	c.clk.BlockUntil(2)
	c.clk.Advance(enterDelay)
	c.clk.BlockUntil(1)
	c.clk.Advance(loginEndWait)
	o := <-done
	if !errors.Is(o.err, ErrNoEnd) || o.res.ExitCode != -1 {
		t.Fatalf("result %+v, %v", o.res, o.err)
	}
	waitGone(t, records(t, rec)[0].PID)
}

func TestFindURL(t *testing.T) {
	cases := map[string]string{
		"Visit https://claude.ai/oauth/authorize?x=1 to sign in\n":    "https://claude.ai/oauth/authorize?x=1",
		"\x1b[1mhttps://example.com/authorize?a=b\x1b[0m.\n":          "https://example.com/authorize?a=b",
		"see https://claude.ai/help then https://claude.ai/oauth/x\n": "https://claude.ai/oauth/x",
		"https://claude.ai/oauth/authorize?still-coming":              "",
		"https://claude.ai/docs\n":                                    "",
	}
	for in, want := range cases {
		if got := findURL([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
