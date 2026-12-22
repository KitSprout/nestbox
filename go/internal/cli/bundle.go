package cli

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
	"nestbox/internal/textfmt"
)

// runBundle is nestbox diag bundle: one archive of the recent logs, the
// status, the versions, the events, the settings with secrets masked and the
// keeper's state, written to the current folder. It needs no warden.
func runBundle(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unexpected argument %q", p.args[0])
	}
	logs, err := logFiles(r.env.Layout.Logs())
	entries, notes := bundle.Gather(bundle.Source{Layout: r.env.Layout, Version: r.env.Version, Reader: r.env.Reader,
		Logs: logs, Clock: r.env.Clock})
	if err != nil {
		notes = append([]string{fmt.Sprintf("logs: %v", err)}, notes...)
	}
	if len(notes) > 0 {
		entries = append(entries, bundle.Entry{Name: "notes.txt", Data: []byte(strings.Join(notes, "\n") + "\n"), Mod: r.env.Clock.Now()})
	}
	dir := r.env.OutDir
	if dir == "" {
		dir = "."
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// The name has the second; a bundle made in a second that already has one
	// gets a number, and no file is overwritten.
	stamp := r.env.Clock.Now().UTC().Format("20060102T150405Z")
	path := filepath.Join(dir, "nestbox-bundle-"+stamp+".tar.gz")
	for n := 2; n < 100; n++ {
		if err = bundle.Write(path, entries); !errors.Is(err, fs.ErrExist) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("nestbox-bundle-%s-%d.tar.gz", stamp, n))
	}
	if err != nil {
		r.errf("The bundle could not be written: %v.", err)
		return api.ExitError
	}
	if r.json {
		b, _ := json.Marshal(map[string]any{"path": path, "files": len(entries), "notes": notes})
		return r.printJSON(b)
	}
	home, _ := os.UserHomeDir()
	r.say("%s is written (%d files).", textfmt.HomePath(path, home), len(entries))
	for _, n := range notes {
		// An absent settings file is normal, its defaults applying: the
		// archive's notes say so, the text does not.
		if !strings.HasPrefix(n, "settings/") || !strings.HasSuffix(n, ": not present") {
			r.say("Left out: %s", n)
		}
	}
	return api.ExitOK
}
