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
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/cli"
	"nestbox/internal/cli/console"
	"nestbox/internal/clock"
	"nestbox/internal/folders"
	"nestbox/internal/launch"
	"nestbox/internal/plugin"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/setup"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/socket"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

// Install is the role "nestbox install": it runs the install steps of this
// host and returns 0 when nestbox is in place and its warden answers, 1 when a
// step failed or the run was interrupted, 2 for a usage error, 3 when a first
// install has no login and no terminal to log in at, 4 when the version is in
// place and the warden does not answer. The command line is read like
// every command's; only the steps print their own progress lines.
func Install(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runCLIWith(stdin, append([]string{"install"}, args...), stdout, stderr)
}

// Uninstall is the role "nestbox uninstall [--purge]": it removes the whole
// host after a typed confirmation and returns 0 when it is done or the
// user cancelled, 1 when a part failed, 2 for a usage error, 4 when a switch to
// another version was not settled and nothing was removed.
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
		cfg, err := installConfig(stdin, out, errOut, opts)
		if err != nil {
			return api.ExitError, "", err
		}
		cfg.Terminal = realTerminal(stdin, stdout)
		ctx, stop := stepSignals(name, &cfg)
		defer stop()
		code, err := runSetupStep(ctx, cfg, name, opts)
		if held != nil {
			if opts.Install != nil && opts.Install.Outcome == outcome.NeedsConfirmation && held.held {
				fmt.Fprintln(errOut, held.last) // of the list, and no result
			}
			return code, held.last, err
		}
		return code, "", err
	}
}

// stepSignals gives the context of a run of name, which the signals end. What
// Ctrl+C ends of an install is install's to say: that goes to it by cfg.
func stepSignals(name string, cfg *config.Config) (ctx context.Context, stop func()) {
	end := endSignals()
	if name != "install" || signal.Ignored(syscall.SIGINT) {
		return signal.NotifyContext(context.Background(), end...)
	}
	end = slices.DeleteFunc(end, func(s os.Signal) bool { return s == syscall.SIGINT })
	keys := make(chan os.Signal, 1)
	signal.Notify(keys, syscall.SIGINT)
	cfg.CtrlC = keys
	ctx, cancel := signal.NotifyContext(context.Background(), end...)
	return ctx, func() { cancel(); signal.Stop(keys) }
}

// endSignals are the signals on which a run ends in good order: an install that
// changes the version puts everything back first. One that was ignored when the
// run began stays so: a run that is to outlive its terminal, or that a script put
// into the background.
func endSignals() []os.Signal {
	end := []os.Signal{syscall.SIGTERM}
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGHUP} {
		if !signal.Ignored(sig) {
			end = append(end, sig)
		}
	}
	return end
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
func runSetupStep(ctx context.Context, cfg config.Config, name string, opts cli.SetupOptions) (int, error) {
	switch name {
	case "install":
		report, err := setup.Run(ctx, cfg)
		if own := (*outcome.Own)(nil); errors.As(err, &own) {
			return api.ExitError, goOnWith(own, opts)
		}
		if errors.Is(err, outcome.ErrNoNewerData) {
			return api.ExitOK, nil
		}
		if opts.Install != nil {
			*opts.Install = installForm(report)
		}
		return report.Exit, err
	case "autostart on", "autostart off":
		err := setup.Autostart(ctx, cfg, name == "autostart on")
		return setupExit(err), err
	}
	err := setup.Uninstall(ctx, cfg, config.UninstallOptions{Purge: opts.Purge})
	return setupExit(err), err
}

// setupExit is the exit code of a step that ended with err.
func setupExit(err error) int {
	switch {
	case err == nil:
		return api.ExitOK
	case errors.Is(err, setup.ErrNoTerminal):
		return api.ExitNotAllowed
	case errors.Is(err, hostswitch.ErrNotSettled):
		return api.ExitWardenDown
	}
	return api.ExitError
}

// installForm is the JSON answer of an install.
func installForm(r outcome.Report) cli.InstallForm {
	text := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	f := cli.InstallForm{Outcome: r.Outcome, Message: r.Message, Version: r.Version, From: text(r.From), Stage: text(r.Stage),
		Code: text(r.Code), Detail: text(r.Detail), Log: text(r.Log), Entry: text(r.Entry),
		Extensions: []console.InstallExtension{}, NotOnline: []console.InstallNotOnline{}}
	if !r.CopyAt.IsZero() {
		f.CopyAt = text(r.CopyAt.UTC().Format(time.RFC3339))
	}
	for _, e := range r.Extensions {
		f.Extensions = append(f.Extensions, console.InstallExtension{Name: e.Name, Version: e.Version, Reason: strings.Join(e.Problems, "; ")})
	}
	for _, n := range r.NotOnline {
		f.NotOnline = append(f.NotOnline, console.InstallNotOnline(n))
	}
	return f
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
func installConfig(stdin io.Reader, stdout, stderr io.Writer, opts cli.SetupOptions) (config.Config, error) {
	env, err := sysservice.Environment()
	if err != nil {
		return config.Config{}, err
	}
	lay, err := hostLayout()
	if err != nil {
		return config.Config{}, fmt.Errorf("the data location cannot be worked out: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return config.Config{}, err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	clk := clock.Real()
	svc, err := sysservice.Here(lay, env)
	if err != nil {
		return config.Config{}, err
	}
	dist, err := installClaudeSite(os.Getenv, isTestBuild(), lay, clk)
	if err != nil {
		return config.Config{}, err
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	after := takeAfter()
	set := installSettings(lay)
	addWait := folders.AddWait(set)
	hostname, _ := os.Hostname()
	return config.Config{
		HostName: hostName(hostname), Terminal: realTerminal(stdin, stdout), Warden: socket.New(lay, clk), AddWait: addWait,
		Layout: lay, In: stdin, Out: stdout, Err: stderr, Self: self, Version: version, Reader: readerVersion,
		Environ: os.Environ(), User: name, Clock: clk, Platform: svc, Dist: dist, WritePlugin: plugin.Write, WriteMarket: plugin.WriteMarket,
		Claude: func(exe string, env []string) (claudecli.Claude, error) { return claudecli.New(exe, env, clk, nil) },
		Needs:  launch.Needs(set),
		Entry:  opts.Entry, Listed: folders.ListedPaths(set), EntryText: folders.EntryText(), OwnText: folders.IsEntryText,
		TerminalLookPath: proc.TerminalLookPath, Forms: installForms(lay), SetSize: installSetSize(lay),
		After: after, Target: opts.Version, Update: opts.Update, Releases: func() (*releases.Source, error) { return installSite(os.Getenv, isTestBuild(), clk) },
		FormsFor: installFormsFor(lay), CheckExtensions: checkExtensions(lay, clk),
		Back: installBack(lay), Declares: func() releases.Info { return releases.Declared(version, claudecli.MinVersion.String()) },
		KeeperProcs:  func() stopping.KeeperProcs { return keeperProcs(lay) },
		StopSessions: stopSessions(lay, clk),
		OpenSessions: openSessions(clk), ExtensionServices: extensionServices,
	}, nil
}
