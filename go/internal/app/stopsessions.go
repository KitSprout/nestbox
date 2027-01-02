package app

import (
	"context"
	"os"

	"nestbox/internal/clock"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/launch/background"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// openSessions counts, for the statement of an uninstall, the sessions that nestbox opened.
func openSessions(clk clock.Clock) func(context.Context, *store.DB) (int, error) {
	return func(ctx context.Context, db *store.DB) (int, error) {
		return background.Running(ctx, db, proc.System(), clk.Now())
	}
}

// extensionServices counts, for the same statement, the services of extensions that are on.
func extensionServices(ctx context.Context, db *store.DB) (n int, err error) {
	err = db.Tx(ctx, func(tx *store.Tx) error {
		n, err = tables.ServicesOn(tx)
		return err
	})
	return n, err
}

// stopSessions ends, for an uninstall, the sessions that nestbox opened.
func stopSessions(lay layout.Layout, clk clock.Clock) func(context.Context, *store.DB, string, []string) error {
	return func(ctx context.Context, db *store.DB, newest string, env []string) error {
		return background.StopAll(ctx, background.All{DB: db, Output: lay.SessionOutput, Settings: lay.SessionSettings, Files: lay.SessionsOpening(), Exe: func(version string) string {
			if exe := lay.ClaudeExe(version); version != "" {
				if _, err := os.Stat(exe); err == nil {
					return exe
				}
			}
			return ""
		}, Newest: newest, Env: env, ConfigDir: lay.ConfigDir, Proc: proc.System(), UID: os.Getuid(), Clock: clk})
	}
}
