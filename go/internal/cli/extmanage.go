package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/extask"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/logx"
	"nestbox/internal/textfmt"
)

// runExtensions lists the installed extensions.
func runExtensions(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unknown command %q", c.Name+" "+p.args[0])
	}
	data, err := json.Marshal(extension.ListAll(r.env.Layout, r.extensionHost()))
	if err != nil {
		return r.extensionFailed("The extensions cannot be shown", err)
	}
	return r.showList(c, data)
}

func (r *run) extensionFailed(what string, err error) int {
	return r.printError(&api.Error{Code: codeExtension, Exit: api.ExitError, Message: what + ": " + err.Error() + "."})
}

// ownTerminal refuses a command that asks a person: run by a session, from a
// script or piped.
func (r *run) ownTerminal() *api.Error {
	if r.env.Terminal && (r.env.FromClaude == nil || !r.env.FromClaude()) {
		return nil
	}
	return &api.Error{Code: api.CodeNotAllowed, Exit: api.ExitNotAllowed,
		Message: "N" + decl.NotOwnTerminal[1:] + "; run it in your own terminal on the host."}
}

// extensionLog records a change of the extensions.
func (r *run) extensionLog(op, message, name string, attrs ...any) {
	const fileBytes = 10 << 20
	sink, err := logx.OpenFile(r.env.Layout.InstallLog(), r.env.Clock, fileBytes)
	if err != nil {
		return // the change is made; only its record is missing
	}
	defer sink.Close()
	logx.New(sink, r.env.Clock, logx.NewLevels(), "extensions").Info(op, message, append([]any{"extension", name}, attrs...)...)
}

// runExtensionsAdd adds an extension: it shows what it is, then the menu of
// its settings and of what Claude may run, which adds it from its row. A
// terminal that cannot show the menu asks one yes or no with the defaults.
// Nothing is written before.
func runExtensionsAdd(r *run, c command, p parsed) int {
	if code, ok := r.oneArgument(c, p); !ok {
		return code
	}
	if e := r.ownTerminal(); e != nil {
		return r.printError(e)
	}
	dir, err := r.getwd()
	if err != nil {
		return r.extensionFailed("The current folder cannot be read", err)
	}
	src := extension.SourceOf(p.args[0], r.env.Layout.Home, dir)
	var f *extension.Fetched
	var rep extension.Report
	if src.Kind == extension.FromGit {
		if f, rep = r.fetch(src.Address, ""); f == nil {
			return r.notInstallable(src.Address, rep)
		}
		defer f.Discard()
	} else {
		rep = extension.Check(src.Address, r.extensionHost())
	}
	if !rep.OK() {
		return r.notInstallable(r.home(src.Address), rep)
	}
	m := rep.Manifest
	name := m.Name
	if as := p.flags["as"]; len(as) > 0 {
		name = as[len(as)-1]
		if err := extension.CheckName(name); err != nil {
			return r.usage(&c, "option --as: %v", err)
		}
	}
	if why := r.nameTaken(name); why != "" {
		return r.printError(&api.Error{Code: "name_taken", Exit: api.ExitError,
			Message: why + "; run 'nestbox extensions add " + typedPath(p.args[0]) + " --as <name>' to give it another name"})
	}
	r.describeExtension(name, src, rep)
	ask := r.asker(dir)
	a, ok, shown := r.extensionMenu(ask, name, m, nil)
	if !shown {
		var missing []string
		if a, missing = ask.Defaults(m); len(missing) > 0 {
			return r.noMenu(fmt.Sprintf("%s needs a value for %q, which is given in a menu", name, missing[0]), "extensions add "+typedPath(p.args[0]))
		}
		r.prose().Blank()
		r.prose().Fields(ask.Rows(m, a))
		r.prose().Blank()
		r.hear()
		ok = ask.Yes(fmt.Sprintf("Add %s with these settings?", name))
	}
	if !ok {
		r.say("%s", r.cancelled())
		return api.ExitOK
	}
	release, err := extension.Lock(r.env.Layout, r.env.Clock)
	if err != nil {
		return r.extensionFailed(name+" was not added", err)
	}
	defer release()
	if why := r.nameTaken(name); why != "" { // added by another terminal meanwhile
		return r.printError(&api.Error{Code: "name_taken", Exit: api.ExitError, Message: why})
	}
	rec := extension.Record{Source: src, Settings: a.Settings, Allowed: a.Allowed, Added: r.env.Clock.Now().UTC()}
	if f != nil {
		rec.Version = f.Version
		if err := f.Place(r.env.Layout, name); err != nil {
			return r.extensionFailed(name+" was not added", err)
		}
	}
	if err := extension.Save(r.env.Layout, name, rec); err != nil {
		return r.extensionFailed(name+" was not added", errors.Join(err, extension.Remove(r.env.Layout, name)))
	}
	r.extensionLog("extension.add", "an extension was added", name, "source", src.Address, "version", m.Version)
	return r.result("%s was added; run 'nestbox help %s' to see its commands.", name, name)
}

