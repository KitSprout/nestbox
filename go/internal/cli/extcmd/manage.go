package extcmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// List lists the installed extensions.
func List(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unknown command %q", c.Name+" "+p.Args[0])
	}
	resp, err := r.Call(extension.OpList, extension.ListArgs{Look: true})
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		if resp.Error != nil {
			resp.Error = listRefused(resp.Error)
		}
		return r.Refused(resp)
	}
	code := r.ShowList(c, resp.Data)
	if r.Verbose && code == api.ExitOK && !r.JSON && !r.Quiet {
		var l extension.Listing
		if err := json.Unmarshal(resp.Data, &l); err != nil {
			return failed(r, "The extensions cannot be shown", err)
		}
		services(r, l)
	}
	return code
}

// services shows, under the list, how each background service stands: since
// when it runs and its last lines, or how its last run ended.
func services(r *console.Run, l extension.Listing) {
	o := r.Prose()
	for _, e := range l.Rows {
		if e.Inbox != nil && len(e.Inbox.Sender) > 0 {
			o.Blank()
			o.Line(0, 0, fmt.Sprintf("%s carries messages to people elsewhere and says of each sender: %s", e.Name, strings.Join(e.Inbox.Sender, ", ")))
		}
		if why := manifest.SkippedText(e.Skipped); why != "" {
			o.Blank()
			o.Line(0, 0, e.Name+" goes without "+why)
		}
		if h := e.Health; h != nil {
			o.Blank()
			said := e.Name + " is being checked"
			if h.At != nil {
				said = fmt.Sprintf("%s said at %s: %s", e.Name, textfmt.Time(*h.At, nil), h.State)
				if h.Message != "" {
					said += ", " + h.Message
				}
			}
			o.Line(0, 0, said)
		}
		s := e.Service
		if s == nil {
			continue
		}
		o.Blank()
		switch {
		case s.State == ipc.StateHeld && s.Reason == extension.HoldNotAllowed:
			o.Heading(fmt.Sprintf("%s: its background service is held until you allow it; run 'nestbox extensions update %s', which asks", e.Name, e.Name))
			continue
		case s.State == ipc.StateRunning && s.Since != nil:
			o.Heading(fmt.Sprintf("%s: its background service runs since %s", e.Name, textfmt.Time(*s.Since, nil)))
		case s.LastEnd != nil:
			how := "by a signal"
			switch c := s.LastEnd.ExitCode; {
			case s.LastEnd.Refused():
				how = "as its program could not be started"
			case c != nil:
				how = fmt.Sprintf("with exit code %d", *c)
			}
			o.Heading(fmt.Sprintf("%s: its background service ended at %s %s", e.Name, textfmt.Time(s.LastEnd.At, nil), how))
		default:
			state := s.State
			if why := textfmt.StateReasons[s.Reason]; why != "" {
				state += ", " + why
			}
			o.Heading(fmt.Sprintf("%s: its background service is %s", e.Name, state))
		}
		var got extension.ServiceLines
		if ask(r, extension.OpServiceLines, extension.ServiceArgs{Extension: e.Name}, &got) == nil {
			for _, line := range got.Lines {
				o.Line(2, 2, line)
			}
		}
	}
}

func failed(r *console.Run, what string, err error) int {
	return r.PrintError(failure("%s: %v.", what, err))
}

