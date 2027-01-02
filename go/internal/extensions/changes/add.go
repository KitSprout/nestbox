package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// prepared gives a proposal what was looked at for it: by its command, or now.
func (m *Module) prepared(r change.PlanRequest, look string, in lookedFor, done func(any, error)) {
	if look != "" {
		l, err := m.taken(look)
		done(l, err)
		return
	}
	m.find(in, nil, func(l *looked, err error) {
		if err != nil {
			done(nil, session(err))
			return
		}
		if l.nothing != "" {
			m.leave(l.token)
			done(nil, change.Refuse(codeRefused, l.nothing))
			return
		}
		l.late.Stop()
		done(l, nil)
	})
}

func addAsked(r change.PlanRequest) (c extform.AddContent, err error) {
	if err := json.Unmarshal(r.Content, &c); err != nil || strings.TrimSpace(c.Source) == "" {
		return c, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage,
			Message: "Adding an extension needs source: a folder's path, a repository's address, or a name of nestbox extensions available."}
	}
	return c, nil
}

func (m *Module) lookAdd(r change.PlanRequest, done func(any, error)) {
	c, err := addAsked(r)
	if err == nil && c.Look == "" && strings.Contains(c.Source, "/") && !strings.Contains(c.Source, ":") && !strings.HasPrefix(c.Source, "/") && !strings.HasPrefix(c.Source, "~/") {
		err = refuse("the path of a folder begins with / or ~/, not %q", c.Source)
	}
	if err != nil {
		done(nil, err)
		return
	}
	m.prepared(r, c.Look, lookedFor{source: strings.TrimSpace(c.Source), name: c.Name, dir: m.c.Layout().Home}, done)
}

// missingLook refuses a change that was planned without anything looked at.
var errNoLook = refuse("nothing was fetched or checked for this change; ask for it again")

// planAdd says what an extension is that is added, what it may do and what was chosen.
func (m *Module) planAdd(r change.PlanRequest) (change.Plan, error) {
	l, ok := r.Found.(*looked)
	if !ok || l == nil {
		return change.Plan{}, errNoLook
	}
	p, err := m.statedAdd(r, l)
	if err != nil {
		m.letGo(details{Look: l.token, Copy: l.copy})
	}
	return p, err
}

func (m *Module) statedAdd(r change.PlanRequest, l *looked) (change.Plan, error) {
	c, err := addAsked(r)
	if err != nil {
		return change.Plan{}, err
	}
	if err := m.nameFree(l.name, nil); err != nil {
		return change.Plan{}, err
	}
	if err := m.prepares(l.name); err != nil {
		return change.Plan{}, err
	}
	home := m.c.Layout().Home
	ch := Chooser{Name: l.name, M: l.m, Home: home, Folders: m.folders()}
	rec, err := ch.Choose(extform.Defaults(l.m, home, l.at), c.Choices)
	if err != nil {
		return change.Plan{}, refuse("%v", err)
	}
	x := disk.Look(m.c.Layout(), m.hostWith(l.environ), l.name, extform.Row{Record: extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: l.dir}}}).With(l.m, rec)
	if why := ch.Missing(nil, x); why != "" {
		return change.Plan{}, refuse("%s", why)
	}
	from, short := m.home(l.source.Shown())+" (runs in place)", m.home(l.source.Shown())
	if l.source.Kind == extform.FromGit {
		from = l.source.Shown() + ", tag v" + l.m.Version
	}
	lines := []string{"What it is: " + manifest.Capital(l.m.Brief), "From: " + from}
	add := func(label, text string) {
		if text != "" {
			lines = append(lines, label+": "+text)
		}
	}
	if programs := l.m.Programs(); len(programs) > 0 {
		add("Runs", strings.Join(programs, ", ")+", as your user")
	}
	add("Needs", strings.Join(l.m.Needs.Programs, ", "))
	add("Docs", strings.TrimPrefix(l.m.Docs, "./"))
	if l.env != nil && len(l.env.Setup) > 0 {
		add("Prepares", l.env.Name+", running "+strings.Join(l.env.Setup, " "))
	}
	if l.data != "" {
		add("Data", "kept from before in "+l.data+", used again")
	}
	add("Commands", commandsOf(l.name, l.m))
	permissions := extform.Permissions(l.m)
	for _, p := range permissions {
		add("Permission", p)
	}
	if len(permissions) == 0 {
		add("Permissions", "none needed")
	}
	if rec.ServiceOff {
		add(extform.BeginsLabel, extform.BeginsOff)
	}
	add("Passed over", manifest.SkippedText(l.m.Skipped))
	d := details{Manifest: digest(l.text), Look: l.token, Copy: l.copy, Version: l.version, At: &l.source, Secrets: c.Secrets,
		After: kept(open(rec, l.m)), Setup: len(l.m.Environment) > 0}
	for _, w := range ChoiceRows(x) {
		if s := secretAsk(l.m, w[0]); s == "" {
			d.Rows = append(d.Rows, row{Label: w[0], New: w[1]})
			add(w[0], w[1])
		} else if slices.Contains(c.Secrets, s) {
			add(w[0], "given, not shown")
		} else {
			add(w[0], "a secret; it is given at a terminal only: nestbox extensions set "+l.name)
		}
	}
	c.Name, c.Source = l.name, l.source.Address // without what signs in there
	return change.Plan{Target: "extension " + l.name, What: "add " + l.name + " " + l.m.Version + " from " + short,
		Sentence: sentenceOfAdd(l, x, short), Lines: append(lines, "Applies once it is prepared."), Targets: target(l.name), Content: c, NeedsConfirm: true, Details: d}, nil
}

