package changes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// Before an extension is added or updated its version is fetched and checked, by the
// warden, and nothing of it is run. A command asks for that first (extension_look), shows
// its menu, and gives the change what the look was named; a proposal of a session is
// looked at as it is made. What was fetched lies in a folder of its own until the change
// places it or ends.

// looked is what was found.
type looked struct {
	token  string
	what   string // lookAdd and the others below
	name   string
	source extform.Source
	// from is the revision of the row, was the version that runs.
	from int64
	was  string
	// version is the one that is to run, dir where its code is now, copy the folder of
	// what was fetched, "" where the code stays where it is.
	version, dir, copy string
	text               string // its manifest
	m                  *manifest.Manifest
	env                *manifest.Environment
	data               string // where data of before is kept, as it is shown
	// environ is what git and a preparation run with. It is kept in memory alone.
	environ []string
	// nothing says why there is nothing to change.
	nothing string
	x       *extform.Installed
	row     extform.Row
	late    *core.Timer
	// caller's folder, for a relative default.
	at string
}

const (
	addsNew  = "add"
	updates  = "update"
	goesBack = "back"
	again    = "again" // the version in use is prepared again where it is
	inPlace  = "folder"
)

// lookKept is how long what was fetched waits for a menu.
const lookKept = 24 * time.Hour

// unfit says why a source cannot be added.
type unfit struct {
	title    string
	problems []string
}

func (e *unfit) Error() string {
	return e.title + " cannot be installed: " + strings.Join(e.problems, "; ")
}

// lookedFor is what a look needs of the loop.
type lookedFor struct {
	lay     layout.Layout
	clk     clock.Clock
	host    manifest.Host
	source  string
	name    string
	dir     string
	environ []string
	back    bool
	x       *extform.Installed
	row     extform.Row
	home    func(string) string
}

func (m *Module) hostWith(environ []string) manifest.Host {
	h := manifest.ThisHost(m.c.Version())
	h.LookPath, h.MaxBodyKB = manifest.LookPathIn(environ), m.book.MaxBodyKB()
	return h
}

// find looks for what an add or an update brings, in a worker, and keeps it. environ is
// nil for a session's, which runs with what the services inherit.
func (m *Module) find(in lookedFor, words []string, done func(*looked, error)) {
	if in.environ == nil {
		env, known := m.book.Environ()
		if !known {
			done(nil, &api.Error{Code: api.CodeStarting, Exit: api.ExitError, Message: "nestbox has not read your login shell's environment yet, which fetching needs; try again in a moment."})
			return
		}
		in.environ = env
	}
	in.lay, in.clk, in.host, in.home = m.c.Layout(), m.c.Clock(), m.hostWith(in.environ), m.home
	work := lookForAdd
	if in.x != nil {
		work = lookForUpdate
	}
	core.Go(m.c, "look", 0, in, func(ctx context.Context, in lookedFor) (*looked, error) {
		if err := disk.Unswitched(in.lay); err != nil {
			return nil, err
		}
		return work(ctx, in)
	}, func(l *looked, err error) {
		if err == nil && l.what == addsNew {
			err = m.nameFree(l.name, words)
		}
		if err != nil {
			if l != nil {
				m.letGo(details{Copy: l.copy})
			}
			done(nil, err)
			return
		}
		m.last++
		l.token = strconv.FormatInt(m.c.Now().UnixMilli(), 36) + "-" + strconv.Itoa(m.last)
		m.looks[l.token] = l
		l.late = m.c.At(m.c.Now().Add(lookKept), core.Act, "extensions.look_late", func() { m.leave(l.token) })
		done(l, nil)
	})
}

// leave lets go of what was found where no change is made of it.
func (m *Module) leave(token string) {
	if l := m.looks[token]; l != nil {
		l.late.Stop()
		m.letGo(details{Look: token, Copy: l.copy})
	}
}

