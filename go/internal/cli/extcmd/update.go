package extcmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/textfmt"
)

// steps adds, updates and prepares extensions again for this command.
func steps(r *console.Run) extension.Steps {
	return extension.Steps{Lay: r.Env.Layout, Clock: r.Env.Clock, Host: host(r), Environ: r.Env.Environ(), Out: r.Env.Stderr,
		May: func() error { return switchBegan(r) }}
}

// switchUnder is a switch of nestbox to another version that keeps a command
// from writing.
type switchUnder string

func (s switchUnder) Error() string { return string(s) }

// switchBegan looks once more for such a switch, right before something is
// written: it may have begun while a question stood or an extension was
// prepared. The caller holds the extensions' lock, which a conversion takes
// before it reads anything.
func switchBegan(r *console.Run) error {
	if s := console.Converting(r.Env); s != "" {
		return switchUnder(s)
	}
	return nil
}

// notWritten is the error of a change that such a switch kept from being
// written; nil for any other error.
func notWritten(err error, name, what string) *api.Error {
	var s switchUnder
	if !errors.As(err, &s) {
		return nil
	}
	return &api.Error{Code: console.CodeWardenDown, Exit: api.ExitWardenDown, Message: fmt.Sprintf("%s; %s was not %s", s, name, what)}
}

// fetch gets a version of the extension at address, the highest when
// version is "", and checks it; nil, with the reason in the report, when it
// cannot be fetched.
func fetch(r *console.Run, address, version string) (*extension.Fetched, extension.Report) {
	return extension.Git{Env: r.Env.Environ(), Clock: r.Env.Clock}.Get(r.Env.Layout, address, version, host(r))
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
		// "error" is the first one, as a single extension's answer has it;
		// "errors" has each, and "message" what was done to the others.
		errs := make([]api.Error, len(failed))
		for i, e := range failed {
			errs[i] = *e
			errs[i].Message = textfmt.DiagnosticText(e.Message)
		}
		answer := map[string]any{"error": errs[0], "errors": errs, "schema": console.Schema}
		if len(done) > 0 {
			answer["message"] = strings.Join(done, "\n")
		}
		r.EmitJSON(answer)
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
			s.Subscribe = x.Manifest.Messages.Subscribe
			if err := extension.SaveSending(r.Env.Layout, r.Env.Clock, name, s); err != nil {
				return "", failure("%s was not changed: %v", name, err)
			}
			defer tellWarden(r, name) // once it is prepared, below
		}
		if x.Manifest.Messages == nil && x.Record.Messages != nil {
			if _, e := messagesReady(r, name, "changed"); e != nil {
				return "", e
			}
			if e := deliver(r, name, nil); e != nil {
				return "", failure("%s was not changed: %s", name, strings.TrimSuffix(e.Error(), "."))
			}
			if err := extension.DropSending(r.Env.Layout, r.Env.Clock, name); err != nil {
				return "", failure("%s was not changed: %v", name, err)
			}
			defer tellWarden(r, name)
		}
		if m := x.Manifest.Messages; m != nil {
			s := x.Record.Sending()
			if x.Record.Messages == nil || extension.Takes(m.Subscribe, extension.TakesMessage) && !s.From.All && len(s.From.Folders) == 0 ||
				m.Send != "" && len(s.Folders) == 0 {
				said += fmt.Sprintf("; run 'nestbox extensions set %s' to choose where its messages go and who may send to it", name)
			}
		}
		if x.Manifest.Report != nil && x.Record.Report == nil {
			said += fmt.Sprintf("; run 'nestbox extensions set %s' to choose whether it gets a report of this host", name)
		}
		if len(x.Manifest.Environment) == 0 {
			return said + ".", nil
		}
		return prepareAgain(r, x, said)
	}
	from, to := x.Record.Version, x.Record.Previous
	var rep extension.Report
	var f *extension.Fetched
	switch {
	case back && to == "":
		return "", failure("%s has no previous version to go back to", name)
	case back: // it was prepared, and is not prepared again
		rep = extension.CheckPrepared(r.Env.Layout.ExtensionVersion(name, to), host(r), x.Record.PreviousEnvironment)
	default:
		if f, rep = fetch(r, x.Record.Source.Address, ""); f != nil {
			defer f.Discard()
			to = f.Version
		}
		if f != nil && to == from && x.Problem == extension.EnvMissing && x.Manifest != nil {
			if x.Record.Messages != nil || x.Record.Report != nil {
				defer tellWarden(r, name)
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
	if had || has || x.Record.Report != nil || rec.Report != nil {
		defer tellWarden(r, name) // also after a failure: a message tried meanwhile waits
	}
	if err := steps(r).Update(name, rec, rep.Manifest, from, f); err != nil {
		if e := notWritten(err, name, "updated"); e != nil {
			return "", e
		}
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
		if e := deliver(r, name, nil); e != nil {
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
	if e := notWritten(err, x.Name, "changed"); e != nil {
		return "", e
	}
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
func askNew(r *console.Run, x *extension.Installed, m *extension.Manifest, version string, in extension.DeliveryReply) (extension.Record, extask.Answers, bool, *api.Error) {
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
	ask := asker(r, dir)
	ask.Gains = true
	ask.Done, ask.Into, ask.Covered = "Update "+x.Name, in.Into, in.Covered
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
		now.Deliver = slices.ContainsFunc(now.Sending.Folders, func(f string) bool { return slices.Contains(in.Into, f) })
	}
	r.Prose().Fields(ask.Rows(m, now))
	r.Prose().Blank()
	r.Hear()
	return rec, now, ask.Yes(fmt.Sprintf("Update %s with these settings?", x.Name)), nil
}
