package claudecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/logx"
)

// The reasons a usage read gives no figures that come from the read itself.
// The reasons that stop a read before it starts (no usable Claude Code, an
// invalid login, a renewal under way) are the caller's.
const (
	ReasonNotAvailable = claudetext.UsageNotAvailable
	ReasonRateLimited  = claudetext.UsageRateLimited
	ReasonTimeout      = "timeout"      // no answer in time: the process group was ended
	ReasonStartFailed  = "start_failed" // Claude Code did not start, or ended with nothing printed
	ReasonUnreadable   = claudetext.UsageUnreadable
	ReasonSpentUsage   = claudetext.UsageSpent
)

// UsageReadTimeout is the limit of one usage read.
//
//nestbox:fixed usage_read_timeout
const UsageReadTimeout = 20 * time.Second

// UsageFlags are the options a usage read starts Claude Code with: print mode
// with stream-json in and out, no session kept, no MCP server, only the
// project's settings, the cheapest model should it ever become a model turn,
// one turn, no tool.
var UsageFlags = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--no-session-persistence", "--strict-mcp-config", "--setting-sources", "project", "--model", "haiku",
	"--max-turns", "1", "--disallowedTools", "*"}

// UsageResult is one usage read. A read that worked has OK and its quotas
// (maybe none: the backend listed none); the others have a Reason.
type UsageResult struct {
	OK     bool
	Reason string
	ReadAt time.Time  // when the read ended
	Source string     // the Claude Code version that answered, as it said
	Cached *time.Time // when the answer says its figures were fetched; nil when it does not say
	Quotas []claudetext.Quota
	Plan   string          // the account's plan, as Claude Code names it; "" when it did not say
	Answer json.RawMessage // of a read that worked, the whole usage answer as it came
	Has    claudetext.Has  // whether the answer was in the form known (claudetext.UsageAnswer.Has)
}

// Usage reads the account's usage with one fresh start of Claude Code in dir
// (run/usage/ of the data location), which is emptied first: anything left
// there, a settings file whose hooks the read would run included, is removed.
// It asks for the data behind /usage and reads the answer, within
// UsageReadTimeout.
// The environment is the CLI's without the plugin variable, with Claude
// Code's own updates off. The process group is ended after the read, so
// nothing it started stays.
func (c *CLI) Usage(ctx context.Context, dir string) UsageResult {
	res := c.usage(ctx, dir)
	res.ReadAt = c.clk.Now()
	return res
}

func (c *CLI) usage(ctx context.Context, dir string) UsageResult {
	if err := c.emptyDir(dir); err != nil {
		c.log.WarnErr("claude.usage", logx.Code(err, ReasonStartFailed), "usage read not started")
		return UsageResult{Reason: ReasonStartFailed}
	}
	run, err := c.run(ctx, runSpec{args: UsageFlags, dir: dir, env: usageEnv(c.env), stdin: []byte(claudetext.UsageRequests), timeout: UsageReadTimeout})
	switch {
	case errors.Is(err, ErrNoAnswer):
		return UsageResult{Reason: ReasonTimeout}
	case err != nil:
		c.log.WarnErr("claude.usage", logx.Code(err, ReasonStartFailed), "usage read did not run")
		return UsageResult{Reason: ReasonStartFailed}
	}
	if len(bytes.TrimSpace(run.stdout)) == 0 && run.code != 0 {
		c.log.Warn("claude.usage", ReasonStartFailed, "Claude Code ended before it printed anything", "exit", run.code)
		return UsageResult{Reason: ReasonStartFailed}
	}
	a, perr := claudetext.ParseUsage(run.stdout)
	if perr != nil {
		c.log.WarnErr("claude.usage", logx.Code(perr, ReasonUnreadable), "the usage answer cannot be read", "exit", run.code)
	}
	return UsageResult{OK: a.OK, Reason: a.Reason, Source: a.Source, Cached: a.Cached, Quotas: a.Quotas, Plan: a.Plan, Answer: a.Answer, Has: a.Has}
}

// emptyDir makes dir an empty folder: its entries are removed, and a dir
// that is not a folder (a link planted there) is removed and made anew.
func (c *CLI) emptyDir(dir string) error {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return os.MkdirAll(dir, 0o700)
	case err != nil:
		return err
	case !fi.IsDir():
		if err := os.Remove(dir); err != nil {
			return err
		}
		c.log.Info("claude.usage", "the usage folder was not a folder; replaced it")
		return os.MkdirAll(dir, 0o700)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if len(ents) > 0 {
		c.log.Info("claude.usage", "emptied the usage folder before the read", "entries", len(ents))
	}
	return nil
}

// usageEnv is a read's environment: env without CLAUDE_CODE_PLUGIN_DIRS (a
// read loads none of nestbox's plugin or hooks), with Claude Code's own
// updates off as on a service.
func usageEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CLAUDE_CODE_PLUGIN_DIRS" && k != "DISABLE_AUTOUPDATER" && k != "DISABLE_UPDATES" {
			out = append(out, kv)
		}
	}
	return append(out, "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1")
}