// nameFree says why no extension may be added under the name.
func (m *Module) nameFree(name string, words []string) error {
	for _, d := range m.c.Declarations() {
		for _, c := range d.Commands() {
			word, _, _ := strings.Cut(c.Name, " ")
			words = append(words, word)
		}
	}
	if manifest.Reserved(name, words) {
		return change.Refuse(codeTaken, fmt.Sprintf("%q is a word of nestbox's own.", name))
	}
	if _, _, there := m.book.Now(name); there {
		return change.Refuse(codeTaken, fmt.Sprintf("An extension named %q is already installed.", name))
	}
	return nil
}

const codeTaken = "name_taken"

func lookForAdd(ctx context.Context, in lookedFor) (*looked, error) {
	src, ok := SourceOf(in.source, in.lay.Home, in.dir)
	if !ok {
		return nil, notListed(in.source)
	}
	l := &looked{what: addsNew, source: src, dir: src.Address, environ: in.environ, at: in.dir}
	title := src.Shown()
	var rep manifest.Report
	if src.Kind == extform.FromGit {
		var f *disk.Fetched
		if f, rep = (disk.Git{Env: in.environ, LookPath: in.host.LookPath, Clock: in.clk}).Get(ctx, in.lay, src.Address, "", in.host); f != nil {
			l.version, l.dir, l.copy = f.Version, f.Dir, f.Copy()
			if err := f.KeepAddress(src.Address); err != nil {
				return l, err
			}
			l.source.Address = src.Shown()
		}
	} else {
		title = in.home(title)
		rep = manifest.Check(src.Address, in.host)
	}
	if !rep.OK() {
		if rep.Manifest != nil {
			title = rep.Manifest.Name + " " + rep.Manifest.Version
		}
		if rep.Former {
			rep.Problems = append(rep.Problems, fmt.Sprintf("a version of it that is written for interface %d is needed", manifest.Interface))
		}
		return l, &unfit{title, rep.Problems}
	}
	l.took(rep)
	if _, byName := extform.ListAvailable().Find(in.source); byName && l.m.Name != in.source {
		return l, &unfit{src.Shown(), []string{fmt.Sprintf("the list names it %q and its manifest %q", in.source, l.m.Name)}}
	}
	l.name = cmp.Or(in.name, l.m.Name)
	if err := manifest.CheckName(l.name); err != nil {
		return l, &api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: err.Error()}
	}
	if disk.Data(in.lay, l.name) {
		l.data = disk.DataAt(in.lay, l.name, in.home)
	}
	return l, nil
}

func (l *looked) took(rep manifest.Report) {
	l.m, l.env = rep.Manifest, rep.Environment
	b, _ := os.ReadFile(filepath.Join(l.dir, manifest.File))
	l.text = string(b)
}

// notListed is the error of a name that is not on the list of extensions.
func notListed(name string) error {
	msg := fmt.Sprintf("no extension named %q is listed", name)
	if names := extform.ListAvailable().Names(); len(names) > 0 {
		msg += " (listed: " + strings.Join(names, ", ") + ")"
	}
	return &api.Error{Code: "not_listed", Exit: api.ExitError,
		Message: msg + "; one that is not listed is added by its repository's address or its folder (./" + name + ")"}
}

// stays is why an extension stays as it is.
func stays(format string, a ...any) error {
	return change.Refuse(codeRefused, fmt.Sprintf(format, a...))
}

