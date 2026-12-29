package setup

import (
	"context"

	"nestbox/internal/setup/shortcut"
)

// runShortcut links the command and keeps what is to say about it.
func runShortcut(ctx context.Context, st *state) error {
	say := shortcut.Question{Layout: st.cfg.Layout, Environ: st.cfg.Environ, GOOS: st.cfg.GOOS, Clock: st.cfg.Clock, Log: st.cfg.Log,
		Warn: st.warn, Tilde: st.tilde, TerminalLookPath: st.cfg.TerminalLookPath}.Link(ctx)
	if say.RunAs != "" {
		st.hint, st.runAs = say.Hint, say.RunAs
	}
	return nil
}