// secretAsk is the key of the secret setting that asks with this label.
func secretAsk(m *manifest.Manifest, label string) string {
	for _, s := range m.Settings {
		if s.Secret && s.Ask == label {
			return s.Key
		}
	}
	return ""
}

func commandsOf(name string, m *manifest.Manifest) string {
	var out []string
	for _, c := range m.Commands {
		if c.Name != "" && c.Disabled == "" {
			out = append(out, name+" "+c.Name)
		}
	}
	return strings.Join(out, ", ")
}

// sentenceOfAdd names the extension, where it comes from, and what it does by itself.
func sentenceOfAdd(l *looked, x *extform.Installed, from string) string {
	name := l.name + " " + l.m.Version
	if l.name != l.m.Name {
		name = l.m.Name + " " + l.m.Version + " as " + l.name
	}
	s := "Add " + name + " from " + from + ", whose programs run as your user"
	if does := byItself(x); does != "" {
		s += "; " + does
	}
	return s + "."
}

// What an extension with an inbox does, in a summary.
func carries(in *manifest.Inbox) string {
	return "it carries messages between the sessions here and " + extform.TargetsText(in.Schemes)
}

// byItself says in a few words what the extension does without being asked.
func byItself(x *extform.Installed) string {
	var out []string
	if serves(x) {
		out = append(out, "its background service runs all the time")
	}
	if fetches(x) {
		out = append(out, looksItself)
	}
	if reports(x) {
		out = append(out, "it gets the report of this host")
	}
	if x.Manifest.Inbox != nil {
		out = append(out, carries(x.Manifest.Inbox))
	}
	if s := x.Record.Messages; s != nil && len(s.Folders) > 0 {
		out = append(out, "it sends messages to "+strings.Join(s.Folders, ", "))
	}
	return strings.Join(out, "; ")
}

const stepPrepare = "began to prepare it"

// environOf is what a change's programs run with: what its command gave, else what the
// services inherit; false while that is not known.
func (m *Module) environOf(d details) ([]string, bool) {
	if l := m.looks[d.Look]; l != nil {
		return l.environ, true
	}
	return m.book.Environ()
}

// setUp prepares the extension name of the change in dir, in a worker, and calls then
// with the entry of its environment that was prepared. What the programs print goes into
// the change's log. It ends with stop.
func (m *Module) setUp(a *change.Applying, name string, mf *manifest.Manifest, dir string, environ []string, then func(entry string, err error)) {
	id := a.Change.ID
	if m.stops[id] == nil { // its end was asked for before anything ran
		then("", disk.ErrCancelled)
		return
	}
	if len(mf.Environment) == 0 {
		delete(m.stops, id)
		then("", nil)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.stops[id] = cancel
	type in struct {
		lay  layout.Layout
		host manifest.Host
	}
	core.Go(m.c, "setup", 0, in{m.c.Layout(), m.hostWith(environ)}, func(warden context.Context, in in) (string, error) {
		defer context.AfterFunc(warden, cancel)()
		var out io.Writer = io.Discard
		path := in.lay.SetupLog(id)
		if fsx.EnsureDir(filepath.Dir(path)) == nil {
			if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, layout.FileMode); err == nil {
				defer f.Close()
				out = f
			}
		}
		fmt.Fprintf(out, "Preparing %s in %s:\n", name, m.home(dir))
		entry, err := disk.Prepare(ctx, in.lay, mf, dir, in.host, environ, out)
		if err == nil {
			fmt.Fprintf(out, "Prepared with %s.\n", entry)
		}
		return entry, err
	}, func(entry string, err error) {
		cancel()
		delete(m.stops, id)
		then(entry, err)
	})
}

