package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"syscall"

	"nestbox/internal/api"
	"nestbox/internal/backup"
	"nestbox/internal/blocked"
	"nestbox/internal/bootfile"
	"nestbox/internal/capabilities"
	"nestbox/internal/changes"
	"nestbox/internal/claudeway"
	"nestbox/internal/cli"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extensions"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/folders"
	"nestbox/internal/inbox"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/launch"
	"nestbox/internal/layout"
	"nestbox/internal/login"
	"nestbox/internal/online"
	"nestbox/internal/plugin"
	"nestbox/internal/proc"
	"nestbox/internal/reports"
	"nestbox/internal/resources"
	"nestbox/internal/sessions"
	"nestbox/internal/status"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
	"nestbox/internal/usage"
	"nestbox/internal/versions"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// programDecls is every declaration of the program, which the command line
// builds its commands from. A new module is added to the core's Decls here.
func programDecls() []*decl.Decl { return append(core.Decls(programModules()...), switchDecl()) }

// Declarations is every declaration of the program, for the tests that
// check the program's commands against what it declares.
func Declarations() []*decl.Decl { return programDecls() }

// modules are the feature modules of the program, one line each.
func modules() []core.Module {
	return []core.Module{
		status.New(),
		changes.New(changes.WithNeeds(launch.Needs, launch.Without), changes.WithFormer(formerHost)), // before folders: the confirmed copies are in force when it reads the list
		folders.New(),
		bootfile.New(),
		sessions.New(),
		versions.New(versionsOptions()), // before launch: a start option depends on the program file it chooses
		capabilities.New(capabilities.WithNeeds(launch.Needs)),
		launch.New(),
		online.New(),
		plugin.New(),
		login.New(),
		usage.New(),
		resources.New(),
		backup.New(),
		blocked.New(),
		claudeway.New(), // before the inbox, which reaches the sessions by it
		inbox.New(),
		extensions.New(),
		reports.New(),
	}
}

// versionsOptions are the options of the versions, whatever the build.
func versionsOptions() versions.Options {
	return versions.Options{Claude: []claude.Option{claude.WithNeeds(launch.Needs)}, Nestbox: []nestbox.Option{nestbox.WithSetSize(dataSetSize)}}
}

// runCLI runs a terminal command: nestbox <command>.
func runCLI(args []string, stdout, stderr io.Writer) int {
	return runCLIWith(os.Stdin, args, stdout, stderr)
}

// runCLIWith runs a terminal command that reads its answers from stdin.
func runCLIWith(stdin io.Reader, args []string, stdout, stderr io.Writer) int {
	lay, err := hostLayout()
	if err != nil {
		str := streamOf(stderr)
		textfmt.New(stderr, str.Mode, str.Width).Diagnostic("error", fmt.Sprintf("The data location cannot be worked out: %v.", err))
		return api.ExitError
	}
	return cli.Run(cli.Env{Decls: programDecls(), Client: cli.NewClient(lay), Stdin: stdin, Stdout: stdout,
		Stderr: stderr, Terminal: realTerminal(stdin, stdout), Setup: setupFor(stdin, stdout, stderr), Layout: lay, Version: version, Reader: readerVersion, TestBuild: isTestBuild(), FollowScale: scaleFrom(os.Getenv(applyFollowScaleEnv), isTestBuild()),
		Exec: syscall.Exec, Offline: func() (cli.Offline, error) { return offline(lay) },
		Browse: browse, FromClaude: ancestorsHaveClaude, Folders: func() []string { return folderNames(lay) }, Host: func() string { return hostNameOf(lay) },
		Installed: func() map[string]string { return extensionNames(lay) },
		KeysMode:  keysMode(stdin, stdout), Window: window(stdout), Out: streamOf(stdout), Err: streamOf(stderr)}, args)
}

// keysMode is the call that readies the terminal of stdin for a menu; nil
// when stdin and stdout are not both a terminal that draws one (TERM dumb).
func keysMode(stdin io.Reader, stdout io.Writer) func() (func(), error) {
	in, ok := stdin.(*os.File)
	if !ok || !realTerminal(stdin, stdout) || os.Getenv("TERM") == "dumb" {
		return nil
	}
	return func() (func(), error) { return proc.KeysMode(in.Fd()) }
}

// window is the call that gives the size of stdout's terminal; nil when it is
// none.
func window(stdout io.Writer) func() (columns, rows int) {
	f, ok := stdout.(*os.File)
	if !ok {
		return nil
	}
	return func() (int, int) { return textfmt.Window(f.Fd()) }
}

