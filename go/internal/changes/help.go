package changes

import (
	"context"
	"os"
	"strings"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/ipc"
)

// helpTimeout bounds one read of a Claude Code version's remote-control help.
const helpTimeout = 30 * time.Second

// WithHelp replaces how a Claude Code version's remote-control help is read,
// for tests.
func WithHelp(f func(ctx context.Context, version string) (claudetext.Help, error)) Option {
	return func(m *Module) { m.readHelp = f }
}

// defaultHelp runs the version's executable with the warden's environment.
func (m *Module) defaultHelp(c core.Core) func(context.Context, string) (claudetext.Help, error) {
	exe := func(v string) string { return c.Layout().ClaudeExe(v) }
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") {
			env = append(env, e)
		}
	}
	if l := c.Layout(); l.ConfigDirFromEnv {
		env = append(env, "CLAUDE_CONFIG_DIR="+l.ConfigDir)
	}
	clk, log := c.Clock(), c.Log()
	return func(ctx context.Context, v string) (claudetext.Help, error) {
		cli, err := claudecli.New(exe(v), env, clk, log)
		if err != nil {
			return claudetext.Help{}, err
		}
		return claudecheck.Help(ctx, cli)
	}
}

// wantHelp reads, in a worker, the help of a version not read yet; the
// start-option check uses it once it is there, and checks without it until
// then. The help is derived from the executable, so nothing is stored.
func (m *Module) wantHelp(version string) {
	if version == "" || m.helps[version] != nil || m.reading[version] {
		return
	}
	m.reading[version] = true
	read := m.readHelp
	core.Go(m.c, "claude_help", helpTimeout, version, func(ctx context.Context, v string) (claudetext.Help, error) {
		return read(ctx, v)
	}, func(h claudetext.Help, err error) {
		delete(m.reading, version)
		if err != nil {
			m.c.Log().Warn("changes", "help_unreadable", "a Claude Code version's help could not be read",
				"version", version, "err", err)
			return
		}
		m.helps[version] = &h
	})
}

// helpFor is the help of the version a folder's service uses; nil when it is
// not read yet.
func (m *Module) helpFor(folder string) *claudetext.Help {
	v := m.c.Facts().ClaudeVersion(ipc.Folder(folder))
	m.wantHelp(v)
	return m.helps[v]
}
