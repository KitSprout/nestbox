// Package statusdoc is the status document the modules' status contributors
// fill in: the host's fields, each folder's and each service's, each with where
// it was read from and when.
package statusdoc

import (
	"sort"
	"time"

	"nestbox/internal/ipc"
)

// Unknown is the value of a status field that could not be read.
const Unknown = "unknown"

// Value is one value of the status with where it was read from and
// when.
type Value struct {
	Value  any
	Source string
	At     time.Time
}

// Fields are the values of one status section by field name: the
// host's, one folder's, or one service's.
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

// Host gives a host field, read now from source.
func (b *Builder) Host(field string, v any, source string) {
	b.HostAt(field, v, source, b.now)
}

// HostAt gives a host field read from source at at.
func (b *Builder) HostAt(field string, v any, source string, at time.Time) {
	if _, dup := b.doc.Host[field]; dup {
		b.dup(b.module, "host", field)
		return
	}
	b.doc.Host[field] = Value{Value: v, Source: source, At: at}
}

// Folder gives a field of a folder (the entry included), read now from
// source.
func (b *Builder) Folder(folder, field string, v any, source string) {
	b.FolderAt(folder, field, v, source, b.now)
}

// FolderAt gives a folder's field read from source at at.
func (b *Builder) FolderAt(folder, field string, v any, source string, at time.Time) {
	f := b.doc.Folders[folder]
	if f == nil {
		f = Fields{}
		b.doc.Folders[folder] = f
	}
	if _, dup := f[field]; dup {
		b.dup(b.module, "folder "+folder, field)
		return
	}
	f[field] = Value{Value: v, Source: source, At: at}
}

// ServiceAt gives a field of a service's row, read at from source.
func (b *Builder) ServiceAt(of ipc.Service, field string, v any, source string, at time.Time) {
	f := b.doc.Services[of]
	if f == nil {
		f = Fields{}
		b.doc.Services[of] = f
	}
	if _, dup := f[field]; dup {
		b.dup(b.module, "service "+of.Kind+"/"+of.Name, field)
		return
	}
	f[field] = Value{Value: v, Source: source, At: at}
}

// Limit lists a limit declared as one that holds at times.
func (b *Builder) Limit(name, text string) {
	b.doc.Limits = append(b.doc.Limits, Limit{Name: name, Text: text})
}

// UnknownHost gives a host field that could not be read.
func (b *Builder) UnknownHost(field, source string) { b.Host(field, Unknown, source) }

// UnknownFolder gives a folder's field that could not be read.
func (b *Builder) UnknownFolder(folder, field, source string) {
	b.Folder(folder, field, Unknown, source)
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
