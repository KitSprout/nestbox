package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

// extensionHost is the host as an extension is checked against it.
func (r *run) extensionHost() extension.Host { return extension.ThisHost(r.env.Version) }

// builtinWords are the first words of nestbox's own commands, the removed
// ones included: an old word still answers with its new form.
func (r *run) builtinWords() []string {
	var out []string
	add := func(w string) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	for _, c := range r.t.cmds {
		add(c.words[0])
	}
	for _, f := range removedForms {
		add(f.Words[0])
	}
	return out
}

// localPath is a path the user typed as a whole path: ~ is the home folder
// and a relative one starts at the current folder.
func (r *run) localPath(p string) (string, error) {
	dir, err := r.getwd()
	if err != nil && !filepath.IsAbs(p) {
		return "", err
	}
	return extension.FullPath(p, r.env.Layout.Home, dir), nil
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
	Environment string     `json:"environment,omitempty"`
	Error       *api.Error `json:"error,omitempty"`
	Schema      int        `json:"schema"`
}

// runExtensionsCheck checks the extension in a folder for its author.
func runExtensionsCheck(r *run, c command, p parsed) int {
	if code, ok := r.oneArgument(c, p); !ok {
		return code
	}
	dir, err := r.localPath(p.args[0])
	if err != nil {
		return r.printError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError,
			Message: "The current folder cannot be read: " + err.Error() + "."})
	}
	rep := extension.Check(dir, r.extensionHost())
	what := textfmt.HomePath(dir, r.env.Layout.Home)
	f := checkForm{OK: rep.OK(), Problems: append([]string{}, rep.Problems...), Warnings: append([]string{}, rep.Warnings...), Schema: answerSchema}
	if rep.Environment != nil {
		f.Environment = rep.Environment.Name
	}
	if m := rep.Manifest; m != nil {
		f.Name, f.Version, what = m.Name, m.Version, m.Name+" "+m.Version
		x, err := extension.Open(r.env.Layout, r.extensionHost(), m.Name) // the author's own, added in place, takes no warning
		if why := r.nameTaken(m.Name); why != "" && (err != nil || x.Record.Source.Address != dir) {
			f.Warnings = append(f.Warnings, why+", so it is added with --as <name>")
		}
	}
	if !f.OK {
		f.Error = &api.Error{Code: "extension_unusable", Exit: api.ExitError,
			Message: fmt.Sprintf("%s cannot be installed: %s", what, strings.Join(f.Problems, "; "))}
	}
	if r.json {
		if code := r.emitJSON(f); code != api.ExitOK || f.OK {
			return code
		}
		return api.ExitError
	}
	for _, w := range f.Warnings {
		r.errOut.Diagnostic("warning", w)
	}
	if f.OK {
		r.say("%s can be installed%s.", what, map[bool]string{true: "; its environment is prepared with " + f.Environment + " first"}[f.Environment != ""])
		return api.ExitOK
	}
	return r.notInstallable(what, rep)
}

// oneArgument checks that a command run here was given its one argument.
func (r *run) oneArgument(c command, p parsed) (code int, ok bool) {
	switch {
	case len(p.args) == 0:
		return r.usage(&c, "missing <%s>", c.pos[0].name), false
	case len(p.args) > 1:
		return r.usage(&c, "unexpected argument %q", p.args[1]), false
	}
	return 0, true
}