// typedPath is a folder the user typed as they can type it again: its ./
// stays, since a bare word is an extension's name.
func typedPath(p string) string {
	if plainWord.MatchString(p) || strings.HasPrefix(p, "~") {
		return p
	}
	return shellWord(p)
}

func (r *run) home(path string) string { return textfmt.HomePath(path, r.env.Layout.Home) }

// result prints the one line a change ends with.
func (r *run) result(format string, a ...any) int {
	if r.json {
		return r.emitJSON(map[string]any{"message": fmt.Sprintf(format, a...), "schema": answerSchema})
	}
	r.say(format, a...)
	return api.ExitOK
}

// notInstallable says why an extension cannot be added.
func (r *run) notInstallable(what string, rep extension.Report) int {
	if rep.Manifest != nil {
		what = rep.Manifest.Name + " " + rep.Manifest.Version
	}
	if len(rep.Problems) > 1 && !r.json {
		r.say("%s has %d problems:", what, len(rep.Problems))
		for _, s := range rep.Problems {
			r.out.Line(2, 4, s)
		}
		r.errf("%s cannot be installed", what)
		return api.ExitError
	}
	return r.printError(&api.Error{Code: "extension_unusable", Exit: api.ExitError,
		Message: fmt.Sprintf("%s cannot be installed: %s", what, strings.Join(rep.Problems, "; "))})
}

// nameTaken says why an extension cannot have the name; "" when it can.
func (r *run) nameTaken(name string) string {
	if extension.Reserved(name, r.builtinWords()) {
		return fmt.Sprintf("%q is a word of nestbox's own", name)
	}
	if _, err := extension.Open(r.env.Layout, r.extensionHost(), name); !errors.Is(err, extension.ErrNotInstalled) {
		return fmt.Sprintf("an extension named %q is already installed", name)
	}
	return ""
}

// describeExtension shows what an extension is before anything is asked.
func (r *run) describeExtension(name string, src extension.Source, rep extension.Report) {
	m, o := rep.Manifest, r.prose()
	title := m.Name + " " + m.Version
	if name != m.Name {
		title += ", added as " + name
	}
	o.Heading(title)
	o.Line(2, 4, strings.ToUpper(m.Brief[:1])+m.Brief[1:])
	if src.Kind == extension.FromFolder {
		o.Line(2, 9, "From:  "+r.home(src.Address)+" (runs in place)")
	} else {
		o.Line(2, 9, "From:  "+src.Address+", tag v"+m.Version)
	}
	o.Line(2, 9, "Runs:  "+strings.Join(m.Programs(), ", ")+", as your user")
	if len(m.Needs.Programs) > 0 {
		o.Line(2, 9, "Needs: "+strings.Join(m.Needs.Programs, ", "))
	}
	if extension.Data(r.env.Layout, name) {
		o.Line(2, 9, "Data:  kept from before in "+r.home(r.env.Layout.ExtensionData(name))+", used again")
	}
	o.Blank()
	o.Heading("Commands")
	x := &extension.Installed{Name: name, Manifest: m}
	var rows [][2]string
	for _, c := range m.Commands {
		if c.Name == "" {
			continue
		}
		brief := c.Brief
		switch {
		case c.Disabled != "":
			brief += " (turned off: it needs a newer nestbox)"
		case c.Kind == extension.Action:
			brief += " (you choose below whether Claude may)"
		case c.Kind == extension.Change:
			brief += " (only you, in a terminal)"
		}
		rows = append(rows, [2]string{shortForm(extensionCommand(x, c)), brief})
	}
	o.Entries(2, rows)
	o.Blank()
	o.Line(0, 0, "Permissions: none needed")
}

// extensionMenu shows the menu of an extension's settings and of what
// Claude may run, when the terminal can show it, and prints what was chosen;
// x is the installed extension, nil when it is added. shown: false when the
// terminal cannot show it.
func (r *run) extensionMenu(ask extask.Asker, name string, m *extension.Manifest, x *extension.Installed) (a extask.Answers, ok, shown bool) {
	if r.env.KeysMode == nil {
		return a, false, false
	}
	restore, err := r.env.KeysMode()
	if err != nil {
		return a, false, false
	}
	r.prose().Blank()
	screen := textfmt.NewScreen(r.env.Stdout, r.env.Out.Width)
	if r.json { // standard output holds the answer alone
		screen = textfmt.NewScreen(r.env.Stderr, r.env.Err.Width)
	}
	ask.Keys, ask.Screen = r.env.Stdin, screen
	a, ok = ask.Menu(name, m, x)
	restore()
	if ok {
		r.prose().Fields(ask.Rows(m, a))
		r.prose().Blank()
	}
	return a, ok, true
}