// anyReader opens a database of whatever later form to read in it what is there, where
// a program works for another version than its own.
const anyReader = math.MaxInt32

// installedExtensions are the installed extensions by their names, by the database, and
// those whose records an earlier version keeps as files.
func installedExtensions(lay layout.Layout, reader int) (map[string]extform.Row, error) {
	out := map[string]extform.Row{}
	for _, name := range disk.FormerNames(lay) {
		var r extform.Row
		b, err := os.ReadFile(lay.ExtensionRecord(name))
		if err == nil {
			err = json.Unmarshal(b, &r.Record)
		}
		if err != nil {
			r = extform.Row{Unread: "its record cannot be read: " + err.Error()}
		}
		out[name] = r
	}
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if errors.Is(err, store.ErrMissing) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer db.Close()
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		if there, err := tables.There(tx.Tx); err != nil || !there {
			return err
		}
		rows, err := tables.LoadAsKept(tx)
		maps.Copy(out, rows)
		return err
	})
	return out, err
}

// extensionNames are their names with where each is from.
func extensionNames(lay layout.Layout) map[string]string {
	out := map[string]string{}
	rows, _ := installedExtensions(lay, readerVersion) // without the database, those that are known
	for name, r := range rows {
		out[name] = r.Source.Address
	}
	return out
}

// hostNameOf is the host's name by the confirmed settings, "" when they and
// their defaults cannot be read.
func hostNameOf(lay layout.Layout) string {
	if set := settingsOrDefaults(lay, nil); set != nil {
		return folders.HostName(set)
	}
	return ""
}

// folderNames are the short names of the folders the confirmed settings list,
// the entry among them.
func folderNames(lay layout.Layout) []string {
	names := []string{core.EntryFolder}
	if set := settingsOrDefaults(lay, nil); set != nil {
		for _, f := range set.Folders() {
			if f != core.EntryFolder {
				names = append(names, f)
			}
		}
	}
	return names
}

// offline reads what nestbox claude goes by when the warden does not answer:
// the keeper's launch specs and the confirmed settings, whose defaults count
// when they cannot be read.
func offline(lay layout.Layout) (cli.Offline, error) {
	specs, err := statefile.ReadSpecs(lay)
	if err != nil {
		return cli.Offline{}, err
	}
	o := cli.Offline{Specs: specs, RemoteControl: true}
	if set := settingsOrDefaults(lay, nil); set != nil {
		o.RemoteControl = claude.RemoteControl(set)
	}
	return o, nil
}

// streamOf decides how a command's output stream is laid out: styled only
// when it is a terminal and nothing says an assistant or a plain environment
// reads it, as wide as the window, else COLUMNS, else the default.
func streamOf(w io.Writer) textfmt.Stream {
	f, ok := w.(*os.File)
	if !ok {
		return textfmt.Stream{}
	}
	env := func(k string) string {
		v, set := os.LookupEnv(k)
		if set && v == "" && k == "NO_COLOR" {
			return "set"
		}
		return v
	}
	if textfmt.ModeFor(proc.IsTerminal(f.Fd()), env, ancestorsHaveClaude) != textfmt.Styled {
		return textfmt.Stream{}
	}
	columns, _ := textfmt.Window(f.Fd())
	return textfmt.Stream{Mode: textfmt.Styled, Width: textfmt.WidthFor(columns, env)}
}

// ancestorsHaveClaude says whether a Claude Code process is among the
// command's ancestors: the backstop for an environment stripped of the
// variables a session's shell has.
func ancestorsHaveClaude() bool {
	chain, _ := proc.Ancestors(proc.System(), os.Getpid())
	uid := os.Getuid()
	for _, a := range chain {
		if proc.MayBeClaude(a, uid) {
			return true
		}
	}
	return false
}

// realTerminal says whether a command's input and output are both a
// terminal: a person's window, not a pipe, a file or a script's output.
func realTerminal(in io.Reader, out io.Writer) bool {
	i, ok1 := in.(*os.File)
	o, ok2 := out.(*os.File)
	return ok1 && ok2 && proc.IsTerminal(i.Fd()) && proc.IsTerminal(o.Fd())
}

// becomes replaces this process by the program exe, run with args: nothing of this one
// is left to wait for it. env is added to its environment.
func becomes(exe string, args []string, env ...string) error {
	return fmt.Errorf("%s could not be started: %w", exe, syscall.Exec(exe, append([]string{exe}, args...), append(os.Environ(), env...)))
}
