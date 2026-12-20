package cli

import (
	"fmt"
	"os"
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
	getwd := r.env.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	dir, err := getwd()
	if err != nil && !filepath.IsAbs(p) {
		return "", err
	}
	return extension.FullPath(p, r.env.Layout.Home, dir), nil
}

// checkForm is the answer of nestbox extensions check --json.
type checkForm struct {
	Name     string     `json:"name"`
	Version  string     `json:"version"`
	OK       bool       `json:"ok"`
	Problems []string   `json:"problems"`
	Warnings []string   `json:"warnings"`
	Error    *api.Error `json:"error,omitempty"`
	Schema   int        `json:"schema"`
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
	if m := rep.Manifest; m != nil {
		f.Name, f.Version, what = m.Name, m.Version, m.Name+" "+m.Version
		if extension.Reserved(m.Name, r.builtinWords()) {
			f.Warnings = append(f.Warnings, fmt.Sprintf("%q is a word of nestbox's own, so it is added with --as <name>", m.Name))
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
	switch {
	case f.OK:
		r.say("%s can be installed.", what)
		return api.ExitOK
	case len(f.Problems) == 1:
		r.errf("%s", f.Error.Message)
	default:
		r.say("%s has %d problems:", what, len(f.Problems))
		for _, s := range f.Problems {
			r.out.Line(2, 4, s)
		}
		r.errf("%s cannot be installed", what)
	}
	return api.ExitError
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
