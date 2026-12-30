package setup

import (
	"context"

	"nestbox/internal/claudecli"
	"nestbox/internal/setup/answers"
)

// advance is the values install writes in advance on this host.
func (st *state) advance() answers.Answers {
	a := answers.Answers{Layout: st.Cfg.Layout, Records: st.rec, Clock: st.Cfg.Clock, Log: st.Cfg.Log}
	if exe := st.claudeExe; exe != "" {
		a.Claude = func() (claudecli.Claude, error) {
			return st.Cfg.Claude(exe, append(st.Cfg.ClaudeEnv(), "DISABLE_TELEMETRY=1"))
		}
	}
	return a
}

func runAnswers(ctx context.Context, st *state) error { return st.advance().Write(ctx) }
