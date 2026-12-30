// Package app wires nestbox together and chooses the role the executable runs
// in from its arguments.
package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/hook"
	"nestbox/internal/layout"
	"nestbox/internal/mcp"
	"nestbox/internal/proc"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// version is the release version, set at build time with
// -ldflags "-X nestbox/internal/app.version=X.Y.Z".
var version = "0.0.0-dev"

// readerVersion is the newest database form this program reads, and the form
// it writes.
const readerVersion = store.Form

// hookHardStop ends a hook process that is still running this long past its
// own deadline (stuck in a call that does not watch the deadline), still
// below Claude Code's limit.
const hookHardStop = 500 * time.Millisecond

// Main runs the executable with the arguments after its name and returns the
// process exit code: 0 done, 2 usage error. The hook role returns 2 only to wake a session. Any
// arguments that name no other role are a terminal command (nestbox <command>).
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "hook" {
		return Hook(args[1:], os.Stdin, stdout, stderr, hookEnv{})
	}
	if len(args) == 1 && args[0] == "mcp" {
		return MCP(os.Stdin, stdout, stderr, osEnv{}, os.Getenv)
	}
	if len(args) == 1 && args[0] == "keeper" {
		return Keeper(stderr, osEnv{})
	}
	if len(args) == 1 && args[0] == "warden" {
		return Warden(stderr, osEnv{})
	}
	if len(args) >= 1 && args[0] == "switch" {
		return Switch(args[1:], os.Stdin, stderr, hookEnv{})
	}
	if len(args) >= 1 && args[0] == "install" {
		return Install(args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "uninstall" {
		return Uninstall(args[1:], os.Stdin, stdout, stderr)
	}
	return runCLI(args, stdout, stderr)
}

// env is what the hook and tool roles reads of its process.
type env interface {
	Layout() (layout.Layout, error)
}

type osEnv struct{}

func (osEnv) Layout() (layout.Layout, error) { return hostLayout() }

// hookEnv is the hook role's: the platform's places alone. The hook runs at
// every turn and has no use for the entry, so it does not open the database
// to learn where the entry is.
type hookEnv struct{}

func (hookEnv) Layout() (layout.Layout, error) { return platformLayout() }

// hostLayout is the layout of this host as every role but the hook takes it:
// the platform's places, with the entry's working folder at the place install
// recorded. It is the one place a process learns where the entry is; before
// any install, and on an installation made before the place was recorded,
// that is the default beside the data location.
func hostLayout() (layout.Layout, error) {
	lay, err := platformLayout()
	if err != nil {
		return layout.Layout{}, err
	}
	return placeEntry(lay), nil
}

// platformLayout is the platform's places, the entry at its default one.
func platformLayout() (layout.Layout, error) {
	e, err := sysservice.Environment()
	if err != nil {
		return layout.Layout{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return layout.Layout{}, err
	}
	return layout.New(e, home, os.Getenv)
}

// placeEntry puts the entry at the place install recorded. A record that
// cannot be read leaves the default: a damaged database must not keep the
// warden from starting, and the warden's own opening restores it.
func placeEntry(lay layout.Layout) layout.Layout {
	if p, ok, err := entryplace.Recorded(lay, readerVersion); err == nil && ok {
		lay.Entry = p.Path
	}
	return lay
}

// Hook is the role "nestbox hook <event>", run by Claude Code through the
// plugin's one-line shell. It exits 0 or 1, never 2: Claude Code takes 2 as
// "block". Only the hook that waits (hook.Wait) ends with 2, by which it wakes its session.
func Hook(args []string, stdin io.Reader, stdout, stderr io.Writer, e env) int {
	if len(args) != 1 || args[0] == "" {
		return 1
	}
	lay, err := e.Layout()
	if err != nil {
		return 1
	}
	event := args[0]
	if event == hook.WaitEvent {
		return hook.Wait(context.Background(), hook.Options{Layout: lay, Stdin: stdin, PID: os.Getpid()}, stderr, os.Getppid)
	}
	stop := clock.Real().AfterFunc(hook.Deadline(event)+hookHardStop, func() { os.Exit(1) })
	defer stop.Stop()
	return hook.Run(context.Background(), event, hook.Options{Layout: lay, Stdin: stdin, Stdout: stdout,
		PID: os.Getpid(), Proc: proc.System()})
}

// MCP is the role "nestbox mcp", run by Claude Code under a service's
// session: the tool process. It ends with 0 whatever happens, at the end
// of its input or on SIGINT and SIGTERM; any other code would only make
// Claude Code count it as failed and leave it out for a quarter of an hour.
func MCP(stdin io.Reader, stdout, stderr io.Writer, e env, getenv func(string) string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	lay, err := e.Layout()
	if err != nil {
		fmt.Fprintf(stderr, "nestbox mcp: the data location cannot be worked out: %v\n", err)
		lay = layout.Layout{} // every call then answers that the warden cannot be reached
	}
	role := getenv("NESTBOX_ROLE")
	if role != mcp.RoleEntry && role != mcp.RoleHand {
		role = mcp.RoleFolder // the narrower of a service's
	}
	return mcp.Run(ctx, mcp.Env{Decls: programDecls(), Layout: lay, Role: role, Version: version, Stdin: stdin,
		Stdout: stdout, Stderr: stderr, PID: os.Getpid()})
}
