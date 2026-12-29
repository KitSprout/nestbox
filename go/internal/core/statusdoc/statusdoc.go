// Package statusdoc is the status document the modules' status contributors
// fill in: the host's fields, each folder's and each service's, each with where
// it was read from and when. The names are those of the answer. The fields of one
// module stand in one object of the host; a member that another module gives, or that is
// read by itself, is named by its path: "inbox.blocked" beside "inbox".
package statusdoc

import (
	"sort"
	"time"

	"nestbox/internal/ipc"
)

// Value is one value of the status with where it was read from and when. A nil value
// says that there is none, or that it is not known yet; Unread that it could not be
// read, which is another thing.
type Value struct {
	Value  any
	Unread bool
	Source string
	At     time.Time
}

// Fields are the values of one status section by field name, of the host by their
// paths: the host's, one folder's, or one service's.
type Fields map[string]Value

// Doc is what the status contributors gave: the host's fields and
// the fields of each folder they named, by the folder's short name, and of each
// service that has a row of its own.
type Doc struct {
	Host     Fields
	Folders  map[string]Fields
	Services map[ipc.Service]Fields
	Limits   []Limit
}

// Limit is a declared limit that holds now, for a cause a module sees, with what
// it says of that.
type Limit struct{ Name, Text string }

// FolderNames lists the folders the contributors named, sorted.
func (d *Doc) FolderNames() []string {
	out := make([]string, 0, len(d.Folders))
	for f := range d.Folders {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// Builder collects the values a status contributor gives. A field is
// given once: when two contributors give the same field, the first one's
// value stands and the second is logged.
type Builder struct {
	now    time.Time
	doc    *Doc
	module string
	dup    func(module, scope, field string)
}

// Now is the moment the status is made, the time of a value read at once.
func (b *Builder) Now() time.Time { return b.now }

// Host gives a field of the host, or by its path a member of one that is an object,
// read now from source.
func (b *Builder) Host(field string, v any, source string) {
	b.HostAt(field, v, source, b.now)
}

// HostAt gives a host field read from source at at.
func (b *Builder) HostAt(field string, v any, source string, at time.Time) {
	b.put(b.doc.Host, "host", field, Value{Value: v, Source: source, At: at})
}

func (b *Builder) put(in Fields, scope, field string, v Value) {
	if _, dup := in[field]; dup {
		b.dup(b.module, scope, field)
		return
	}
	in[field] = v
}

// Folder gives a field of a folder (the entry included), read now from
// source.
func (b *Builder) Folder(folder, field string, v any, source string) {
	b.FolderAt(folder, field, v, source, b.now)
}

// FolderAt gives a folder's field read from source at at.
func (b *Builder) FolderAt(folder, field string, v any, source string, at time.Time) {
	b.put(b.folder(folder), "folder "+folder, field, Value{Value: v, Source: source, At: at})
}

func (b *Builder) folder(folder string) Fields {
	f := b.doc.Folders[folder]
	if f == nil {
		f = Fields{}
		b.doc.Folders[folder] = f
	}
	return f
}

// ServiceAt gives a field of a service's row, read at from source.
func (b *Builder) ServiceAt(of ipc.Service, field string, v any, source string, at time.Time) {
	b.put(b.service(of), "service "+of.Kind+"/"+of.Name, field, Value{Value: v, Source: source, At: at})
}

func (b *Builder) service(of ipc.Service) Fields {
	f := b.doc.Services[of]
	if f == nil {
		f = Fields{}
		b.doc.Services[of] = f
	}
	return f
}

// Limit lists a limit declared as one that holds at times.
func (b *Builder) Limit(name, text string) {
	b.doc.Limits = append(b.doc.Limits, Limit{Name: name, Text: text})
}

// UnreadHost gives a field of the host, or a member of one by its path, that could not be
// read from source at at.
func (b *Builder) UnreadHost(field, source string, at time.Time) {
	b.put(b.doc.Host, "host", field, Value{Unread: true, Source: source, At: at})
}

// UnreadFolder gives a folder's field that could not be read.
func (b *Builder) UnreadFolder(folder, field, source string, at time.Time) {
	b.put(b.folder(folder), "folder "+folder, field, Value{Unread: true, Source: source, At: at})
}

// UnreadService gives a field of a service's row that could not be read.
func (b *Builder) UnreadService(of ipc.Service, field, source string, at time.Time) {
	b.put(b.service(of), "service "+of.Kind+"/"+of.Name, field, Value{Unread: true, Source: source, At: at})
}

// Contributor gives the values of the module's part of the status. It
// runs in the loop each time a status is made and must not block.
type Contributor func(b *Builder)

// Part is one module's contributor.
type Part struct {
	Module string
	Fn     Contributor
}

// Build runs the contributors, in the order they were registered; dup hears
// of a field given twice.
func Build(now time.Time, parts []Part, dup func(module, scope, field string)) *Doc {
	doc := &Doc{Host: Fields{}, Folders: map[string]Fields{}, Services: map[ipc.Service]Fields{}}
	b := &Builder{now: now, doc: doc, dup: dup}
	for _, p := range parts {
		b.module = p.Module
		p.Fn(b)
	}
	return doc
}