// Add adds an extension: it shows what it is, then the menu of
// its settings and of what Claude may run, which adds it from its row. A
// terminal that cannot show the menu asks one yes or no with the defaults.
// Nothing of it is run before.
func Add(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return failed(r, "The current folder cannot be read", err)
	}
	as := last(p, "as")
	if as != "" {
		if err := manifest.CheckName(as); err != nil {
			return r.Usage(&c, "option --as: %v", err)
		}
	}
	l, e := look(r, extension.LookArgs{Source: extension.Text(p.Args[0]), Name: as, Dir: extension.Text(dir), Words: r.OwnWords})
	switch {
	case e != nil && e.Code == codeTaken:
		return r.PrintError(&api.Error{Code: e.Code, Exit: e.Exit, Message: strings.ToLower(e.Message[:1]) + strings.TrimSuffix(e.Message[1:], ".") +
			"; run 'nestbox extensions add " + console.TypedPath(p.Args[0]) + " --as <name>' to give it another name"})
	case e != nil:
		return r.PrintError(notMade(e, "nothing was added"))
	case len(l.Problems) > 0:
		return notInstallable(r, l.Title, l.Problems)
	}
	made := false
	defer func() {
		if !made {
			leave(r, l)
		}
	}()
	m, e := l.manifest(r)
	if e != nil {
		return r.PrintError(e)
	}
	name := l.Name
	ask := asker(r, dir)
	if m.Messages != nil {
		d, e := messagesReady(r, name, "added")
		if e != nil {
			return r.PrintError(e)
		}
		ask.Heard(d)
	}
	x := &extension.Listed{Name: name}
	extask.Describe(r.Prose(), name, l.Source, m, m.Env(l.Environment), r.Home(l.Source.Shown()), l.Data,
		func(c manifest.Command) string { return console.ShortForm(commandOf(x, extension.ListedOf(c))) })
	a, ok, shown := menu(r, ask, name, m, nil)
	if !shown {
		var missing []string
		if a, missing = ask.Defaults(m); len(missing) > 0 {
			again := "extensions add " + console.TypedPath(p.Args[0])
			if name != m.Name {
				again += " --as " + name
			}
			return noMenu(r, fmt.Sprintf("%s needs a value for %q, which is given in a menu", name, missing[0]), again)
		}
		r.Prose().Blank()
		r.Prose().Fields(ask.Rows(m, a))
		r.Prose().Blank()
		r.Hear()
		ok = ask.Yes(fmt.Sprintf("Add %s with these settings?", name))
	}
	if !ok {
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	}
	was := extension.Told(r.Env.Layout.Home, r.Env.Version, name, extension.Row{Record: extension.Defaults(m, r.Env.Layout.Home, dir)}, l.New, nil)
	to, typed, secrets := chosenIn(was.Record, m, a)
	content := extension.AddContent{Source: l.Source.Address, Name: name, Choices: extension.Between(was, to), Look: l.Look, Secrets: secrets}
	var in lists
	sends := a.Sending != nil && m.Messages.Send != ""
	if sends {
		if in, e = listsFor(r, name, nil, a, "added"); e != nil {
			return r.PrintError(e)
		}
	}
	made = true
	s, e := change(r, extension.KindAdd, content, give(r, typed))
	if e != nil {
		return r.PrintError(e)
	}
	if s.State != "applied" {
		s.also(in.waiting())
		return finish(r, name, "", s)
	}
	if sends {
		said, e := in.write(r)
		if e != nil {
			return r.PrintError(failure("%s was added. %s", name, strings.TrimSuffix(e.Error(), ".")))
		}
		s.also(said)
	}
	first := ""
	if a.Report != nil && a.Report.On {
		first = "first report"
	}
	return finish(r, name, first, s)
}

const codeTaken = "name_taken"

// looked is what the warden found for a menu.
type looked struct{ extension.LookReply }

// look asks for what a menu shows. For an add and an update the version is fetched and
// checked first, with this command's environment.
func look(r *console.Run, a extension.LookArgs) (l looked, e *api.Error) {
	if a.Extension == "" || a.Update || a.Back {
		for _, kv := range r.Env.Environ() {
			a.Environ = append(a.Environ, extension.Text(kv))
		}
	}
	e = ask(r, extension.OpLook, a, &l.LookReply)
	return l, e
}

// leave says that no change is made of what was found.
func leave(r *console.Run, l looked) {
	if l.Look != "" {
		_ = ask(r, extension.OpLookEnd, extension.LookEndArgs{Look: l.Look}, nil)
	}
}

// manifest is the one of the version that is to run.
func (l looked) manifest(r *console.Run) (*manifest.Manifest, *api.Error) {
	m, err := manifest.Parse([]byte(l.New), r.Env.Version)
	if err != nil { // the warden is of another version than this command
		return nil, unusable("%s cannot be read by this command: %v", l.Name, err)
	}
	return m, nil
}

// installed is the extension as the warden tells of it.
func (l looked) installed(r *console.Run) *extension.Installed {
	x := extension.Told(r.Env.Layout.Home, r.Env.Version, l.Name, l.Row, l.Manifest, l.Secrets)
	x.Problem, x.Fix, x.Rests, x.Dir = l.Problem, l.Fix, l.Rests, l.Row.Source.Address
	x.Stand.Report.Reason = l.ReportReason
	return x
}

// chosenIn is the record rec with what a menu's answers choose, and beside it the secret
// settings that were typed, by their keys.
func chosenIn(rec extension.Record, m *manifest.Manifest, a extask.Answers) (to extension.Record, typed map[string]string, keys []string) {
	to, typed = rec, map[string]string{}
	to.Settings, to.Allowed, to.Report, to.HealthEvery = a.Settings, a.Allowed, chosen(a), a.HealthEvery
	if a.ServiceOff != nil {
		to.ServiceOff, to.ServiceAsked = *a.ServiceOff, true
	}
	if a.Sending != nil {
		to.Messages = a.Sending
	}
	for _, s := range m.Settings {
		if v, given := a.Settings[s.Key]; s.Secret && given && v != extension.KeptSecret {
			typed[s.Key], keys = v, append(keys, s.Key)
		}
	}
	return to, typed, keys
}

