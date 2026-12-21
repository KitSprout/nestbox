package cli

import (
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
		return fmt.Sprintf("%s runs in place from %s; a change there takes effect at once.", name, r.home(x.Record.Source.Address)), nil
	}
	from, to := x.Record.Version, x.Record.Previous
	var rep extension.Report
	var f *extension.Fetched
	switch {
	case back && to == "":
		return "", fail("%s has no previous version to go back to", name)
	case back:
		rep = extension.Check(r.env.Layout.ExtensionVersion(name, to), r.extensionHost())
	default:
		if f, rep = r.fetch(x.Record.Source.Address, ""); f != nil {
			defer f.Discard()
			to = f.Version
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
	release, err := extension.Lock(r.env.Layout, r.env.Clock)
	if err != nil {
		return "", fail("%s was not changed: %v", name, err)
	}
	defer release()
	if now, e := r.openExtension(name); e != nil || now.Record.Version != from {
		return "", fail("%s was changed by another command meanwhile; try again", name)
	}
	if !back { // the new secrets are written only once the version is in place
		err = f.Place(r.env.Layout, name)
	}
	if err == nil {
		rec.Settings, err = extension.SaveSecrets(r.env.Layout, name, rep.Manifest, rec.Settings)
	}
	if err == nil && back {
		_, err = extension.Back(r.env.Layout, name, rec)
	} else if err == nil {
		_, err = extension.Advance(r.env.Layout, name, rec, to)
	}
	if err != nil {
		return "", fail("%s stays at version %s: %v", name, from, err)
	}
	r.extensionLog("extension.update", "an extension's version was changed", name, "from", from, "to", to)
	if back {
		return fmt.Sprintf("%s went back from version %s to %s, with its data as it was.", name, from, to), nil
	}
	return fmt.Sprintf("%s was updated from version %s to %s; 'nestbox extensions update %s --back' goes back.", name, from, to, name), nil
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
