package extcmd

import (
	"fmt"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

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
		all, e := find(r, "")
		if e != nil {
			return r.PrintError(e)
		}
		for _, x := range all {
			names = append(names, x.Name)
		}
	}
	if len(names) == 0 {
		return r.Result("No extensions installed.")
	}
	var done []string
	var failed []*api.Error
	var made standing
	code := api.ExitOK
	for _, name := range names {
		s, e := update(r, name, back)
		switch {
		case e == nil:
			done, made = append(done, s.said), s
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
	if len(names) == 1 && len(done) == 1 && made.reply != nil && r.JSON {
		return r.Changed(made.said, made.reply)
	}
	if len(done) > 0 {
		r.Result("%s", strings.Join(done, "\n"))
	}
	return code
}

// update updates one extension, or takes it back, and says what
// it did.
func update(r *console.Run, name string, back bool) (standing, *api.Error) {
	l, e := look(r, extension.LookArgs{Extension: name, Update: !back, Back: back})
	if e != nil {
		return standing{}, notMade(noneOf(e, name), "nothing was changed")
	}
	if l.Nothing != "" {
		return standing{said: l.Nothing}, nil
	}
	made := false
	defer func() {
		if !made {
			leave(r, l)
		}
	}()
	x := l.installed(r)
	m, e := l.manifest(r)
	if e != nil {
		return standing{}, e
	}
	had, has := x.Record.Messages != nil, m.Messages != nil
	var in extension.DeliveryReply
	if had || has {
		if in, e = messagesReady(r, name, "changed"); e != nil {
			return standing{}, e
		}
	}
	was, _ := manifest.Parse([]byte(l.Agreed), r.Env.Version)
	g := extension.Gain(x, was, m)
	y := x.With(m, g.Record)
	c := extension.UpdateContent{Extension: name, Back: back, Look: l.Look}
	var typed map[string]string
	var a extask.Answers
	if len(g.Labels)+len(g.Permissions) > 0 {
		var ok bool
		if a, ok, e = askNew(r, y, m, g, l.Version, in); e != nil {
			return standing{}, e
		} else if !ok {
			return standing{said: r.Cancelled()}, nil
		}
		var to extension.Record
		to, typed, c.Secrets = chosenIn(g.Record, m, a)
		c.Choices = extension.Between(y, to)
	}
	var to lists
	sends := a.Sending != nil && m.Messages != nil && m.Messages.Send != "" // only what was asked
	if sends {
		if to, e = listsFor(r, name, x.Record.Sending().Folders, a, "changed"); e != nil {
			return standing{}, e
		}
	}
	made = true
	s, e := change(r, extension.KindUpdate, c, give(r, typed))
	if e != nil {
		return standing{}, e
	}
	if s.State != "applied" {
		s.also(to.waiting())
		return s, nil
	}
	left := ""
	switch {
	case sends:
		said, e := to.write(r)
		if e != nil {
			return standing{}, failure("%s is at version %s now. %s", name, l.Version, strings.TrimSuffix(e.Error(), "."))
		}
		s.also(said)
	case had && !has:
		if _, e := deliver(r, extension.DeliveryArgs{Extension: name}); e != nil {
			left = "the items of the delivery lists that name it were not changed (" + strings.TrimSuffix(e.Error(), ".") + ")"
		}
	}
	if left != "" {
		return standing{}, failure("%s is at version %s now, but %s", name, l.Version, left)
	}
	return s, nil
}

// askNew asks for what the manifest m brings anew, in the menu, which shows that alone;
// y is the extension as it would be, in is where its messages come in now. false:
// cancelled.
func askNew(r *console.Run, y *extension.Installed, m *manifest.Manifest, g extension.Gained, version string, in extension.DeliveryReply) (extask.Answers, bool, *api.Error) {
	var a extask.Answers
	dir, err := r.Env.Getwd()
	if err != nil {
		return a, false, failure("The current folder cannot be read: %v", err)
	}
	r.Prose().Heading(fmt.Sprintf("%s %s adds", y.Name, version))
	for _, p := range g.Permissions {
		r.Prose().Line(2, 4, p)
	}
	ask := asker(r, dir)
	ask.Gains, ask.Service, ask.New = true, g.Service, append([]string{}, g.Labels...)
	ask.Done = "Update " + y.Name
	ask.Heard(in)
	a, ok, shown := menu(r, ask, y.Name, m, y)
	if shown {
		return a, ok, nil
	}
	a = ask.Now(m, y)
	if missing := lacks(y, m); missing != "" {
		return a, false, &api.Error{Code: "no_menu", Exit: api.ExitError, Message: fmt.Sprintf("%s needs a value for %q, "+
			"which is given in a menu, and this terminal cannot show one; run 'nestbox extensions update %s' in a terminal window", y.Name, missing, y.Name)}
	}
	r.Prose().Fields(ask.Rows(m, a))
	r.Prose().Blank()
	r.Hear()
	return a, ask.Yes(fmt.Sprintf("Update %s with these settings?", y.Name)), nil
}

// lacks is the question of the first choice of y that has no value and needs one; "" for
// none.
func lacks(y *extension.Installed, m *manifest.Manifest) string {
	for _, s := range m.Settings {
		if _, ok := y.Value(s); !ok && !s.Optional {
			return s.Ask
		}
	}
	if m.Messages != nil && m.Messages.Send != "" && len(y.Record.Sending().Folders) == 0 {
		return manifest.MessagesCapability.Row("messages.folders").Label
	}
	return ""
}