// give sends the secret settings typed for a change beside it.
func give(r *console.Run, typed map[string]string) func(id string) *api.Error {
	if len(typed) == 0 {
		return nil
	}
	return func(id string) *api.Error {
		return ask(r, extension.OpSecrets, extension.SecretsArgs{ID: id, Values: typed}, nil)
	}
}

// Available lists the extensions that can be added by name.
func Available(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unexpected argument %q", p.Args[0])
	}
	data, err := json.Marshal(extension.ListAvailable())
	if err != nil {
		return failed(r, "The extensions cannot be shown", err)
	}
	return r.ShowList(c, data)
}

// notInstallable says why an extension cannot be added.
func notInstallable(r *console.Run, what string, problems []string) int {
	if len(problems) > 1 && !r.JSON {
		r.Say("%s has %d problems:", what, len(problems))
		for _, s := range problems {
			r.Out.Line(2, 4, s)
		}
		r.Errf("%s cannot be installed", what)
		return api.ExitError
	}
	return r.PrintError(unusable("%s cannot be installed: %s", what, strings.Join(problems, "; ")))
}

// ownWord says that the name is a word of nestbox's own; "" when it is none.
func ownWord(r *console.Run, name string) string {
	if manifest.Reserved(name, r.OwnWords) {
		return fmt.Sprintf("%q is a word of nestbox's own", name)
	}
	return ""
}

func alreadyInstalled(name string) string {
	return fmt.Sprintf("an extension named %q is already installed", name)
}

// menu shows the menu of an extension's settings and of what
// Claude may run, when the terminal can show it, and prints what was chosen;
// x is the installed extension, nil when it is added. shown: false when the
// terminal cannot show it.
func menu(r *console.Run, ask extask.Asker, name string, m *manifest.Manifest, x *extension.Installed) (a extask.Answers, ok, shown bool) {
	screen, restore, ok := r.MenuScreen()
	if !ok {
		return a, false, false
	}
	r.Prose().Blank()
	ask.Keys, ask.Screen = r.Env.Stdin, screen
	a, ok = ask.Menu(name, m, x)
	restore()
	if ok {
		r.Prose().Fields(ask.Rows(m, a))
		r.Prose().Blank()
	}
	return a, ok, true
}

// noMenu refuses a command whose terminal cannot show its menu.
func noMenu(r *console.Run, why, command string) int {
	return r.PrintError(&api.Error{Code: "no_menu", Exit: api.ExitError,
		Message: why + ", and this terminal cannot show one; run 'nestbox " + command + "' in a terminal window"})
}

// asker asks questions where this command writes its own words.
func asker(r *console.Run, dir string) extask.Asker {
	k := extask.Asker{Out: r.Prose(), ReadLine: r.ReadLine, Home: r.Env.Layout.Home, Dir: dir}
	if r.Env.Folders != nil {
		k.Folders = r.Env.Folders()
	}
	return k
}

// open asks for the extension a command names, or says there is none.
func open(r *console.Run, name string) (*extension.Installed, looked, *api.Error) {
	l, e := look(r, extension.LookArgs{Extension: name})
	if e != nil {
		return nil, l, noneOf(e, name)
	}
	return l.installed(r), l, nil
}

// noneOf is e, or that no extension has the name.
func noneOf(e *api.Error, name string) *api.Error {
	if e.Code != api.CodeNotFound && e.Code != console.CodeNotInstalled {
		return e
	}
	return &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
		Message: fmt.Sprintf("no extension named %q; run 'nestbox extensions' to list them", name)}
}

