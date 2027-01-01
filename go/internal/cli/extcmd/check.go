package extcmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// localPath is a path the user typed as a whole path: ~ is the home folder
// and a relative one starts at the current folder.
func localPath(r *console.Run, p string) (string, error) {
	dir, err := r.Env.Getwd()
	if err != nil && !filepath.IsAbs(p) && p != "~" && !strings.HasPrefix(p, "~/") {
		return "", err
	}
	return manifest.FullPath(p, r.Env.Layout.Home, dir), nil
}

// checkForm is the answer of nestbox extensions check --json. A nestbox that is to
// be switched to is asked by the one in use, so these fields keep their place and
// their meaning in every version.
type checkForm struct {
	Schema   int      `json:"schema"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"`
	Warnings []string `json:"warnings"`
	Skipped  []string `json:"skipped"`
}

// Check checks the extension in a folder for its author.
func Check(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	dir, err := localPath(r, p.Args[0])
	if err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The current folder cannot be read: " + err.Error() + "."})
	}
	rep := manifest.Check(dir, checkHost(r))
	what := textfmt.HomePath(dir, r.Env.Layout.Home)
	f := checkForm{Schema: console.Schema, OK: rep.OK(), Problems: append([]string{}, rep.Problems...), Warnings: append([]string{}, rep.Warnings...),
		Skipped: []string{}}
	if m := rep.Manifest; m != nil {
		f.Name, f.Version, what = m.Name, m.Version, m.Name+" "+m.Version
		f.Skipped = append(f.Skipped, m.Skipped...)
		var from string
		var there bool
		if r.Env.Installed != nil {
			from, there = r.Env.Installed()[m.Name]
		}
		why := ownWord(r, m.Name)
		if why == "" && there && from != dir { // the author's own, added in place, takes no warning
			why = alreadyInstalled(m.Name)
		}
		if why != "" {
			f.Warnings = append(f.Warnings, why+", so it is added with --as <name>")
		}
	}
	if r.JSON {
		if code := r.EmitJSON(f); code != api.ExitOK || f.OK {
			return code
		}
		return api.ExitError
	}
	for _, w := range f.Warnings {
		r.ErrOut.Diagnostic("warning", w)
	}
	if s := manifest.SkippedText(f.Skipped); s != "" {
		r.Say("Passed over: %s.", s)
	}
	if f.OK {
		prepared := ""
		if rep.Environment != nil {
			prepared = "; its environment is prepared with " + rep.Environment.Name + " first"
		}
		r.Say("%s can be installed%s.", what, prepared)
		return api.ExitOK
	}
	if rep.Former {
		rep.Problems = append(rep.Problems, fmt.Sprintf("write it for interface %d: docs/extensions.md in nestbox's repository says what changes", manifest.Interface))
		return r.PrintError(unusable("%s cannot be installed: %s", what, strings.Join(rep.Problems, "; ")))
	}
	return notInstallable(r, what, rep.Problems)
}