// noMenu refuses a command whose terminal cannot show its menu.
func (r *run) noMenu(why, command string) int {
	return r.printError(&api.Error{Code: "no_menu", Exit: api.ExitError,
		Message: why + ", and this terminal cannot show one; run 'nestbox " + command + "' in a terminal window"})
}

// asker asks questions where this command writes its own words.
func (r *run) asker(dir string) extask.Asker {
	if r.in == nil {
		r.in = bufio.NewReader(r.env.Stdin)
	}
	k := extask.Asker{Out: r.prose(), ReadLine: func() (string, bool) { return r.readLine(r.in) }, Home: r.env.Layout.Home, Dir: dir}
	if r.env.Folders != nil {
		k.Folders = r.env.Folders()
	}
	return k
}

// openExtension opens the extension a command names, or says there is none.
func (r *run) openExtension(name string) (*extension.Installed, *api.Error) {
	x, err := extension.Open(r.env.Layout, r.extensionHost(), name)
	if err != nil {
		return nil, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
			Message: fmt.Sprintf("no extension named %q; run 'nestbox extensions' to list them", name)}
	}
	return x, nil
}

// runExtensionsSet shows the menu of an installed extension's settings and
// of what Claude may run, with the present values, which saves from its
// row.
func runExtensionsSet(r *run, c command, p parsed) int {
	if code, ok := r.oneArgument(c, p); !ok {
		return code
	}
	if e := r.ownTerminal(); e != nil {
		return r.printError(e)
	}
	x, e := r.openExtension(p.args[0])
	switch {
	case e != nil:
		return r.printError(e)
	case x.Manifest == nil:
		return r.extensionProblem(x)
	}
	dir, err := r.getwd()
	if err != nil {
		return r.extensionFailed("The current folder cannot be read", err)
	}
	m := x.Manifest
	if len(m.Settings) == 0 && !slices.ContainsFunc(m.Commands, func(c extension.Command) bool { return c.Kind == extension.Action && c.Disabled == "" }) {
		return r.result("%s has nothing to set.", x.Name)
	}
	r.prose().Heading(x.Name + ": " + m.Brief)
	// A folder no longer listed is left out of what is shown and kept.
	if r.env.Folders != nil {
		folders := r.env.Folders()
		for a, al := range x.Record.Allowed {
			al.Folders = slices.DeleteFunc(slices.Clone(al.Folders), func(f string) bool { return !slices.Contains(folders, f) })
			x.Record.Allowed[a] = al
		}
	}
	a, ok, shown := r.extensionMenu(r.asker(dir), x.Name, m, x)
	switch {
	case !shown:
		return r.noMenu("the settings of "+x.Name+" are changed in a menu", "extensions set "+x.Name)
	case !ok:
		r.say("%s", r.cancelled())
		return api.ExitOK
	}
	release, err := extension.Lock(r.env.Layout, r.env.Clock)
	if err != nil {
		return r.extensionFailed(x.Name+" was not changed", err)
	}
	defer release()
	now, e := r.openExtension(x.Name)
	if e != nil {
		return r.printError(e)
	}
	rec := now.Record
	rec.Settings, rec.Allowed = a.Settings, a.Allowed
	if err := extension.Save(r.env.Layout, x.Name, rec); err != nil {
		return r.extensionFailed(x.Name+" was not changed", err)
	}
	r.extensionLog("extension.set", "an extension's settings were changed", x.Name)
	return r.result("%s was changed.", x.Name)
}

// runExtensionsRemove takes an extension away after a yes; its data stays.
func runExtensionsRemove(r *run, c command, p parsed) int {
	if code, ok := r.oneArgument(c, p); !ok {
		return code
	}
	if e := r.ownTerminal(); e != nil {
		return r.printError(e)
	}
	x, e := r.openExtension(p.args[0])
	if e != nil {
		return r.printError(e)
	}
	kept := ""
	if extension.Data(r.env.Layout, x.Name) {
		kept = "its data is kept in " + r.home(r.env.Layout.ExtensionData(x.Name))
	}
	ask := fmt.Sprintf("Remove %s?", x.Name)
	if kept != "" {
		ask += " " + strings.ToUpper(kept[:1]) + kept[1:] + "."
	}
	r.hear()
	if !r.asker("").Yes(ask) {
		r.say("%s", r.cancelled())
		return api.ExitOK
	}
	release, err := extension.Lock(r.env.Layout, r.env.Clock)
	if err != nil {
		return r.extensionFailed(x.Name+" was not removed", err)
	}
	defer release()
	if err := extension.Remove(r.env.Layout, x.Name); err != nil {
		return r.extensionFailed(x.Name+" was not removed whole", err)
	}
	r.extensionLog("extension.remove", "an extension was removed", x.Name)
	if kept != "" {
		return r.result("%s was removed; %s.", x.Name, kept)
	}
	return r.result("%s was removed.", x.Name)
}
