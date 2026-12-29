package extcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extask"
	"nestbox/internal/extension"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// List lists the installed extensions.
func List(r *console.Run, c console.Command, p console.Parsed) int {
	if len(p.Args) > 0 {
		return r.Usage(&c, "unknown command %q", c.Name+" "+p.Args[0])
	}
	resp, err := r.Call(extension.OpList, extension.ListArgs{})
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
		s := e.Service
		if s == nil {
			continue
		}
		o.Blank()
		switch {
		case s.State == extension.ServiceRunning && s.Since != nil:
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

// record records a change of the extensions.
func record(r *console.Run, op, message, name string, attrs ...any) {
	const fileBytes = 10 << 20
	sink, err := logx.OpenFile(r.Env.Layout.InstallLog(), r.Env.Clock, fileBytes)
	if err != nil {
		return // the change is made; only its record is missing
	}
	defer sink.Close()
	logx.New(sink, r.Env.Clock, logx.NewLevels(), "extensions").Info(op, message, append([]any{"extension", name}, attrs...)...)
}

// Add adds an extension: it shows what it is, then the menu of
// its settings and of what Claude may run, which adds it from its row. A
// terminal that cannot show the menu asks one yes or no with the defaults.
// Nothing is written before.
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
	src, ok := extension.SourceOf(p.Args[0], r.Env.Layout.Home, dir)
	if !ok {
		return r.PrintError(notListed(p.Args[0]))
	}
	_, byName := extension.ListAvailable().Find(p.Args[0])
	var f *extension.Fetched
	var rep manifest.Report
	if src.Kind == extension.FromGit {
		if f, rep = fetch(r, src.Address, ""); f == nil {
			return notInstallable(r, src.Shown(), rep)
		}
		defer f.Discard()
	} else {
		rep = manifest.Check(src.Address, checkHost(r))
	}
	if !rep.OK() {
		return notInstallable(r, r.Home(src.Shown()), rep)
	}
	m := rep.Manifest
	if byName && m.Name != p.Args[0] {
		return r.PrintError(unusable("%s cannot be installed: the list names it %q and its manifest %q", src.Shown(), p.Args[0], m.Name))
	}
	name := m.Name
	if as := p.Flags["as"]; len(as) > 0 {
		name = as[len(as)-1]
		if err := manifest.CheckName(name); err != nil {
			return r.Usage(&c, "option --as: %v", err)
		}
	}
	why, err := nameTaken(r, name)
	if err != nil {
		var e *api.Error
		if errors.As(err, &e) {
			told := *e
			told.Message = strings.TrimSuffix(e.Message, ".") + "; nothing was added."
			return r.PrintError(&told)
		}
		return failed(r, name+" was not added", err)
	}
	if why != "" {
		return r.PrintError(&api.Error{Code: "name_taken", Exit: api.ExitError,
			Message: why + "; run 'nestbox extensions add " + console.TypedPath(p.Args[0]) + " --as <name>' to give it another name"})
	}
	ask := asker(r, dir)
	if m.Messages != nil {
		d, e := messagesReady(r, name, "added")
		if e != nil {
			return r.PrintError(e)
		}
		ask.Heard(d)
	}
	describe(r, name, src, rep)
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
	now := r.Env.Clock.Now().UTC()
	rec := extension.Record{Source: src, Settings: a.Settings, Allowed: a.Allowed, Report: chosen(a), Added: now,
		ServiceAsked: m.Service != nil}
	taken := ""
	err = steps(r).Install(name, rec, m, f, func() error {
		var err error
		if taken, err = nameTaken(r, name); taken != "" { // added by another terminal meanwhile
			return errors.New(taken)
		}
		return err
	})
	var np *extension.NotPrepared
	switch {
	case taken != "":
		return r.PrintError(&api.Error{Code: "name_taken", Exit: api.ExitError, Message: taken})
	case errors.As(err, &np):
		return r.PrintError(unusable("%s cannot be installed: %v", name, err))
	case err != nil:
		return failed(r, name+" was not added", err)
	}
	record(r, "extension.add", "an extension was added", name, "source", src.Shown(), "version", m.Version)
	left := setUpMessages(r, name, m, a, nil)
	if m.Messages != nil || m.Report != nil || m.Service != nil {
		told(r, name, m.Service != nil)
	}
	if left != "" {
		return r.PrintError(failure("%s was added, but %s", name, left))
	}
	first := ""
	if rec.Report != nil && rec.Report.On {
		first = "first report"
	}
	if len(m.Commands) == 0 {
		return finish(r, name, first, name+" was added.")
	}
	return finish(r, name, first, fmt.Sprintf("%s was added; run 'nestbox help %s' to see its commands.", name, name))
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

// notListed is the error of a name that is not on the list of extensions.
func notListed(name string) *api.Error {
	msg := fmt.Sprintf("no extension named %q is listed", name)
	if names := extension.ListAvailable().Names(); len(names) > 0 {
		msg += " (listed: " + strings.Join(names, ", ") + ")"
	}
	return &api.Error{Code: "not_listed", Exit: api.ExitError,
		Message: msg + "; one that is not listed is added by its repository's address or its folder (./" + name + ")"}
}

// notInstallable says why an extension cannot be added.
func notInstallable(r *console.Run, what string, rep manifest.Report) int {
	if rep.Manifest != nil {
		what = rep.Manifest.Name + " " + rep.Manifest.Version
	}
	if len(rep.Problems) > 1 && !r.JSON {
		r.Say("%s has %d problems:", what, len(rep.Problems))
		for _, s := range rep.Problems {
			r.Out.Line(2, 4, s)
		}
		r.Errf("%s cannot be installed", what)
		return api.ExitError
	}
	return r.PrintError(unusable("%s cannot be installed: %s", what, strings.Join(rep.Problems, "; ")))
}

// nameTaken says why an extension cannot have the name; "" when it can. The error is
// that the warden cannot say.
func nameTaken(r *console.Run, name string) (string, error) {
	if why := ownWord(r, name); why != "" {
		return why, nil
	}
	switch _, err := (rows{r}).Row(name); {
	case err == nil:
		return alreadyInstalled(name), nil
	case !errors.Is(err, extension.ErrNotInstalled):
		return "", err
	}
	return "", nil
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

// describe shows what an extension is before anything is asked.
func describe(r *console.Run, name string, src extension.Source, rep manifest.Report) {
	data := ""
	if extension.Data(r.Env.Layout, name) {
		data = extension.DataAt(r.Env.Layout, name, r.Home)
	}
	x := &extension.Listed{Name: name}
	extask.Describe(r.Prose(), name, src, rep.Manifest, rep.Environment, r.Home(src.Shown()), data,
		func(c manifest.Command) string { return console.ShortForm(commandOf(x, extension.ListedOf(c))) })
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

// open opens the extension a command names, or says there is none.
func open(r *console.Run, name string) (*extension.Installed, *api.Error) {
	row, e := rows{r}.row(name)
	switch {
	case e != nil && (e.Code == api.CodeNotFound || e.Code == console.CodeNotInstalled):
		return nil, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("no extension named %q; run 'nestbox extensions' to list them", name)}
	case e != nil:
		return nil, e
	}
	x := extension.Look(r.Env.Layout, host(r), name, row.Row)
	x.Stand.Report.Reason = row.ReportReason
	return x, nil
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
	x, e := open(r, p.Args[0])
	switch {
	case e != nil:
		return r.PrintError(e)
	case x.Manifest == nil:
		if x.Rests {
			told(r, x.Name, false) // what of it still runs is stopped
		}
		return cannotBeUsed(r, x.Name, x.Unusable())
	}
	dir, err := r.Env.Getwd()
	if err != nil {
		return failed(r, "The current folder cannot be read", err)
	}
	m := x.Manifest
	if len(m.Settings) == 0 && m.Messages == nil && m.Report == nil && m.Service == nil && !slices.ContainsFunc(m.Commands, func(c manifest.Command) bool { return c.Kind == manifest.Action && c.Disabled == "" }) {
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
		r.Prose().Line(2, 4, extask.ServiceText)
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
	a, ok, shown := menu(r, asks, x.Name, m, x)
	switch {
	case !shown:
		return noMenu(r, "the settings of "+x.Name+" are changed in a menu", "extensions set "+x.Name)
	case !ok:
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	}
	first, code := set(r, x, m, a)
	if code != nil {
		return *code
	}
	if a.Sending != nil && m.Messages.Send != "" { // else nobody was asked where its messages come in
		e = deliverAs(r, x.Name, a)
	}
	// Once the locks are let go: a program is not run while they are held.
	if a.Sending != nil || a.Report != nil || m.Service != nil {
		told(r, x.Name, m.Service != nil)
	}
	if e != nil {
		return r.PrintError(failure("%s was changed, but the folders' delivery lists were not: %s; run 'nestbox extensions set %s' again",
			x.Name, strings.TrimSuffix(e.Error(), "."), x.Name))
	}
	return finish(r, x.Name, first, x.Name+" was changed.")
}

// set writes the answers of an installed extension's menu into its record. It
// gives what of its report is tried next, "" when there is nothing to wait
// for; the exit code says it was not written.
func set(r *console.Run, x *extension.Installed, m *manifest.Manifest, a extask.Answers) (first string, code *int) {
	stop := func(n int) (string, *int) { return "", &n }
	unlock, err := extension.TryLockExtension(r.Env.Layout, x.Name) // an update being prepared would write over it
	if err != nil {
		return stop(r.PrintError(failure("%v", err)))
	}
	defer unlock()
	release, err := extension.Lock(r.Env.Layout, r.Env.Clock)
	if err != nil {
		return stop(failed(r, x.Name+" was not changed", err))
	}
	defer release()
	now, e := open(r, x.Name)
	if e != nil {
		return stop(r.PrintError(e))
	}
	if now.Manifest == nil || now.Record.Version != x.Record.Version {
		// The answers were given for the version the menu showed.
		return stop(r.PrintError(failure("%s was updated meanwhile and is not changed; run 'nestbox extensions set %s' again", x.Name, x.Name)))
	}
	rec := now.Record
	rec.Settings, rec.Allowed = a.Settings, a.Allowed
	if a.ServiceOff != nil {
		rec.ServiceOff, rec.ServiceAsked = *a.ServiceOff, true
	}
	if a.Sending != nil {
		s, err := sendingOf(r, x.Name, a, rec.Messages)
		if err != nil {
			return stop(failed(r, x.Name+" was not changed", err))
		}
		rec.Messages = &s
	}
	old := rec.Report
	rec.Report = chosen(a)
	switch {
	case rec.Report == nil || !rec.Report.On:
	case old == nil || !old.On:
		first = "first report"
	case now.NotTaken() != "":
		first = "report"
	}
	settings, err := extension.SaveSecrets(r.Env.Layout, x.Name, m, rec.Settings)
	if err == nil {
		rec.Settings = settings
		err = rows{r}.Write(x.Name, now.Revision, &rec)
	}
	if err != nil {
		return stop(failed(r, x.Name+" was not changed", err))
	}
	record(r, "extension.set", "an extension's settings were changed", x.Name)
	return first, nil
}

// Remove takes an extension away after a yes; its data stays.
func Remove(r *console.Run, c console.Command, p console.Parsed) int {
	if code, ok := r.OneArgument(c, p); !ok {
		return code
	}
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	x, e := open(r, p.Args[0])
	if e != nil {
		return r.PrintError(e)
	}
	kept := ""
	if extension.Data(r.Env.Layout, x.Name) {
		kept = "its data is kept in " + extension.DataAt(r.Env.Layout, x.Name, r.Home)
	}
	ask := fmt.Sprintf("Remove %s?", x.Name)
	if kept != "" {
		ask += " " + strings.ToUpper(kept[:1]) + kept[1:] + "."
	}
	r.Hear()
	if !asker(r, "").Yes(ask) {
		r.Say("%s", r.Cancelled())
		return api.ExitOK
	}
	unlock, err := extension.TryLockExtension(r.Env.Layout, x.Name)
	if err != nil {
		return r.PrintError(failure("%v", err))
	}
	defer unlock()
	switch now, err := (rows{r}).Row(x.Name); { // the question may have stood for long
	case errors.Is(err, extension.ErrNotInstalled) || err == nil && now.Revision != x.Revision:
		return failed(r, x.Name+" was not removed", extension.ErrChanged)
	case err != nil:
		return failed(r, x.Name+" was not removed", err)
	}
	if x.Record.Messages != nil {
		// The items of the delivery lists that name it go first: nestbox writes them.
		if _, e := messagesReady(r, x.Name, "removed"); e != nil {
			return r.PrintError(e)
		}
		if e := deliver(r, x.Name, nil, "", "", false); e != nil {
			return r.PrintError(failure("%s was not removed: the items of the delivery lists that name it were not changed: %s",
				x.Name, strings.TrimSuffix(e.Error(), ".")))
		}
	}
	service := x.Manifest != nil && x.Manifest.Service != nil || x.Record.ServiceAsked
	if service {
		// Stopped before its files go; one that cannot be stopped now stops
		// once nestbox runs, told below.
		_ = stopService(r, "its background service")(x.Name)
	}
	release, err := extension.Lock(r.Env.Layout, r.Env.Clock)
	if err != nil {
		told(r, x.Name, service) // the service stopped above starts again at once
		return failed(r, x.Name+" was not removed", err)
	}
	defer release()
	err = rows{r}.Write(x.Name, x.Revision, nil) // first, so that its commands are gone at once
	if err == nil {
		err = extension.Remove(r.Env.Layout, x.Name)
	}
	if err != nil {
		told(r, x.Name, service) // what is left of it runs as it is, its service again at once
		return failed(r, x.Name+" was not removed whole", err)
	}
	record(r, "extension.remove", "an extension was removed", x.Name)
	told(r, x.Name, service) // also without a manifest: a service the keeper holds is stopped
	if kept != "" {
		return r.Result("%s was removed; %s.", x.Name, kept)
	}
	return r.Result("%s was removed.", x.Name)
}
