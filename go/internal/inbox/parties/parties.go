// Package parties tells who writes a message and whom it is for: what the host's names,
// folders and sessions are, which of them a target names, the folder of a message without
// one, and between which of them a session may send.
package parties

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// The types of a source and of a target.
const (
	SourceSession = "session"
	// SourceFolder is a session opened by hand in a listed folder: it has no
	// address, so the folder is the sender and an answer goes there.
	SourceFolder  = "folder"
	SourceNestbox = "nestbox"
	// SourceExtension is an installed extension that sends messages, proven
	// by its credential; its id is its name.
	SourceExtension = "extension"
	// SourcePerson is a person elsewhere whose message an inbox extension
	// brought in; its id is the person's name.
	SourcePerson = "person"
	// Reserved for messages from outside this host; refused until built.
	SourceExternal = "external"

	TargetSession = "session"
	TargetFolder  = "folder"
	TargetHost    = "host"
	TargetNone    = "none"
	// TargetExtension is an extension that takes messages.
	TargetExtension = "extension"
	// TargetPerson is a person elsewhere, reached through the inbox
	// extension that registered the name.
	TargetPerson = "person"
)

// World is what a write and a delivery look up: the host's names, the
// listed folders and the recorded sessions.
type World struct {
	Hosts    []string // current name first, then the earlier ones
	Folders  []string // listed folders, the entry first
	Sessions []records.SessionRecord
}

// Look reads the world in tx. Without a module that keeps the folders'
// records only the host's current name is known; without one that keeps
// the sessions, the sessions nestbox knows are running.
func Look(c core.Core, tx *store.Tx) (World, error) {
	w := World{Hosts: records.Hosts(c, tx), Folders: []string{core.EntryFolder}}
	for _, f := range c.Settings().Folders() {
		if !slices.Contains(w.Folders, f) {
			w.Folders = append(w.Folders, f)
		}
	}
	sessions, err := records.Sessions(c, tx)
	if err != nil && !errors.Is(err, records.ErrNoReader) {
		return w, err
	}
	w.Sessions = sessions
	return w, nil
}

// Hosts are the names that this host has and had.
func Hosts(c core.Core) []string {
	return core.Hosts(c)
}

// Account is the account a message belongs to: for a session that session's,
// whoever wrote it; else, where a session wrote it, that session's, or the one in
// use while that is not known; else none.
func Account(c core.Core, w World, src form.Source, t Resolved) string {
	if t.Organization != "" {
		return t.Organization
	}
	if !BySession(src) {
		return ""
	}
	for _, s := range w.Sessions {
		if s.ID == src.ID && s.Organization != "" {
			return s.Organization
		}
	}
	return c.Facts().Account()
}

// BySession says whether a session wrote it, one opened by hand included.
func BySession(s form.Source) bool { return s.Type == SourceSession || s.Type == SourceFolder }

// WithoutHost is the address of a session without the name of its host.
func WithoutHost(address string) string {
	if parts := strings.Split(address, "/"); len(parts) == 3 {
		return parts[1] + "/" + parts[2]
	}
	return address
}

