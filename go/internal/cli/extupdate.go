package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
)

// fetch gets a version of the extension at address, the highest when
// version is "", and checks it; nil, with the reason in the report, when it
// cannot be fetched.
func (r *run) fetch(address, version string) (*extension.Fetched, extension.Report) {
	environ := r.env.Environ
	if environ == nil {
		environ = os.Environ
	}
	return extension.Git{Env: environ(), Clock: r.env.Clock}.Get(r.env.Layout, address, version, r.extensionHost())
}

// runExtensionsUpdate updates one extension, or every one, to its latest
// version, or takes one back to its previous version; it asks only for
// what the new version adds.
func runExtensionsUpdate(r *run, c command, p parsed) int {
	_, back := p.flags["back"]
	switch {
	case len(p.args) > 1:
		return r.usage(&c, "unexpected argument %q", p.args[1])
	case back && len(p.args) == 0:
		return r.usage(&c, "option --back: name the extension to take back")
	}
	if e := r.ownTerminal(); e != nil {
		return r.printError(e)
	}
	names := p.args
	if len(names) == 0 {
		for _, x := range extension.List(r.env.Layout, r.extensionHost()) {
			names = append(names, x.Name)
		}
	}
	if len(names) == 0 {
		return r.result("No extensions installed.")
	}
	var done []string
	code := api.ExitOK
	for _, name := range names {
		said, e := r.updateExtension(name, back)
		if e != nil {
			code = r.printError(e)
			continue
		}
		done = append(done, said)
	}
	if len(done) > 0 {
		r.result("%s", strings.Join(done, "\n"))
	}
	return code
}

// updateExtension updates one extension, or takes it back, and says what
// it did.
func (r *run) updateExtension(name string, back bool) (string, *api.Error) {
	x, e := r.openExtension(name)
	if e != nil {
		return "", e
	}
	fail := func(format string, a ...any) *api.Error {
		return &api.Error{Code: codeExtension, Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
	}
	if x.Record.Source.Kind == extension.FromFolder {
		if x.Manifest == nil {
			return "", fail("%s cannot be used: %s", name, strings.TrimSuffix(x.Problem+"; "+x.Fix, "; "))
		}
		if back {
			return "", fail("%s runs in place from %s and has no previous version", name, r.home(x.Record.Source.Address))
		}
		said := fmt.Sprintf("%s runs in place from %s; a change there takes effect at once", name, r.home(x.Record.Source.Address))
		if len(x.Manifest.Environment) == 0 {
			return said + ".", nil
		}
		return r.prepareAgain(x, said)
	}
	from, to := x.Record.Version, x.Record.Previous
	var rep extension.Report
	var f *extension.Fetched
	switch {
	case back && to == "":
		return "", fail("%s has no previous version to go back to", name)
	case back: // it was prepared, and is not prepared again
		rep = extension.CheckPrepared(r.env.Layout.ExtensionVersion(name, to), r.extensionHost(), x.Record.PreviousEnvironment)
	default:
		if f, rep = r.fetch(x.Record.Source.Address, ""); f != nil {
			defer f.Discard()
			to = f.Version
		}
		if f != nil && to == from && x.Problem == extension.EnvMissing && x.Manifest != nil {
			return r.prepareAgain(x, fmt.Sprintf("%s is up to date (version %s)", name, from))
		}
		if f != nil && to == from && x.Problem != "" {
			return "", fail("%s is up to date (version %s) but cannot be used: %s", name, from, strings.TrimSuffix(x.Problem+"; "+x.Fix, "; "))
		}
		if f != nil && to == from {
			return fmt.Sprintf("%s is up to date (version %s).", name, from), nil
		}
		if f != nil && extension.Earlier(to, from) { // a tag was deleted: no quiet step back
			return "", fail("%s stays at version %s: the highest version tag of its repository is v%s, an earlier one", name, from, to)
		}
	}
	if !rep.OK() {
		return "", fail("%s stays at version %s: %s", name, from, strings.Join(rep.Problems, "; "))
	}
	rec, ok, e := r.askNew(x, rep.Manifest, to)
	switch {
	case e != nil:
		return "", e
	case !ok:
		return r.cancelled(), nil
	}
	if err := r.steps().Update(name, rec, rep.Manifest, from, f); err != nil {
		var np *extension.NotPrepared
		if errors.As(err, &np) {
			return "", fail("%s stays at version %s: version %s: %s", name, from, to, err.Error())
		}
		return "", fail("%s stays at version %s: %v", name, from, err)
	}
	r.extensionLog("extension.update", "an extension's version was changed", name, "from", from, "to", to)
	if back {
		return fmt.Sprintf("%s went back from version %s to %s, with its data as it was.", name, from, to), nil
	}
	return fmt.Sprintf("%s was updated from version %s to %s; 'nestbox extensions update %s --back' goes back.", name, from, to, name), nil
}

// prepareAgain prepares an installed extension again where it is, and says
// so after said.
func (r *run) prepareAgain(x *extension.Installed, said string) (string, *api.Error) {
	env, err := r.steps().PrepareAgain(x)
	var np *extension.NotPrepared
	switch {
	case errors.As(err, &np):
		return "", &api.Error{Code: codeExtension, Exit: api.ExitError, Message: said + "; its environment was not prepared: " + err.Error()}
	case err != nil:
		return "", &api.Error{Code: codeExtension, Exit: api.ExitError, Message: fmt.Sprintf("%s was not changed: %v", x.Name, err)}
	}
	r.extensionLog("extension.prepare", "an extension's environment was prepared", x.Name, "environment", env)
	return fmt.Sprintf("%s; its environment was prepared with %s.", said, env), nil
}

// askNew carries the settings and what Claude may run over to the manifest
// m of version, and asks, in the menu, only when m has an action or a
// setting without a value that the record does not know; false: cancelled.
func (r *run) askNew(x *extension.Installed, m *extension.Manifest, version string) (extension.Record, bool, *api.Error) {
	rec, y, now, missing, asks := extask.Carry(x, m)
	if !asks {
		return rec, true, nil
	}
	dir, err := r.getwd()
	if err != nil {
		return rec, false, &api.Error{Code: codeExtension, Exit: api.ExitError, Message: "The current folder cannot be read: " + err.Error()}
	}
	r.prose().Heading(fmt.Sprintf("%s %s adds", x.Name, version))
	ask := r.asker(dir)
	ask.Done = "Update " + x.Name
	a, ok, shown := r.extensionMenu(ask, x.Name, m, y)
	switch {
	case shown:
		rec.Settings, rec.Allowed = a.Settings, a.Allowed
		return rec, ok, nil
	case missing != "":
		return rec, false, &api.Error{Code: "no_menu", Exit: api.ExitError, Message: fmt.Sprintf("%s needs a value for %q, "+
			"which is given in a menu, and this terminal cannot show one; run 'nestbox extensions update %s' in a terminal window", x.Name, missing, x.Name)}
	}
	r.prose().Fields(ask.Rows(m, now))
	r.prose().Blank()
	r.hear()
	return rec, ask.Yes(fmt.Sprintf("Update %s with these settings?", x.Name)), nil
}