func lookForUpdate(ctx context.Context, in lookedFor) (*looked, error) {
	x, r, name := in.x, in.row, in.x.Name
	l := &looked{what: updates, name: name, source: extform.Source{Kind: r.Source.Kind, Address: r.Source.Shown()}, from: r.Revision, was: r.Version, environ: in.environ, x: x, row: r}
	fix := func() string { return strings.TrimSuffix(x.Unusable(), ".") }
	if r.Unread != "" {
		return nil, stays("%s cannot be used: %s", name, fix())
	}
	if r.Source.Kind == extform.FromFolder {
		place := in.home(r.Source.Address)
		if in.back {
			return nil, stays("%s runs in place from %s and has no previous version", name, place)
		}
		l.what, l.dir = inPlace, r.Source.Address
		rep := manifest.Check(l.dir, in.host)
		if !rep.OK() {
			if rep.Former {
				rep.Problems = append(rep.Problems, fmt.Sprintf("its files in %s have to be written for interface %d first", place, manifest.Interface))
			}
			return nil, stays("%s cannot be used: %s", name, strings.Join(rep.Problems, "; "))
		}
		l.took(rep)
		l.was, l.version = l.m.Version, l.m.Version
		g := extform.Gain(x, extform.AgreedTo(x.Record, r.Manifest, l.m), l.m)
		serves := l.m.Service != nil && !r.ServiceOff // which takes a change up at its next start
		if !serves && len(l.m.Environment) == 0 && l.text == r.Manifest && len(g.Labels)+len(g.Permissions) == 0 {
			l.nothing = fmt.Sprintf("%s runs in place from %s; a change there takes effect at once.", name, place)
		}
		return l, nil
	}
	if r.Unsettled != "" && x.Problem != "" {
		return nil, stays("%s stays at version %s: %s", name, r.Version, x.Problem)
	}
	if in.back {
		if r.Previous == "" {
			return nil, stays("%s has no previous version to go back to", name)
		}
		l.what, l.version, l.dir = goesBack, r.Previous, in.lay.ExtensionVersion(name, r.Previous)
		rep := manifest.CheckPrepared(l.dir, in.host, r.PreviousEnvironment) // it was prepared, and is not prepared again
		if !rep.OK() {
			return nil, stays("%s stays at version %s: version %s cannot be used: %s", name, r.Version, r.Previous, strings.Join(rep.Problems, "; "))
		}
		l.took(rep)
		return l, nil
	}
	f, rep := (disk.Git{Env: in.environ, LookPath: in.host.LookPath, Clock: in.clk}).Get(ctx, in.lay, r.Source.Address, "", in.host)
	if f == nil {
		return nil, stays("%s stays at version %s: %s", name, r.Version, strings.Join(rep.Problems, "; "))
	}
	l.version, l.dir, l.copy = f.Version, f.Dir, f.Copy()
	switch {
	case f.Version == r.Version:
		// The version in use is looked at itself: what it was fetched with can be gone.
		f.Discard()
		l.copy, l.dir = "", in.lay.ExtensionVersion(name, r.Version)
		now := manifest.CheckPrepared(l.dir, in.host, r.Environment)
		switch {
		case now.OK() && x.Problem == "":
			l.nothing = fmt.Sprintf("%s is up to date (version %s).", name, r.Version)
			return l, nil
		case now.Manifest != nil && len(now.Problems) == 1 && now.Problems[0] == manifest.EnvMissing:
			l.what = again
			l.took(now)
			return l, nil
		case now.Former:
			return nil, stays("%s is up to date (version %s) but cannot be used: %s, and its repository has no version yet that is written for interface %d", name, r.Version, strings.Join(now.Problems, "; "), manifest.Interface)
		case x.Problem != "":
			return nil, stays("%s is up to date (version %s) but cannot be used: %s", name, r.Version, fix())
		}
		return nil, stays("%s is up to date (version %s) but has a problem: %s", name, r.Version, strings.Join(now.Problems, "; "))
	case disk.Earlier(f.Version, r.Version): // a tag was deleted: no quiet step back
		return l, stays("%s stays at version %s: the highest version tag of its repository is v%s, an earlier one", name, r.Version, f.Version)
	case rep.Former:
		return l, stays("%s stays at version %s: version %s, the newest, cannot be used: %s", name, r.Version, f.Version, strings.Join(rep.Problems, "; "))
	case !rep.OK():
		return l, stays("%s stays at version %s: %s", name, r.Version, strings.Join(rep.Problems, "; "))
	}
	l.took(rep)
	return l, nil
}