// Set shows the menu of an installed extension's settings and
// of what Claude may run, with the present values, which saves from its
// row.
func Set(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	x, _, e := open(r, p.Args[0])
	switch {
	case e != nil:
		return r.PrintError(e)
	case x.Manifest == nil:
		return cannotBeUsed(r, x.Name, x.Unusable())
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return failed(r, "The current folder cannot be read", err)
	}
	m := x.Manifest
	if len(m.Settings) == 0 && m.Messages == nil && m.Report == nil && m.Service == nil && m.Health == nil && !slices.ContainsFunc(m.Commands, func(c manifest.Command) bool { return c.Kind == manifest.Action && c.Disabled == "" }) {
		return r.Result("%s has nothing to set.", x.Name)
	}
	asks := asker(r, dir)
	asks.Service = m.Service != nil
	if m.Messages != nil {
		d, e := messagesReady(r, x.Name, "changed")
		if e != nil {
			return r.PrintError(e)
		}
		asks.Heard(d)
	}
	r.Prose().Heading(x.Name + ": " + m.Brief)
	if had := x.Record.Report; m.Report != nil && had == nil {
		sayReport(r, m.Report.Proposed())
	} else if m.Report != nil && !had.On {
		sayReport(r, *had)
	}
	if x.ServiceHeld() {
		r.Prose().Line(2, 4, manifest.ServiceCapability.Permission[0])
	}
	// A folder no longer listed is left out of what is shown and kept.
	if r.Env.Folders != nil {
		folders := r.Env.Folders()
		for a, al := range x.Record.Allowed {
			al.Folders = slices.DeleteFunc(slices.Clone(al.Folders), func(f string) bool { return !slices.Contains(folders, f) })
			x.Record.Allowed[a] = al
		}
	}
	if r.Env.Folders != nil && x.Record.Messages != nil {
		folders := r.Env.Folders()
		gone := func(f string) bool { return !slices.Contains(folders, f) }
		x.Record.Messages.Folders = slices.DeleteFunc(slices.Clone(x.Record.Messages.Folders), gone)
		x.Record.Messages.From.Folders = slices.DeleteFunc(slices.Clone(x.Record.Messages.From.Folders), gone)
	}
	had := slices.Clone(x.Record.Sending().Folders)
	a, ok, shown := menu(r, asks, x.Name, m, x)
	switch {
	case !shown:
		return noMenu(r, "the settings of "+x.Name+" are changed in a menu", "extensions set "+x.Name)
	case !ok:
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	}
	var in lists
	sends := a.Sending != nil && m.Messages.Send != "" // else nobody was asked where its messages come in
	if sends {
		if in, e = listsFor(r, x.Name, had, a, "changed"); e != nil {
			return r.PrintError(e)
		}
	}
	first, made, e := set(r, x, m, a)
	if e != nil {
		return r.PrintError(e)
	}
	if made.State != "applied" { // nestbox goes on with it by itself
		made.also(in.waiting())
		return finish(r, x.Name, "", made)
	}
	if sends {
		said, e := in.write(r)
		if e != nil {
			return r.PrintError(failure("%s was changed. %s", x.Name, strings.TrimSuffix(e.Error(), ".")))
		}
		made.also(said)
	}
	return finish(r, x.Name, first, made)
}

// set has what the menu changed made as a change, the secrets typed beside it. It gives
// what of its report is tried next, "" when there is nothing to wait for, and how the
// change stands.
func set(r *console.Run, x *extension.Installed, m *manifest.Manifest, a extask.Answers) (first string, made standing, e *api.Error) {
	to, typed, secrets := chosenIn(x.Record, m, a)
	c := extension.SetContent{Extension: x.Name, Choices: extension.Between(x, to), From: x.Revision, Secrets: secrets}
	switch old := x.Record.Report; {
	case to.Report == nil || !to.Report.On:
	case old == nil || !old.On:
		first = "first report"
	case x.NotTaken() != "":
		first = "report"
	}
	made, e = change(r, extension.KindSet, c, give(r, typed))
	return first, made, e
}

// Remove takes an extension away after a yes; its data stays.
func Remove(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	x, _, e := open(r, p.Args[0])
	if e != nil {
		return r.PrintError(e)
	}
	made, e := propose(r, extension.KindRemove, extension.RemoveContent{Extension: x.Name, From: x.Revision})
	if e != nil {
		return r.PrintError(e)
	}
	r.State(made.Statement)
	r.Hear()
	if !asker(r, "").Yes(fmt.Sprintf("Remove %s?", x.Name)) {
		_ = ask(r, opReject, changeID{ID: made.ID}, nil) // else it expires
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	}
	var before func(string) *api.Error
	if x.Record.Messages != nil {
		// The items of the delivery lists that name it go once it is sure that it can be
		// removed, and before it is.
		before = func(string) *api.Error {
			if now, _, e := open(r, x.Name); e != nil {
				return e
			} else if now.Revision != x.Revision {
				return failure("%s was changed meanwhile, so nothing was changed; ask for the change again", x.Name)
			}
			if _, e := messagesReady(r, x.Name, "removed"); e != nil {
				return e
			}
			if _, e := deliver(r, extension.DeliveryArgs{Extension: x.Name}); e != nil {
				return failure("%s was not removed: the items of the delivery lists that name it were not changed: %s", x.Name, strings.TrimSuffix(e.Error(), "."))
			}
			return nil
		}
	}
	s, e := confirmed(r, made, before)
	if e != nil {
		return r.PrintError(e)
	}
	return finish(r, x.Name, "", s)
}
