package logcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/bundle"
	"nestbox/internal/cli/console"
	"nestbox/internal/textfmt"
)

// Bundle is nestbox diag bundle: one archive of the recent logs, the
// status, the versions, the events, the settings with secrets masked and the
// keeper's state, written to the current folder. It needs no warden.
func Bundle(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	logs, err := logFiles(r.Env.Layout.Logs())
	entries, notes := bundle.Gather(bundle.Source{Layout: r.Env.Layout, Version: r.Env.Version, Reader: r.Env.Reader,
		Logs: logs, Clock: r.Env.Clock})
	if err != nil {
		notes = append([]string{fmt.Sprintf("logs: %v", err)}, notes...)
	}
	if len(notes) > 0 {
		entries = append(entries, bundle.Entry{Name: "notes.txt", Data: []byte(strings.Join(notes, "\n") + "\n"), Mod: r.Env.Clock.Now()})
	}
	dir := r.Env.OutDir
	if dir == "" {
		dir = "."
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// The name has the second; a bundle made in a second that already has one
	// gets a number, and no file is overwritten.
	stamp := r.Env.Clock.Now().UTC().Format("20060102T150405Z")
	path := filepath.Join(dir, "nestbox-bundle-"+stamp+".tar.gz")
	for n := 2; n < 100; n++ {
		if err = bundle.Write(path, entries); !errors.Is(err, fs.ErrExist) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("nestbox-bundle-%s-%d.tar.gz", stamp, n))
	}
	if err != nil {
		r.Errf("The bundle could not be written: %v.", err)
		return api.ExitError
	}
	if r.JSON {
		b, _ := json.Marshal(map[string]any{"path": path, "files": len(entries), "notes": notes})
		return r.EmitResult(fmt.Sprintf("%s is written (%d files).", path, len(entries)), b)
	}
	home, _ := os.UserHomeDir()
	r.Say("%s is written (%d files).", textfmt.HomePath(path, home), len(entries))
	for _, n := range notes {
		// An absent settings file is normal, its defaults applying: the
		// archive's notes say so, the text does not.
		if !strings.HasPrefix(n, "settings/") || !strings.HasSuffix(n, ": not present") {
			r.Say("Left out: %s", n)
		}
	}
	return api.ExitOK
}
