package setup

import (
	"context"
	"errors"
	"fmt"
	"nestbox/internal/ccsettings"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// HandPlugin is nestbox plugin full or off: after the user confirms, it runs
// Claude Code's own commands, which add nestbox's local marketplace and
// install the plugin from it for the user (full), or remove the marketplace
// and with it the plugin (off). Claude Code writes its user settings itself;
// nestbox keeps no value of its own. It runs only in a real terminal, on a
// host install has set up.
func HandPlugin(ctx context.Context, cfg Config, on bool) error {
	cfg.defaults()
	lay := cfg.Layout
	now, err := ccsettings.ReadHandPlugin(lay.UserSettings())
	if err != nil {
		return err
	}
	switch {
	case on && now.On:
		fmt.Fprintln(cfg.Out, "Sessions you open yourself already load nestbox's plugin.")
		return nil
	case !on && !now.Registered && !now.On:
		fmt.Fprintln(cfg.Out, "Sessions you open yourself do not load nestbox's plugin; nothing to change.")
		return nil
	}
	word := map[bool]string{true: "full", false: "off"}[on]
	if !cfg.Terminal {
		return noTerminal("nestbox plugin " + word + " runs in a terminal: it asks you to confirm")
	}
	if _, err := os.Stat(lay.Data); err != nil {
		return fmt.Errorf("nestbox is not installed on this host: run nestbox install first")
	}
	db, err := store.Open(lay, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log})
	if older := (*store.OlderError)(nil); errors.As(err, &older) {
		return older // its text says what to do
	}
	if err != nil {
		return fmt.Errorf("opening the records failed: %w", err)
	}
	defer db.Close()
	if err := db.Migrate(Module()); err != nil {
		return fmt.Errorf("preparing the records failed: %w", err)
	}
	st := &state{cfg: cfg, rec: records{db: db, clk: cfg.Clock}, lines: newLineReader(cfg.In), out: cfg.Out, warn: cfg.Err}
	if on {
		fmt.Fprintln(st.out, "Sessions you open yourself, with claude, will load nestbox's plugin: its tools and hooks. Outside "+
			"the folders nestbox lists they can read and query only.")
	} else {
		fmt.Fprintln(st.out, "Sessions you open yourself will no longer load nestbox's plugin.")
	}
	runs := handPluginCommands(lay.PluginMarket(), on, now)
	fmt.Fprintln(st.out, "nestbox runs Claude Code's own commands, which write your Claude Code user settings:")
	for _, c := range runs {
		line := "  claude plugin"
		for _, word := range c {
			line += " " + textfmt.ShellPath(word)
		}
		fmt.Fprintln(st.out, line)
	}
	fmt.Fprint(st.out, "Continue? [y/N] ")
	line, err := st.lines.line(ctx)
	st.endLine()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if answer := strings.ToLower(strings.TrimSpace(line)); err != nil || (answer != "y" && answer != "yes") {
		fmt.Fprintln(st.out, "Not changed.")
		return nil
	}
	if on && cfg.WriteMarket != nil {
		if err := cfg.WriteMarket(lay, versionInUse(cfg)); err != nil {
			return fmt.Errorf("the local marketplace could not be written: %w", err)
		}
	}
	if err := st.runHandPlugin(ctx, runs); err != nil {
		return err
	}
	if on {
		fmt.Fprintln(st.out, "Sessions you open yourself load nestbox's plugin from their next start.")
	} else {
		fmt.Fprintln(st.out, "Sessions you open yourself no longer load nestbox's plugin, from their next start.")
	}
	return nil
}

// handPluginCommands are the arguments of the `claude plugin` commands that
// turn the plugin on or off for sessions opened by hand, from the state now: a
// marketplace Claude Code knows already is not added again, and a plugin
// installed and turned off is turned on.
func handPluginCommands(market string, on bool, now ccsettings.HandPlugin) [][]string {
	if !on {
		return [][]string{{"marketplace", "remove", ccsettings.HandMarket}}
	}
	var runs [][]string
	if !now.Registered {
		runs = append(runs, []string{"marketplace", "add", market})
	}
	if now.Disabled {
		return append(runs, []string{"enable", ccsettings.HandPluginID})
	}
	return append(runs, []string{"install", ccsettings.HandPluginID})
}

// runHandPlugin runs the commands with the Claude Code install verified.
func (st *state) runHandPlugin(ctx context.Context, runs [][]string) error {
	if ok, err := claudeInPlace(ctx, st); err != nil || !ok {
		if err == nil {
			err = errors.New("nestbox has no Claude Code of its own yet; run nestbox install")
		}
		return err
	}
	c, err := st.cfg.Claude(st.claudeExe, st.cfg.claudeEnv())
	if err != nil {
		return err
	}
	for _, args := range runs {
		if err := c.Plugin(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// versionInUse is the version bin/nestbox points at, else this program's.
func versionInUse(cfg Config) string {
	if to, err := os.Readlink(cfg.Layout.Bin()); err == nil {
		return filepath.Base(filepath.Dir(to))
	}
	return cfg.Version
}