// lookOp answers a command that shows a menu.
func (m *Module) lookOp(call *core.Call) {
	var a extform.LookArgs
	if err := call.Args(&a); err != nil {
		call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: "The request does not read."})
		return
	}
	environ := make([]string, len(a.Environ))
	for i, v := range a.Environ {
		environ[i] = string(v)
	}
	in := lookedFor{source: string(a.Source), name: a.Name, dir: string(a.Dir), environ: environ, back: a.Back}
	reply := func(l *looked, err error) {
		out := extform.LookReply{Name: a.Extension}
		if in.x != nil {
			m.shows(&out, in.x, in.row)
		}
		var no *unfit
		switch {
		case errors.As(err, &no):
			out.Title, out.Problems = no.title, no.problems
		case err != nil:
			m.failed(call, err)
			return
		case l != nil:
			out.Look, out.Name, out.New, out.Version, out.Source, out.Nothing = l.token, l.name, l.text, l.version, l.source, l.nothing
			if l.what == addsNew {
				out.Data = l.data
			}
			if l.env != nil && l.what != goesBack {
				out.Environment = l.env.Name
			}
			if l.nothing != "" {
				m.leave(l.token)
			}
		}
		call.Reply(out)
	}
	if a.Extension != "" {
		x, r, ok := m.book.Now(a.Extension)
		if !ok {
			call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: fmt.Sprintf("no extension named %q", a.Extension)})
			return
		}
		in.x, in.row = x, r
		if x.Rests && m.book.ServiceRuns(x.Name) {
			m.book.Changed(x.Name) // what of it still runs is stopped
		}
		if !a.Update && !a.Back {
			reply(nil, nil)
			return
		}
		if err := m.prepares(a.Extension); err != nil {
			m.failed(call, err)
			return
		}
	}
	call.Later()
	m.find(in, a.Words, reply)
}

// failed answers with why, whatever sort of error it is.
func (m *Module) failed(call *core.Call, err error) {
	var e *api.Error
	var u *extform.UpdatingError
	switch {
	case errors.As(err, &e):
		call.Fail(e)
	case errors.As(err, &u):
		call.Fail(&api.Error{Code: "warden_down", Exit: api.ExitWardenDown, Message: u.Error() + "."})
	default:
		call.Fail(&api.Error{Code: cmp.Or(change.ReasonOf(err), logx.CodeOf(err), codeRefused), Exit: api.ExitError, Message: err.Error()})
	}
}

// shows is what a menu needs of an installed extension.
func (m *Module) shows(out *extform.LookReply, x *extform.Installed, r extform.Row) {
	r.Source.Address = r.Source.Shown()
	out.Row, out.Agreed, out.Secrets = r, r.Manifest, HeldSecrets(x)
	out.Problem, out.Fix, out.Rests, out.Source = x.Problem, x.Fix, x.Rests, r.Source
	if x.Manifest != nil {
		out.Manifest = manifestOf(x)
	}
	if r.Report != nil && r.Report.On {
		out.ReportReason = m.book.ReportReason(x.Name)
	}
	if disk.Data(m.c.Layout(), x.Name) {
		out.Data = disk.DataAt(m.c.Layout(), x.Name, m.home)
	}
}

func (m *Module) lookEndOp(call *core.Call) {
	var a extform.LookEndArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	m.leave(a.Look)
	call.Reply(struct{}{})
}

// taken gives a change what its command looked at; false where that is gone.
func (m *Module) taken(token string) (*looked, error) {
	l := m.looks[token]
	if l == nil {
		return nil, refuse("what was fetched for this menu is no longer there; run the command again")
	}
	l.late.Stop()
	return l, nil
}

// session is the words for a refusal in a proposal: the sentence is a session's.
func session(err error) error {
	var no *unfit
	var e *api.Error
	switch {
	case errors.As(err, &no):
		return refuse("%v", no)
	case errors.As(err, &e) && e.Code == "not_listed":
		return change.Refuse(e.Code, e.Message+".")
	}
	return err
}