// stop ends the preparation of a change.
func (m *Module) stop(r confirm.Record) bool {
	end := m.stops[r.ID]
	if end != nil {
		end()
	}
	return end != nil
}

// stoppable lets the change be ended from now on until it is prepared.
func (m *Module) stoppable(id string) { m.stops[id] = func() { m.stops[id] = nil } }

// output is the file with what the preparation of a change printed.
func (m *Module) output(r confirm.Record) string {
	if !detailsOf(r).Setup || r.State == confirm.Pending || r.Progress == "" {
		return ""
	}
	return m.c.Layout().SetupLog(r.ID)
}

// preparing says of a change under way where its output is.
func (m *Module) preparing(r confirm.Record) string {
	if out := m.output(r); out != "" && r.Progress == stepPrepare && r.Failures == 0 {
		return fmt.Sprintf("%s is being prepared; its output is in %s, and 'nestbox changes show %s' tells how it ended.", nameIn(r), m.home(out), r.ID)
	}
	return ""
}

// over ends a change that is not made: what it fetched and the secrets typed go.
func (m *Module) over(a *change.Applying, name string, why error) {
	delete(m.busy, name)
	delete(m.stops, a.Change.ID)
	d := detailsOf(a.Change)
	if len(d.Secrets) > 0 {
		m.drop(name, a.Change.ID)
	}
	m.letGo(d)
	a.Refuse(why)
	m.tellEnd(name, why.Error())
}

func (m *Module) applyAdd(a *change.Applying) {
	var c extform.AddContent
	_ = json.Unmarshal([]byte(a.Change.Content), &c)
	d, name := detailsOf(a.Change), c.Name
	m.busy[name] = true
	m.book.Swept(name, func() { m.addFree(a, c, d) }) // one that was removed may have been swept as it went
}

func (m *Module) addFree(a *change.Applying, c extform.AddContent, d details) {
	name, lay := c.Name, m.c.Layout()
	fail := func(err error) {
		delete(m.busy, name)
		a.Fail(err)
	}
	m.freeOr(fail, func() {
		switch a.Progress() {
		case stepPrepare: // the warden before was ended in it
			m.notAdded(a, name, d, fmt.Errorf("%s was not added: nestbox was stopped while it was being prepared; add it again", name))
			return
		case stepSecrets:
			m.takeUpNew(a, c, d)
			return
		}
		dir, text := d.At.Address, ""
		var f disk.Fetched
		if d.Copy != "" {
			f = disk.CopyOf(d.Copy, d.Version)
			dir = f.Dir
		}
		b, _ := os.ReadFile(filepath.Join(dir, manifest.File))
		text = string(b)
		mf, err := manifest.Parse(b, m.c.Version())
		environ, known := m.environOf(d)
		_, _, there := m.book.Now(name)
		switch {
		case there:
			err = fmt.Errorf("an extension named %q was added meanwhile", name)
		case d.Copy != "" && text == "":
			err = fmt.Errorf("what was fetched of %s is no longer there; add it again", name)
		case digest(text) != d.Manifest || err != nil:
			err = fmt.Errorf("%s was changed meanwhile, so nothing was added; add it again", name)
		case !known:
			fail(errors.New("the login shell's environment is not read yet"))
			return
		default:
			if k := disk.NotGiven(lay, name, a.Change.ID, d.Secrets); k != "" {
				err = fmt.Errorf("the value typed for the secret setting %q is not there, so nothing was added; add it again", k)
			}
		}
		if err != nil {
			m.over(a, name, err)
			return
		}
		m.stoppable(a.Change.ID)
		a.Step(stepPrepare)
		m.files(func() error {
			if d.Copy == "" {
				return nil
			}
			dir = lay.ExtensionVersion(name, d.Version)
			return f.Place(lay, name)
		}, func(err error) {
			if err != nil {
				m.notAdded(a, name, d, fmt.Errorf("%s was not added: %v", name, err))
				return
			}
			m.setUp(a, name, mf, dir, environ, func(entry string, err error) {
				if err != nil {
					m.notAdded(a, name, d, notPrepared(name+" cannot be installed: ", err))
					return
				}
				d.Environment = entry
				a.Wrote("", "", d)
				a.Step(stepSecrets)
				m.takeUpNew(a, c, d)
			})
		})
	})
}

func notPrepared(what string, err error) error {
	if errors.Is(err, disk.ErrCancelled) {
		return errors.New(strings.TrimSuffix(what, ": ") + ": its preparation was ended")
	}
	return errors.New(what + err.Error())
}

