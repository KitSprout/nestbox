package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudedist"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/folders"
	"nestbox/internal/plugin"
	"nestbox/internal/proc"
	"nestbox/internal/setup"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// Install is the role "nestbox install": it runs the install steps of this
// host and returns 0 when they are finished, 1 when one failed or the
// run was interrupted, 2 for a usage error. The command line is read like
// every command's; only the steps print their own progress lines.
func Install(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runCLIWith(stdin, append([]string{"install"}, args...), stdout, stderr)
}

// Uninstall is the role "nestbox uninstall [--purge]": it removes the whole
// host after a typed confirmation and returns 0 when it is done or the
// user cancelled, 1 when a part failed, 2 for a usage error.
func Uninstall(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runCLIWith(stdin, append([]string{"uninstall"}, args...), stdout, stderr)
}

// setupFor is the function the command line calls to run the install steps
// or the removal. With --json the steps' own lines go to standard error and
// their last line, the result, is given back for the JSON object.
func setupFor(stdin io.Reader, stdout, stderr io.Writer) func(string, cli.SetupOptions) (int, string, error) {
	return func(name string, opts cli.SetupOptions) (int, string, error) {
		errOut := setupStream(stderr, streamOf(stderr))
		out := setupStream(stdout, streamOf(stdout))
		var held *lastLine
		if opts.JSON {
			// The result line is held back whole, so it is not laid out.
			held = &lastLine{w: errOut}
			out = held
		}
		config := func() (setup.Config, error) {
			cfg, err := installConfig(stdin, out, errOut, opts)
			cfg.Terminal = realTerminal(stdin, stdout)
			return cfg, err
		}
		cfg, err := config()
		if err != nil {
			return api.ExitError, "", err
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if name == "install" {
			settled, runs, err := setup.SettleForInstall(ctx, cfg)
			switch {
			case err != nil:
				return setupExit(err), "", err
			case runs != "":
				result := "nestbox " + runs + " runs now."
				if held == nil {
					fmt.Fprintln(out, result)
				}
				return api.ExitOK, result, nil
			case settled: // what the configuration read was the other version's
				if cfg, err = config(); err != nil {
					return api.ExitError, "", err
				}
			}
		}
		code, err := runSetupStep(ctx, cfg, name, opts)
		if held != nil {
			return code, held.last, err
		}
		return code, "", err
	}
}

// setupStream is where the steps' lines go on a stream: on a styled terminal
// each whole line is laid out (wrapped at the window) as every command's text
// is; elsewhere it goes through as it is.
func setupStream(w io.Writer, str textfmt.Stream) io.Writer {
	if str.Mode != textfmt.Styled {
		return w
	}
	return textfmt.New(w, str.Mode, str.Width).LineWriter()
}

// runSetupStep runs install, autostart or uninstall.
func runSetupStep(ctx context.Context, cfg setup.Config, name string, opts cli.SetupOptions) (int, error) {
	switch name {
	case "install":
		if err := setup.Run(ctx, cfg); err != nil {
			return api.ExitError, err
		}
		return 0, nil
	case "autostart on", "autostart off":
		if err := setup.Autostart(ctx, cfg, name == "autostart on"); err != nil {
			return setupExit(err), err
		}
		return 0, nil
	}
	if err := setup.Uninstall(ctx, cfg, setup.UninstallOptions{Purge: opts.Purge}); err != nil {
		return setupExit(err), err
	}
	return 0, nil
}

// setupExit is the exit code of a step's error.
func setupExit(err error) int {
	switch {
	case errors.Is(err, setup.ErrNoTerminal):
		return api.ExitNotAllowed
	case errors.Is(err, setup.ErrNotSettled):
		return api.ExitWardenDown
	}
	return api.ExitError
}

// lastLine passes what is written on to w, but for the last whole line,
// which it holds back: the result line of a --json run, which goes into the
// JSON object instead. Text without a line end yet (a question) is passed on
// at once.
type lastLine struct {
	w    io.Writer
	last string
	held bool
}

// LineEnded passes the end of a question's line on to a stream that lays
// out lines.
func (l *lastLine) LineEnded() {
	if e, ok := l.w.(interface{ LineEnded() }); ok {
		e.LineEnded()
	}
}

func (l *lastLine) Write(p []byte) (int, error) {
	s := string(p)
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		if l.held {
			if _, err := io.WriteString(l.w, l.last+"\n"); err != nil {
				return 0, err
			}
		}
		l.last, l.held, s = s[:i], true, s[i+1:]
	}
	if s != "" {
		if l.held {
			if _, err := io.WriteString(l.w, l.last+"\n"); err != nil {
				return 0, err
			}
			l.last, l.held = "", false
		}
		if _, err := io.WriteString(l.w, s); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// installConfig is what the install steps need on this host: its layout
// (CLAUDE_CONFIG_DIR given now is kept in it), the system service manager, Claude
// Code's release site, the running executable, the place given for the
// entry with the listed folders it is checked against, and the entry's own
// text.
func installConfig(stdin io.Reader, stdout, stderr io.Writer, opts cli.SetupOptions) (setup.Config, error) {
	env, err := sysservice.Environment()
	if err != nil {
		return setup.Config{}, err
	}
	lay, err := hostLayout()
	if err != nil {
		return setup.Config{}, fmt.Errorf("the data location cannot be worked out: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return setup.Config{}, err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	clk := clock.Real()
	svc, err := sysservice.Here(lay, env)
	if err != nil {
		return setup.Config{}, err
	}
	dist, err := claudedist.Official(lay, clk, nil)
	if err != nil {
		return setup.Config{}, err
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	set := settingsOrDefaults(lay, nil)
	addWait := folders.AddWait(set)
	hostname, _ := os.Hostname()
	return setup.Config{
		HostName: hostName(hostname), Terminal: realTerminal(stdin, stdout), Warden: setup.SocketWarden(lay, clk), AddWait: addWait,
		Layout: lay, In: stdin, Out: stdout, Err: stderr, Self: self, Version: version, Reader: readerVersion,
		Environ: os.Environ(), User: name, Clock: clk, Platform: svc, Dist: dist, WritePlugin: plugin.Write,
		Claude: func(exe string, env []string) (claudecli.Claude, error) { return claudecli.New(exe, env, clk, nil) },
		Entry:  opts.Entry, Listed: folders.ListedPaths(set), EntryText: folders.EntryText(),
		TerminalLookPath: proc.TerminalLookPath,
	}, nil
}
