// Package programs is what nestbox runs of an extension, the same way for every caller:
// who may run a command, and the start of a command, of a hand-over, of a health check and
// of a background service.
package programs

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// Callers, as a program is told.
const (
	ByUser    = "user"
	BySession = "session"
	ByNestbox = "nestbox" // for an item of the inbox
)

// Run is one run of an installed extension's command.
type Run struct {
	Layout  layout.Layout
	Ext     *extform.Installed
	Command manifest.Command
	Values  manifest.Values
	Caller  string // ByUser, BySession or ByNestbox
	// Item are the variables that tell of the item it is run for, by their
	// names after NESTBOX_EXT_ITEM_.
	Item map[string]string
	// Since is, for a run that looks for messages, the start of the last one that was taken;
	// zero for none.
	Since time.Time
	// Folder and Session are the calling session's folder and address, when
	// they are known.
	Folder, Session string
	Dir             string    // the caller's working folder
	Environ         []string  // the caller's environment
	Stdin           io.Reader // as the Program has it, like all below
	Apart           bool
	Timeout         time.Duration
	Clock           clock.Clock

	LookPath func(name string) (string, error)
}

// Args is the command line of the run: the program, its first words, the
// options and, after --, the arguments. A program without a path is found in
// the environment's path first.
func (r Run) Args() []string {
	var out []string
	for i, w := range r.Command.Run {
		if strings.HasPrefix(w, "./") {
			w = filepath.Join(r.Ext.Dir, w)
		} else if p := manifest.InDirs(w, r.path()); i == 0 && !strings.Contains(w, "/") && p != "" {
			w = p
		}
		out = append(out, w)
	}
	for _, f := range r.Command.Flags {
		v, ok := r.Values.Flags[f.Name]
		switch {
		case !ok || f.Type == manifest.TypeSwitch && v != manifest.On:
		case f.Type == manifest.TypeSwitch:
			out = append(out, "--"+f.Name)
		default:
			out = append(out, "--"+f.Name, v)
		}
	}
	if len(r.Values.Args) > 0 {
		out = append(append(out, "--"), r.Values.Args...)
	}
	return out
}

// DirVariable names the folder of the extension's code.
const DirVariable = extrun.EnvPrefix + "DIR"

// Variables are what nestbox tells the program, beside the environment it runs in.
func (r Run) Variables() map[string]string {
	out := map[string]string{}
	set := func(name, value string) {
		out[extrun.EnvPrefix+strings.ToUpper(strings.ReplaceAll(name, "-", "_"))] = value
	}
	set("NAME", r.Ext.Name)
	set("DIR", r.Ext.Dir)
	set("DATA", r.Layout.ExtensionData(r.Ext.Name))
	set("CALLER", r.Caller)
	if !r.Since.IsZero() {
		set("SINCE", r.Since.UTC().Format(time.RFC3339))
	}
	if r.Folder != "" {
		set("FOLDER", r.Folder)
	}
	if r.Session != "" {
		set("SESSION", r.Session)
	}
	for _, s := range r.Ext.Manifest.Settings {
		if v, ok := r.Ext.Value(s); s.Secret {
			set("SECRET_"+s.Key, v) // a program may write a token it obtains there
		} else if ok {
			set("SET_"+s.Key, v)
		}
	}
	for i, a := range r.Command.Args {
		if i < len(r.Values.Args) && !a.Many {
			set("ARG_"+a.Name, r.Values.Args[i])
		}
	}
	for name, v := range r.Values.Flags {
		set("ARG_"+name, v)
	}
	for name, v := range r.Item {
		set("ITEM_"+name, v)
	}
	return out
}

// path are the folders that come first in PATH: those of the extension's environment, then
// that of the nestbox which runs it, whoever calls.
func (r Run) path() []string {
	return append(slices.Clone(r.Ext.Env.Dirs(r.Ext.Dir)), filepath.Dir(r.Layout.Bin()))
}

// Env is the environment of the run: the caller's, with the environment's
// path and nestbox first in PATH, and what nestbox tells the program.
func (r Run) Env() []string { return r.program().Env() }

// makeDirs makes the folders the program finds in its variables.
func makeDirs(lay layout.Layout, x *extform.Installed) error {
	if err := fsx.EnsureDir(lay.ExtensionData(x.Name)); err != nil {
		return err
	}
	if slices.ContainsFunc(x.Manifest.Settings, func(s manifest.Setting) bool { return s.Secret }) {
		return fsx.EnsureDir(lay.ExtensionSecrets(x.Name))
	}
	return nil
}

// program is the run as it is started.
func (r Run) program() extrun.Program {
	return extrun.Program{Name: strings.TrimPrefix(r.Command.Run[0], "./"), Args: r.Args(), Variables: r.Variables(), Path: r.path(), Dir: r.Dir, Environ: r.Environ,
		Stdin: r.Stdin, Apart: r.Apart, Timeout: r.Timeout, Clock: r.Clock, LookPath: r.LookPath}
}

// Do runs the program and waits for it. The error says why it did not start,
// or that it printed more than nestbox keeps.
func (r Run) Do(ctx context.Context) (extrun.Result, error) {
	if err := makeDirs(r.Layout, r.Ext); err != nil {
		return extrun.Result{Code: 1}, err
	}
	return r.program().Do(ctx)
}

// NotAllowed is the refusal of an action a session runs without the user
// having allowed it.
func NotAllowed(name, command string) string {
	return fmt.Sprintf("'nestbox %s %s' is not allowed for Claude here; run 'nestbox extensions set %s' in a terminal to allow it",
		name, command, name)
}