// freeOr is free with what is done when a switch of versions is under way.
func (m *Module) freeOr(fail func(error), then func()) {
	m.files(func() error { return nil }, func(err error) {
		if err != nil {
			fail(err)
			return
		}
		then()
	})
}

// notAdded takes back what was placed of an extension that is not added.
func (m *Module) notAdded(a *change.Applying, name string, d details, why error) {
	m.files(func() error {
		if d.Copy == "" {
			return nil
		}
		return disk.UndoPlace(m.c.Layout(), name, d.Version, "", d.Copy)
	}, func(err error) {
		if err != nil {
			why = fmt.Errorf("%w; what was placed in %s could not be removed: %v", why, m.home(m.c.Layout().ExtensionVersion(name, d.Version)), err)
		}
		m.over(a, name, why)
	})
}

// addEnded lets go of what waited for an add that is not made, and of what one had placed
// that did not come through and was given up.
func (m *Module) addEnded(r confirm.Record) {
	d, name := detailsOf(r), nameIn(r)
	if _, _, there := m.book.Now(name); there || r.Progress == "" {
		m.ended(r)
		return
	}
	m.files(func() error {
		err := disk.DropSecrets(m.c.Layout(), name)
		if d.Copy != "" {
			err = errors.Join(err, disk.UndoPlace(m.c.Layout(), name, d.Version, "", d.Copy))
		}
		return err
	}, func(err error) {
		if err != nil {
			m.c.Log().WarnErr("extensions.add", err, "what was placed of an extension that is not added could not be deleted", "extension", name)
		}
		m.ended(r)
	})
}

// errEdited says that another manifest lies there than the yes was for.
var errEdited = errors.New(manifest.File + " changed since the question")

// takeUpNew writes the row of an extension that is prepared: from then on it is there.
func (m *Module) takeUpNew(a *change.Applying, c extform.AddContent, d details) {
	name, lay, id := c.Name, m.c.Layout(), a.Change.ID
	done := func() {
		delete(m.busy, name)
		m.letGo(d)
		m.book.Changed(name)
		a.Done()
	}
	if _, _, there := m.book.Now(name); there { // it was written, and that not recorded
		done()
		return
	}
	rec := extform.Record{Source: *d.At, Version: d.Version, Environment: d.Environment, Added: m.c.Now().UTC()}
	if d.At.Kind == extform.FromFolder {
		rec.Version = ""
	}
	if err := tables.FromChoices(d.After, &rec); err != nil {
		m.notAdded(a, name, d, err)
		return
	}
	dir := d.At.Address
	if d.Copy != "" {
		dir = lay.ExtensionVersion(name, d.Version)
	}
	text := ""
	m.files(func() error {
		b, err := os.ReadFile(filepath.Join(dir, manifest.File))
		if err != nil {
			return err
		}
		if text = string(b); digest(text) != d.Manifest {
			return errEdited
		}
		if d.Copy != "" {
			if rec.Source.Address, err = disk.CopyOf(d.Copy, d.Version).Address(); err != nil {
				return err
			}
		}
		return disk.PutInForce(lay, name, id, d.Secrets)
	}, func(err error) {
		if err == nil {
			err = m.book.Write(name, &rec, text)
		}
		if errors.Is(err, errEdited) {
			m.notAdded(a, name, d, fmt.Errorf("%s was not added: %w; add it again", name, err))
			return
		}
		if err != nil {
			delete(m.busy, name)
			a.Fail(logx.Code(err, "file_write"))
			return
		}
		done()
	})
}

// offWithout goes on from a service that is off: what does not work without it, "" where its
// manifest does not say it, and what turns it on.
func offWithout(name, without string) string {
	if without = strings.TrimSuffix(without, "."); without != "" {
		without = ": " + without
	}
	return fmt.Sprintf("%s; run 'nestbox extensions start %s' to turn it on.", without, name)
}

func (m *Module) added(r confirm.Record) string {
	name := nameIn(r)
	x, _, ok := m.book.Now(name)
	if ok && x.Manifest != nil {
		s := name + " was added."
		if len(x.Manifest.Commands) > 0 {
			s = fmt.Sprintf("%s was added; run 'nestbox help %s' to see its commands.", name, name)
		}
		if x.Problem != "" {
			s += " It cannot be used yet: " + strings.TrimSuffix(x.Unusable(), ".") + "."
		}
		if x.Manifest.Service != nil && x.Record.ServiceOff {
			s += " Its background service is off" + offWithout(name, x.Manifest.Service.Without)
		}
		return s
	}
	return name + " was added."
}
