package extcmd

import (
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// steps adds, updates and prepares extensions again for this command.
func steps(r *console.Run) extension.Steps {
	return extension.Steps{Lay: r.Env.Layout, Clock: r.Env.Clock, Host: checkHost(r), Environ: r.Env.Environ(), Out: r.Env.Stderr}
}

// stopService has none of the extension's commands run from now on, stops its
// background service and waits for its end; an error says that what may still run.
func stopService(r *console.Run, what string) func(name string) error {
	return func(name string) error {
		if e := ask(r, extension.OpServiceStop, extension.ServiceArgs{Extension: name}, nil); e != nil {
			return &notStopped{what, e}
		}
		return nil
	}
}

// notStopped is the error of a stop that the warden did not carry out.
type notStopped struct {
	what string
	why  *api.Error
}

func (e *notStopped) Error() string {
	return e.what + " could not be stopped: " + strings.TrimSuffix(e.why.Message, ".")
}
func (e *notStopped) Unwrap() error { return e.why }

// fetch gets a version of the extension at address, the highest when
// version is "", and checks it; nil, with the reason in the report, when it
// cannot be fetched.
func fetch(r *console.Run, address, version string) (*extension.Fetched, manifest.Report) {
	return extension.Git{Env: r.Env.Environ(), Clock: r.Env.Clock}.Get(r.Env.Layout, address, version, checkHost(r))
}

// Update updates one extension, or every one, to its latest
// version, or takes one back to its previous version; it asks only for
// what the new version adds.
func Update(r *console.Run, c console.Command, p console.Parsed) int {
	_, back := p.Flags["back"]
	switch {
	case len(p.Args) > 1:
		return r.Usage(&c, "unexpected argument %q", p.Args[1])
	case back && len(p.Args) == 0:
		return r.Usage(&c, "option --back: name the extension to take back")
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	names := p.Args
	if len(names) == 0 {
		for _, x := range extension.List(r.Env.Layout, host(r)) {
			names = append(names, x.Name)
		}
	}
	if len(names) == 0 {
		return r.Result("No extensions installed.")
	}
	var done []string
	var failed []*api.Error
	code := api.ExitOK
	for _, name := range names {
		said, e := update(r, name, back)
		switch {
		case e == nil:
			done = append(done, said)
		case r.JSON && len(names) > 1:
			failed = append(failed, e) // one answer for all of them, below
		default:
			code = r.PrintError(e)
		}
	}
	if len(failed) > 0 {
		// One error says how each ended, a line each: those that failed, then
		// what was done to the others.
		var lines []string
		for _, e := range failed {
			lines = append(lines, console.Failure(e).Message)
		}
		r.EmitError(&api.Error{Code: failed[0].Code, Exit: api.ExitError, Message: strings.Join(append(lines, done...), ". ")})
		return api.ExitError
	}
	if len(done) > 0 {
		r.Result("%s", strings.Join(done, "\n"))
	}
	return code
}

// update updates one extension, or takes it back, and says what
// it did.
func update(r *console.Run, name string, back bool) (string, *api.Error) {
	x, e := open(r, name)
	if e != nil {
		return "", e
	}
	if x.Record.Source.Kind == extension.FromFolder {
		if x.Rests {
			told(r, name, false) // what of it still runs is stopped
		}
		if x.Manifest == nil {
			return "", failure("%s cannot be used: %s", name, strings.TrimSuffix(x.Problem+"; "+x.Fix, "; "))
		}
		if back {
			return "", failure("%s runs in place from %s and has no previous version", name, r.Home(x.Record.Source.Address))
		}
		said := fmt.Sprintf("%s runs in place from %s; a change there takes effect at once", name, r.Home(x.Record.Source.Address))
		if x.Manifest.Messages != nil && x.Record.Messages != nil {
			// What it takes from the inbox is kept with it, and read again here.
			if _, e := messagesReady(r, name, "changed"); e != nil {
				return "", e
			}
			s := x.Record.Messages.Under(x.Manifest.Messages)
			s.Subscribe, s.Inbox = x.Manifest.Messages.Subscribe, x.Manifest.Inbox
			if err := extension.SaveSending(r.Env.Layout, r.Env.Clock, name, s); err != nil {
				return "", failure("%s was not changed: %v", name, err)
			}
			defer told(r, name, x.Manifest.Service != nil) // once it is prepared, below
		}
		if x.Manifest.Messages == nil && x.Record.Messages != nil {
			if _, e := messagesReady(r, name, "changed"); e != nil {
				return "", e
			}
			if e := deliver(r, name, nil, "", "", false); e != nil {
				return "", failure("%s was not changed: %s", name, strings.TrimSuffix(e.Error(), "."))
			}
			if err := extension.DropSending(r.Env.Layout, r.Env.Clock, name); err != nil {
				return "", failure("%s was not changed: %v", name, err)
			}
			defer told(r, name, x.Manifest.Service != nil)
		}
		if m := x.Manifest.Messages; m != nil {
			s := x.Record.Sending()
			if x.Record.Messages == nil || manifest.Takes(m.Subscribe, manifest.TakesMessage) && !s.From.All && len(s.From.Folders) == 0 ||
				m.Send != "" && len(s.Folders) == 0 {
				said += fmt.Sprintf("; run 'nestbox extensions set %s' to choose where its messages go and who may send to it", name)
			}
		}
		if x.Manifest.Report != nil && x.Record.Report == nil {
			said += fmt.Sprintf("; run 'nestbox extensions set %s' to choose whether it gets a report of this host", name)
		}
		if x.ServiceHeld() {
			said += fmt.Sprintf("; its background service runs once you allow it: run 'nestbox extensions set %s'", name)
		}
		if x.Manifest.Service != nil {
			defer told(r, name, true) // its service starts again with what is in the folder now
		}
		if len(x.Manifest.Environment) == 0 {
			return said + ".", nil
		}
		return prepareAgain(r, x, said)
	}
	if err := extension.Settle(r.Env.Layout, name); err != nil {
		return "", failure("%s stays at version %s: %v", name, x.Record.Version, err)
	}
	from, to := x.Record.Version, x.Record.Previous
	var rep manifest.Report
	var f *extension.Fetched
	switch {
	case back && to == "":
		return "", failure("%s has no previous version to go back to", name)
	case back: // it was prepared, and is not prepared again
		rep = manifest.CheckPrepared(r.Env.Layout.ExtensionVersion(name, to), checkHost(r), x.Record.PreviousEnvironment)
	default:
		if f, rep = fetch(r, x.Record.Source.Address, ""); f != nil {
			defer f.Discard()
			to = f.Version
		}
		if f != nil && to == from && x.Problem == manifest.EnvMissing && x.Manifest != nil {
			if x.Record.Messages != nil || x.Record.Report != nil || x.Manifest.Service != nil {
				defer told(r, name, x.Manifest.Service != nil)
			}
			return prepareAgain(r, x, fmt.Sprintf("%s is up to date (version %s)", name, from))
		}
		if f != nil && to == from && x.Problem != "" {
			return "", failure("%s is up to date (version %s) but cannot be used: %s", name, from, strings.TrimSuffix(x.Problem+"; "+x.Fix, "; "))
		}
		if f != nil && to == from {
			return fmt.Sprintf("%s is up to date (version %s).", name, from), nil
		}
		if f != nil && extension.Earlier(to, from) { // a tag was deleted: no quiet step back
			return "", failure("%s stays at version %s: the highest version tag of its repository is v%s, an earlier one", name, from, to)
		}
	}
	if !rep.OK() {
		return "", failure("%s stays at version %s: %s", name, from, strings.Join(rep.Problems, "; "))
	}
	had, has := x.Record.Messages != nil, rep.Manifest.Messages != nil
	var in extension.DeliveryReply
	if had || has {
		var e *api.Error
		if in, e = messagesReady(r, name, "changed"); e != nil {
			return "", e
		}
	}
	rec, a, ok, e := askNew(r, x, rep.Manifest, to, in)
	switch {
	case e != nil:
		return "", e
	case !ok:
		return r.Cancelled(), nil
	}
	rec.Report = chosen(a, x.Record.Report, r.Env.Clock.Now())
	service := x.Manifest != nil && x.Manifest.Service != nil || rep.Manifest.Service != nil
	defer told(r, name, service) // also after a failure: its commands run again, a message tried meanwhile waits, a service stopped starts
	st := steps(r)
	st.BeforeData = func(name string) error {
		runs := x.Manifest != nil && x.Manifest.Service != nil
		what := "its commands"
		if runs {
			what = "its background service"
		}
		err := stopService(r, what)(name)
		var e *api.Error
		if errors.As(err, &e) && e.Exit == api.ExitWardenDown && !runs {
			return nil // nothing of it runs without a warden
		}
		return err
	}
	if err := st.Update(name, rec, rep.Manifest, from, f); err != nil {
		var np *extension.NotPrepared
		if errors.As(err, &np) {
			return "", failure("%s stays at version %s: version %s: %s", name, from, to, err.Error())
		}
		return "", failure("%s stays at version %s: %v", name, from, err)
	}
	record(r, "extension.update", "an extension's version was changed", name, "from", from, "to", to)
	left := ""
	switch {
	case has:
		left = setUpMessages(r, name, rep.Manifest, a, x.Record.Messages) // only what was asked
	case had && !has:
		if e := deliver(r, name, nil, "", "", false); e != nil {
			left = "the folders' subscriptions that name it were not changed (" + strings.TrimSuffix(e.Error(), ".") + ")"
		}
	}
	if left != "" {
		return "", failure("%s is at version %s now, but %s", name, to, left)
	}
	if back {
		return fmt.Sprintf("%s went back from version %s to %s, with its data as it was.", name, from, to), nil
	}
	return fmt.Sprintf("%s was updated from version %s to %s; 'nestbox extensions update %s --back' goes back.", name, from, to, name), nil
}

// prepareAgain prepares an installed extension again where it is, and says
// so after said.
func prepareAgain(r *console.Run, x *extension.Installed, said string) (string, *api.Error) {
	env, err := steps(r).PrepareAgain(x)
	var np *extension.NotPrepared
	switch {
	case errors.As(err, &np):
		return "", failure("%s; its environment was not prepared: %v", said, err)
	case err != nil:
		return "", failure("%s was not changed: %v", x.Name, err)
	}
	record(r, "extension.prepare", "an extension's environment was prepared", x.Name, "environment", env)
	return fmt.Sprintf("%s; its environment was prepared with %s.", said, env), nil
}

// askNew carries the settings and what Claude may run over to the manifest
// m of version, and asks, in the menu, only when m has an action or a
// setting without a value that the record does not know, or sends or takes
// messages it did not; in is where its messages come in now. false:
// cancelled.
func askNew(r *console.Run, x *extension.Installed, m *manifest.Manifest, version string, in extension.DeliveryReply) (extension.Record, extask.Answers, bool, *api.Error) {
	rec, y, now, missing, asks := extask.Carry(x, m)
	if !asks {
		return rec, now, true, nil
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return rec, now, false, failure("The current folder cannot be read: %v", err)
	}
	r.Prose().Heading(fmt.Sprintf("%s %s adds", x.Name, version))
	if m.Report != nil && x.Record.Report == nil {
		sayReport(r, m.Report.Proposed())
	}
	if extask.GainsService(x, m) {
		r.Prose().Line(2, 4, extask.ServiceText)
	}
	ask := asker(r, dir)
	ask.Gains = true
	ask.Done = "Update " + x.Name
	ask.Heard(in)
	a, ok, shown := menu(r, ask, x.Name, m, y)
	switch {
	case shown:
		rec.Settings, rec.Allowed = a.Settings, a.Allowed
		return rec, a, ok, nil
	case missing != "":
		return rec, now, false, &api.Error{Code: "no_menu", Exit: api.ExitError, Message: fmt.Sprintf("%s needs a value for %q, "+
			"which is given in a menu, and this terminal cannot show one; run 'nestbox extensions update %s' in a terminal window", x.Name, missing, x.Name)}
	}
	if now.Sending != nil {
		now.Delivery, now.Every = ask.Present(now.Sending.Folders)
	}
	r.Prose().Fields(ask.Rows(m, now))
	r.Prose().Blank()
	r.Hear()
	return rec, now, ask.Yes(fmt.Sprintf("Update %s with these settings?", x.Name)), nil
}
