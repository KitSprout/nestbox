package claudecli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/claudetext"
)

func TestUsageReadStartsAFreshClaudeCodeWithTheUsageFlags(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Version: "2.1.350", RecordDir: rec})
	c.env = append(c.env, "CLAUDE_CODE_PLUGIN_DIRS=/plugin", "DISABLE_UPDATES=0", "CLAUDE_CONFIG_DIR=/config")
	dir := filepath.Join(t.TempDir(), "run", "usage")
	res := c.Usage(context.Background(), dir)
	if !res.OK || res.Source != "2.1.350" || len(res.Quotas) != 1 || res.Quotas[0].Kind != "weekly_all" || !res.ReadAt.Equal(testStart) {
		t.Fatalf("result %+v", res)
	}
	if res.Plan != "Claude Max" || !strings.Contains(string(res.Answer), `"rate_limits_available":true`) {
		t.Errorf("the plan %q, the answer %s", res.Plan, res.Answer)
	}
	r := records(t, rec)[0]
	if !reflect.DeepEqual(r.Args, UsageFlags) {
		t.Errorf("arguments %q", r.Args)
	}
	if r.Input != strings.TrimSpace(claudetext.UsageRequests) {
		t.Errorf("input %q", r.Input)
	}
	if !strings.Contains(r.Input, `"subtype":"get_usage","skip_behaviors":true`) || strings.Contains(r.Input, `"type":"user"`) {
		t.Errorf("the read asks for the scan of the transcripts, or sends a message: %q", r.Input)
	}
	got, _ := filepath.EvalSymlinks(r.Cwd)
	want, _ := filepath.EvalSymlinks(dir)
	if got != want {
		t.Errorf("working folder %s, want %s", got, want)
	}
	env := strings.Join(r.Env, "\n")
	for _, w := range []string{"DISABLE_UPDATES=1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CONFIG_DIR=/config"} {
		if !strings.Contains(env, w) {
			t.Errorf("environment lacks %s: %q", w, r.Env)
		}
	}
	for _, w := range []string{"CLAUDE_CODE_PLUGIN_DIRS", "DISABLE_UPDATES=0"} {
		if strings.Contains(env, w) {
			t.Errorf("environment holds %s", w)
		}
	}
}

func TestUsageReadEmptiesItsFolderFirst(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{RecordDir: rec})
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := c.Usage(context.Background(), dir); !res.OK {
		t.Fatalf("result %+v", res)
	}
	if e := records(t, rec)[0].Entries; len(e) != 0 {
		t.Errorf("the read started among %q", e)
	}
}

func TestUsageReadReplacesALinkAtItsFolder(t *testing.T) {
	c := newTestCLI(t, fakeControl{})
	elsewhere := t.TempDir()
	keep := filepath.Join(elsewhere, "keep")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "usage")
	if err := os.Symlink(elsewhere, dir); err != nil {
		t.Fatal(err)
	}
	if res := c.Usage(context.Background(), dir); !res.OK {
		t.Fatalf("result %+v", res)
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		t.Errorf("the usage folder is not a folder: %v %v", fi, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("the link's target lost its content: %v", err)
	}
}

func TestUsageReadOutcomes(t *testing.T) {
	abs := func(name string) string {
		p, _ := filepath.Abs(filepath.Join("..", "claudetext", "testdata", name))
		return p
	}
	empty := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		ctl    fakeControl
		reason string
	}{
		"nothing printed, exit one": {fakeControl{Usage: fakeUsage{Silent: true, ExitCode: 1}}, ReasonStartFailed},
		"unknown shape":             {fakeControl{Usage: fakeUsage{Stream: abs("unknown-shape.jsonl")}}, ReasonUnreadable},
		"ran a model":               {fakeControl{Usage: fakeUsage{Stream: abs("usage-spent.jsonl")}}, ReasonSpentUsage},
		"rate limited":              {fakeControl{Usage: fakeUsage{Stream: abs("usage-not-fetched.jsonl")}}, ReasonRateLimited},
		"empty, exit zero":          {fakeControl{Usage: fakeUsage{Stream: empty}}, ReasonUnreadable},
	}
	for name, cs := range cases {
		c := newTestCLI(t, cs.ctl)
		res := c.Usage(context.Background(), t.TempDir())
		if res.OK || res.Reason != cs.reason {
			t.Errorf("%s: %+v, want %s", name, res, cs.reason)
		}
	}
	c := newTestCLI(t, fakeControl{})
	c.exe = filepath.Join(t.TempDir(), "claude")
	if res := c.Usage(context.Background(), t.TempDir()); res.Reason != ReasonStartFailed || res.ReadAt.IsZero() {
		t.Errorf("missing executable: %+v", res)
	}
}

func TestUsageReadPastItsLimitEndsTheGroup(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Hang: []string{"usage"}, Child: []string{"usage"}, RecordDir: rec})
	done := make(chan UsageResult, 1)
	go func() { done <- c.Usage(context.Background(), t.TempDir()) }()
	waitForRecords(t, rec, 1)
	c.clk.BlockUntil(1)
	c.clk.Advance(UsageReadTimeout)
	res := <-done
	if res.Reason != ReasonTimeout {
		t.Fatalf("result %+v", res)
	}
	r := records(t, rec)[0]
	waitGone(t, r.PID)
	waitGone(t, r.Child)
}

func TestUsageReadLeavesNothingOfItsGroup(t *testing.T) {
	rec := t.TempDir()
	c := newTestCLI(t, fakeControl{Child: []string{"usage"}, RecordDir: rec})
	if res := c.Usage(context.Background(), t.TempDir()); !res.OK {
		t.Fatalf("result %+v", res)
	}
	waitGone(t, records(t, rec)[0].Child)
}