// NamesOf are the names that a from can give a source by: its id, and its folder and its
// address, those of this host with any of the host's names in front or without.
func NamesOf(hosts []string, s form.Source) []string {
	var out []string
	add := func(name string) {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	add(s.Folder)
	add(s.Address)
	add(s.ID)
	if BySession(s) && s.Folder != "" {
		short := []string{s.Folder}
		if host, rest, ok := strings.Cut(s.Address, "/"); ok && slices.Contains(hosts, host) {
			add(rest)
			short = append(short, rest)
		}
		for _, host := range hosts {
			for _, name := range short {
				add(host + "/" + name)
			}
		}
	}
	return out
}

// Known is what an item can name on this host.
func Known(c core.Core, w World) items.Known {
	k := items.Known{Hosts: w.Hosts, Folders: w.Folders, New: true}
	for _, s := range w.Sessions {
		switch {
		case s.Address == "":
		case c.Facts().OfAccountInUse(s.Organization):
			k.Sessions = append(k.Sessions, WithoutHost(s.Address))
		default:
			k.Away = append(k.Away, WithoutHost(s.Address))
		}
	}
	return k
}

func (w World) isHost(name string) bool    { return slices.Contains(w.Hosts, name) }
func (w World) isFolder(short string) bool { return slices.Contains(w.Folders, short) }

// session finds a session by its id, its local id or its address, in any form that
// names it (records.Addresses).
func (w World) session(name string) (records.SessionRecord, bool) {
	addresses := records.Addresses(w.Hosts, name)
	for _, c := range w.Sessions {
		if c.ID == name || c.LocalID != "" && c.LocalID == name || c.Address != "" && slices.Contains(addresses, c.Address) {
			return c, true
		}
	}
	return records.SessionRecord{}, false
}

// Resolved is a target as a write finds it.
type Resolved struct {
	form.Target
	OtherHost bool
	// Organization is the account of a session, "" where it is not known.
	Organization string
}

// Resolve reads a target as it was given: empty for none; a folder's short
// name or <host>/<name>; the host's name; a session's id or
// address, that of this host's with the host or without. An address of another host is kept as given; one of this
// host that names nothing is unknown.
func Resolve(c core.Core, w World, to string) (Resolved, bool) {
	to = strings.TrimSpace(to)
	if to == "" {
		return Resolved{Target: form.Target{Type: TargetNone}}, true
	}
	if name, ok := extension.Named(to); ok {
		if _, sends := core.Extensions(c).Sending(name); sends {
			return Resolved{Target: form.Target{Type: TargetExtension, Address: to}}, true
		}
		return Resolved{}, false
	}
	parts := strings.Split(to, "/")
	switch len(parts) {
	case 1:
		switch {
		case w.isFolder(to):
			return Resolved{Target: form.Target{Type: TargetFolder, Address: w.Hosts[0] + "/" + to, Folder: to}}, true
		case w.isHost(to) || to == TargetHost:
			return Resolved{Target: form.Target{Type: TargetHost, Address: w.Hosts[0], Folder: core.EntryFolder}}, true
		}
	case 2:
		switch {
		case w.isHost(parts[0]) && w.isFolder(parts[1]):
			return Resolved{Target: form.Target{Type: TargetFolder, Address: w.Hosts[0] + "/" + parts[1], Folder: parts[1]}}, true
		case !w.isHost(parts[0]) && !w.isFolder(parts[0]):
			return Resolved{Target: form.Target{Type: TargetFolder, Address: to}, OtherHost: true}, true
		}
		// <folder>/<n>: a session of this host, written without the host.
	case 3:
		if !w.isHost(parts[0]) {
			return Resolved{Target: form.Target{Type: TargetSession, Address: to}, OtherHost: true}, true
		}
	}
	if c, ok := w.session(to); ok && (c.Folder == "" || w.isFolder(c.Folder)) {
		if c.Address == "" && c.Folder != "" { // opened by hand: its folder stands for it
			return Resolved{Target: form.Target{Type: TargetFolder, Address: w.Hosts[0] + "/" + c.Folder, Folder: c.Folder}}, true
		}
		return Resolved{Target: form.Target{Type: TargetSession, Address: c.Address, Folder: c.Folder, Session: c.ID},
			Organization: c.Organization}, true
	}
	return Resolved{}, false
}

// Whole is a target as it is recorded where it could not be written to: the short name of
// a folder and the short address of a session get the name of this host in front.
func (w World) Whole(to string) string {
	folder, rest, two := strings.Cut(to, "/")
	switch {
	case !two && !w.isHost(to), two && records.IsSeq(rest) && !w.isFolder(rest) && (w.isHost(folder) || w.isFolder(folder)):
		return w.Hosts[0] + "/" + to
	}
	return to
}

// Dispatch gives an untargeted message its folder: the first rule that
// matches and names a listed folder, else the default handler when it is
// listed, else the entry. A rule naming a folder that is gone is skipped.
func Dispatch(c core.Core, w World, src form.Source, labels []string) (folder, why string) {
	set := c.Settings()
	list, err := rules.Parse(keyDispatch.Get(set))
	if err == nil {
		for i, r := range list {
			if r.Matches(NamesOf(w.Hosts, src), src.Type == SourceNestbox, labels) && w.isFolder(r.To) {
				return r.To, "rule " + itoa(i+1)
			}
		}
	}
	if h := keyUntargeted.Get(set); h != "" && w.isFolder(h) {
		return h, "default handler"
	}
	return core.EntryFolder, "no rule or default handler: the entry"
}

// ScopeText says what a session of the folder may do only within its scope.
func ScopeText(from, may string) string {
	if from == core.EntryFolder {
		return fmt.Sprintf("The entry may %s only to itself and its scope pairs (entry.messaging.scope)", may)
	}
	return fmt.Sprintf("Folder %s may %s only to its own folder, the entry and its scope pairs (folder.messaging.scope)", from, may)
}

// InScope reports whether a session of folder from may send to folder
// to: anywhere under scope host; under scope folder only to its own
// folder, the entry and its scope pairs.
func InScope(c core.Core, from, to string) bool {
	set := c.Settings()
	scope, pairs := keyDefaultScope.Get(set), keyDefaultPairs.Get(set)
	switch {
	case from == core.EntryFolder:
		scope, pairs = keyEntryScope.Get(set), keyEntryPairs.Get(set)
	case set.HasFolder(from):
		scope, pairs = keyFolderScope.For(set, from), keyFolderPairs.For(set, from)
	}
	if scope != scopeFolder || to == from || to == core.EntryFolder {
		return true
	}
	for _, p := range pairs {
		t, _ := p.(map[string]any)
		pf, _ := t["from"].(string)
		pt, _ := t["to"].(string)
		if pt == to && (pf == "" || pf == from) {
			return true
		}
	}
	return false
}

// Rule is one rule of the rules file and the folder it names.
type Rule struct{ Line, Folder string }

// Rules are the default handler and the dispatch rules, as "default
// handler" and "dispatch rule <n>".
func Rules(set *settings.Set) []Rule {
	out := []Rule{{"default handler", keyUntargeted.Get(set)}}
	list, _ := rules.Parse(keyDispatch.Get(set))
	for i, r := range list {
		out = append(out, Rule{"dispatch rule " + itoa(i+1), r.To})
	}
	return out
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// Nameable is what a setting can name on this host now, but for a new session.
func Nameable(c core.Core) (k items.Known, err error) {
	err = c.Tx(func(tx *store.Tx) error {
		w, err := Look(c, tx)
		w.Sessions = slices.DeleteFunc(w.Sessions, func(s records.SessionRecord) bool { return s.Gone })
		k = Known(c, w)
		k.New = false
		return err
	})
	return k, err
}
