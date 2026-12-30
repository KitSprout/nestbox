package setup

import (
	"context"

	"nestbox/internal/claudecli"
	"nestbox/internal/setup/answers"
)

// advance is the values install writes in advance on this host.
func (st *state) advance() answers.Answers {
	a := answers.Answers{Layout: st.cfg.Layout, Records: st.rec, Clock: st.cfg.Clock, Log: st.cfg.Log}
	if exe := st.claudeExe; exe != "" {
		a.Claude = func() (claudecli.Claude, error) {
			return st.cfg.Claude(exe, append(st.cfg.claudeEnv(), "DISABLE_TELEMETRY=1"))
		}
	}
	return a
}

func runAnswers(ctx context.Context, st *state) error { return st.advance().Write(ctx) }
