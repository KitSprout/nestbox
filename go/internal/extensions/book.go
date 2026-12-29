package extensions

import (
	"context"
	"slices"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// files reads the extensions' files as they are; it is asked in a worker, and in
// the loop at a change alone.
type files struct {
	lay     layout.Layout
	version string
	clk     clock.Clock
}

// host is this host to an extension that runs with the environment env. While
// that is not known no program is missing: what this process finds in its own
// PATH says nothing of it.
func (f files) host(env []string) manifest.Host {
	h := manifest.ThisHost(f.version)
	h.LookPath = func(name string) (string, error) { return name, nil }
	if env != nil {
		h.LookPath = manifest.LookPathIn(env)
	}
	return h
}

// read reads the extension name, every one for "".
func (f files) read(name string, env []string) []*extension.Installed {
	if name == "" {
		return extension.List(f.lay, f.host(env))
	}
	x, err := extension.Open(f.lay, f.host(env), name)
	if err != nil {
		return nil
	}
	return []*extension.Installed{x}
}

func (f files) Hand(ctx context.Context, h extension.Handing, environ []string) extension.Outcome {
	return h.Do(ctx, f.lay, f.version, f.clk, environ)
}

func (f files) Clashes(words []string) []string { return extension.Clashes(f.lay, words) }

func (f files) Found() []installed.Found {
	var out []installed.Found
	for _, x := range f.read("", nil) {
		e := installed.Found{Name: x.Name, Version: x.Record.Version, Dir: x.Dir, Problem: x.Problem}
		if x.Record.Source.Kind == extension.FromFolder {
			e.InPlace = x.Record.Source.Address
			if x.Manifest != nil {
				e.Version = x.Manifest.Version
			}
		}
		out = append(out, e)
	}
	return out
}

// book is what the warden knows of the installed extensions: their records and
// manifests as they were read last. They are read when the warden starts, at each
// change that a command tells of, and in a worker before a question from outside
// is answered, which is how an extension changed by hand is seen.
type book struct {
	files
	c    core.Core
	list []*extension.Installed // by their names
	// reads counts the readings begun; whole is the one that list is of, and one
	// the later ones of a single extension, by its name. What an earlier reading
	// found never takes the place of a later one's.
	reads, whole int
	one          map[string]int
}

// Reader reads the installed extensions and gives the answers about them.
func Reader(c core.Core) installed.Extensions { return newBook(c) }

func newBook(c core.Core) *book {
	b := &book{files: files{c.Layout(), c.Version(), c.Clock()}, c: c, one: map[string]int{}}
	b.readNow()
	return b
}

// readNow reads every extension at once, in the loop.
func (b *book) readNow() {
	b.reads++
	b.take("", b.reads, b.read("", nil))
}

// take takes what the reading n found: of the extension name, of every one for "".
func (b *book) take(name string, n int, found []*extension.Installed) {
	if name == "" {
		if n < b.whole {
			return
		}
		b.whole = n
	} else {
		if n < b.whole || n < b.one[name] {
			return
		}
		b.one[name] = n
	}
	read := func(x *extension.Installed) bool { return (name == "" || x.Name == name) && b.one[x.Name] <= n }
	next := slices.DeleteFunc(slices.Clone(b.list), read)
	for _, x := range found {
		if read(x) {
			next = append(next, x)
		}
	}
	slices.SortFunc(next, func(x, y *extension.Installed) int {
		if x.Name < y.Name {
			return -1
		}
		return 1
	})
	b.list = next
}

// asked is a reading for a worker.
type asked struct {
	files
	name string
	env  []string
}

func (b *book) Fresh(name string, then func()) {
	reading(b, name, nil, func([]*extension.Installed, manifest.Host) struct{} { return struct{}{} }, func(struct{}) { then() })
}

func (b *book) Listed(name string, then func([]extension.Listed)) {
	env, _ := b.c.Facts().Environ()
	reading(b, name, env, func(found []*extension.Installed, h manifest.Host) []extension.Listed {
		return extension.ListAll(found, h).Extensions
	}, then)
}

// reading reads the extension name, or every one, in a worker, for programs that
// run with env, makes something of what it found there, and gives that to then in
// the loop once the book has what was read. Where the worker fails, then goes by what was known before.
func reading[T any](b *book, name string, env []string, make func([]*extension.Installed, manifest.Host) T, then func(T)) {
	type read struct {
		found []*extension.Installed
		made  T
	}
	b.reads++
	n := b.reads
	core.Go(b.c, "extensions.read", 0, asked{b.files, name, env}, func(_ context.Context, a asked) (read, error) {
		found := a.read(a.name, a.env)
		return read{found, make(found, a.host(a.env))}, nil
	}, func(r read, err error) {
		if err != nil {
			b.c.Log().WarnErr("extensions.read", logx.Code(err, "file_read"), "the installed extensions could not be read")
		} else {
			b.take(name, n, r.found)
		}
		then(r.made)
	})
}

func (b *book) Changed(name string) {
	b.readNow()
	b.c.Notify(installed.NotifyChanged, name)
}

// of is the extension name as it was read last; nil when none is installed.
func (b *book) of(name string) *extension.Installed {
	if i := slices.IndexFunc(b.list, func(x *extension.Installed) bool { return x.Name == name }); i >= 0 {
		return b.list[i]
	}
	return nil
}

func (b *book) Sending(name string) (extension.Sending, bool) {
	if x := b.of(name); x != nil {
		return x.Sends()
	}
	return extension.Sending{}, false
}

func (b *book) Silent(name string) string {
	if x := b.of(name); x != nil {
		return x.Silent()
	}
	return ""
}

func (b *book) Inboxes() []extension.InboxExtension {
	var out []extension.InboxExtension
	for _, x := range b.list {
		if s, ok := x.Sends(); ok && s.Inbox != nil {
			out = append(out, extension.InboxExtension{Name: x.Name, Inbox: *s.Inbox, Sending: s})
		}
	}
	return out
}

func (b *book) Gone(name string) bool {
	x := b.of(name)
	return x == nil || !x.Unread && x.Record.Messages == nil
}

func (b *book) Reporters() (on map[string]manifest.ReportChoice, unread []string) {
	on = map[string]manifest.ReportChoice{}
	for _, x := range b.list {
		if x.Unread {
			unread = append(unread, x.Name)
		} else if r := x.Record.Report; r != nil && r.On {
			on[x.Name] = *r
		}
	}
	return on, unread
}

func (b *book) NoteFailure(name, reason string) error {
	return extension.NoteFailure(b.lay, name, reason)
}

func (b *book) Failing() []string { return extension.Failing(b.lay) }

func (b *book) NoteReport(name string, n extension.ReportNote) error {
	return extension.NoteReport(b.lay, name, n)
}
