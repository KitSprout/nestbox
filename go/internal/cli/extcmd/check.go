package extcmd

import (
	"path/filepath"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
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

// checkForm is the answer of nestbox extensions check --json.
type checkForm struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"`
	Warnings []string `json:"warnings"`
	// Environment is the entry of its environment tried first; "" when it
	// has none.
	Environment string             `json:"environment,omitempty"`
	Error       *console.ErrorForm `json:"error,omitempty"`
	Schema      int                `json:"schema"`
	Host        string             `json:"host"`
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
	f := checkForm{OK: rep.OK(), Problems: append([]string{}, rep.Problems...), Warnings: append([]string{}, rep.Warnings...), Schema: console.Schema, Host: r.HostName()}
	if rep.Environment != nil {
		f.Environment = rep.Environment.Name
	}
	if m := rep.Manifest; m != nil {
		f.Name, f.Version, what = m.Name, m.Version, m.Name+" "+m.Version
		x, err := extension.Open(r.Env.Layout, host(r), m.Name) // the author's own, added in place, takes no warning
		if why := nameTaken(r, m.Name); why != "" && (err != nil || x.Record.Source.Address != dir) {
			f.Warnings = append(f.Warnings, why+", so it is added with --as <name>")
		}
	}
	if !f.OK {
		e := console.Failure(unusable("%s cannot be installed: %s", what, strings.Join(f.Problems, "; ")))
		f.Error = &e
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
	if f.OK {
		r.Say("%s can be installed%s.", what, map[bool]string{true: "; its environment is prepared with " + f.Environment + " first"}[f.Environment != ""])
		return api.ExitOK
	}
	return notInstallable(r, what, rep)
}
