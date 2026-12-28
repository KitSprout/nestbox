package ipc

import (
	"cmp"
	"strings"
)

// Service names a service, a process the keeper holds: by its kind and its
// name, since a folder and an extension can have the same name. Whatever
// concerns a service embeds it. It has no text form of its own, so that nobody
// takes one text for another service's.
type Service struct {
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"`
}

// The kinds of service. The keeper holds one of any other kind just the same.
const (
	KindEntry     = "entry"     // the entry's Remote Control server, by the name of the kind
	KindFolder    = "folder"    // a folder's Remote Control server, by the folder's short name
	KindExtension = "extension" // an extension's background program, by the extension's name
)

// Folder is the service of the folder short, which is the entry's when short
// is the entry's reserved name.
func Folder(short string) Service {
	if short == KindEntry {
		return Service{KindEntry, short}
	}
	return Service{KindFolder, short}
}

// Extension is the background service of the extension name.
func Extension(name string) Service { return Service{KindExtension, name} }

// Folder is the short name of the folder whose service s is, the entry
// included; false for a service that is no folder's.
func (s Service) Folder() (short string, ok bool) {
	if s.Kind == KindEntry || s.Kind == KindFolder {
		return s.Name, true
	}
	return "", false
}

// Parts is the kind and the name, for what takes both, as the places of the
// service's files do.
func (s Service) Parts() (kind, name string) { return s.Kind, s.Name }

// othersPlace is where the services that are no folder's stand among the
// folders' short names, none of which has a colon.
const othersPlace = "ext:"

// CompareServices is the order of services in files, messages and texts: the
// entry and the folders by their names, and the others together at one place
// among them, by kind and name.
func CompareServices(a, b Service) int {
	place := func(s Service) string {
		if short, ok := s.Folder(); ok {
			return short
		}
		return othersPlace
	}
	return cmp.Or(strings.Compare(place(a), place(b)), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name))
}
