package setup

import (
	"context"

	"nestbox/internal/setup/shortcut"
)

// runShortcut links the command and keeps what is to say about it.
func runShortcut(ctx context.Context, st *state) error {
	say := shortcut.Question{Layout: st.Cfg.Layout, Environ: st.Cfg.Environ, GOOS: st.Cfg.GOOS, Clock: st.Cfg.Clock, Log: st.Cfg.Log,
		Warn: st.Warn, Tilde: st.Tilde, TerminalLookPath: st.Cfg.TerminalLookPath}.Link(ctx)
	if say.RunAs != "" {
		st.hint, st.runAs = say.Hint, say.RunAs
	}
	return nil
}
