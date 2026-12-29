package inbox

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/store"
)

// world is what a write and a delivery look up: the host's names, the
// listed folders and the recorded sessions.
type world struct {
	hosts    []string // current name first, then the earlier ones
	folders  []string // listed folders, the entry first
	sessions []core.SessionRecord
}

// lookWorld reads the world in tx. Without a module that keeps the folders'
// records only the host's current name is known; without one that keeps
// the sessions, the sessions nestbox knows are running.
func (m *Module) lookWorld(tx *store.Tx) (world, error) {
	w := world{hosts: []string{m.c.Host()}, folders: []string{core.EntryFolder}}
	if recs, err := core.Folders(m.c, tx); err == nil {
		for _, n := range recs.HostNames {
			if !slices.Contains(w.hosts, n) {
				w.hosts = append(w.hosts, n)
			}
		}
	}
	for _, f := range m.c.Settings().Folders() {
		if !slices.Contains(w.folders, f) {
			w.folders = append(w.folders, f)
		}
	}
	sessions, err := core.Sessions(m.c, tx)
	if err != nil && !errors.Is(err, core.ErrNoReader) {
		return w, err
	}
	w.sessions = sessions
	return w, nil
}

// account is the account a message belongs to: for a session that session's,
// whoever wrote it; else, where a session wrote it, that session's, or the one in
// use while that is not known; else none.
func (m *Module) account(w world, src Source, t resolved) string {
	if t.organization != "" {
		return t.organization
	}
	if !bySession(src) {
		return ""
	}
	for _, s := range w.sessions {
		if s.ID == src.ID && s.Organization != "" {
			return s.Organization
		}
	}
	return m.c.Facts().Account()
}

// bySession says whether a session wrote it, one opened by hand included.
func bySession(s Source) bool { return s.Type == SourceSession || s.Type == SourceFolder }

// accounts are the accounts of the recorded sessions, by their ids.
func (m *Module) accounts(tx *store.Tx) (map[string]string, error) {
	sessions, err := core.Sessions(m.c, tx)
	if err != nil && !errors.Is(err, core.ErrNoReader) {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range sessions {
		out[s.ID] = s.Organization
	}
	return out, nil
}

func (m *Module) accountOf(tx *store.Tx, session string) (string, error) {
	all, err := m.accounts(tx)
	return all[session], err
}

// sameAccount says whether a message may come into a session by itself, by the
// accounts of both; one that is not known hinders nothing. A session goes on under
// the account it was begun under when another one is logged in.
func sameAccount(message, session string) bool {
	return message == "" || session == "" || message == session
}

func refuseOtherAccount(to string) *Refusal {
	return &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("Session %s belongs to another account than the one in use; "+
		"nothing was sent.", to)}
}

func (w world) isHost(name string) bool    { return slices.Contains(w.hosts, name) }
func (w world) isFolder(short string) bool { return slices.Contains(w.folders, short) }

// session finds a session by its id, its local id or its address (the
// host part may be an earlier name of this host).
func (w world) session(name string) (core.SessionRecord, bool) {
	for _, c := range w.sessions {
		if c.ID == name || c.LocalID != "" && c.LocalID == name || c.Address != "" && c.Address == name {
			return c, true
		}
	}
	if mach, rest, ok := strings.Cut(name, "/"); ok && w.isHost(mach) {
		for _, c := range w.sessions {
			if _, r, ok := strings.Cut(c.Address, "/"); ok && r == rest {
				return c, true
			}
		}
	}
	return core.SessionRecord{}, false
}

// resolved is a target as a write finds it.
type resolved struct {
	Target
	otherHost bool
	// organization is the account of a session, "" where it is not known.
	organization string
}

// resolve reads a target as it was given: empty for none; a folder's short
// name or <host>/<name>; the host's name; a session's id or
// address. An address of another host is kept as given; one of this
// host that names nothing is unknown.
func (m *Module) resolve(w world, to string) (resolved, bool) {
	to = strings.TrimSpace(to)
	if to == "" {
		return resolved{Target: Target{Type: TargetNone}}, true
	}
	if name, ok := extension.Named(to); ok {
		if _, sends := core.Extensions(m.c).Sending(name); sends {
			return resolved{Target: Target{Type: TargetExtension, Address: to}}, true
		}
		return resolved{}, false
	}
	parts := strings.Split(to, "/")
	switch len(parts) {
	case 1:
		switch {
		case w.isFolder(to):
			return resolved{Target: Target{Type: TargetFolder, Address: w.hosts[0] + "/" + to, Folder: to}}, true
		case w.isHost(to) || to == TargetHost:
			return resolved{Target: Target{Type: TargetHost, Address: w.hosts[0], Folder: core.EntryFolder}}, true
		}
	case 2:
		if !w.isHost(parts[0]) && w.isFolder(parts[0]) {
			// <folder>/<n>: a session of this host, written without the host.
			to = w.hosts[0] + "/" + to
			break
		}
		if !w.isHost(parts[0]) {
			return resolved{Target: Target{Type: TargetFolder, Address: to}, otherHost: true}, true
		}
		if w.isFolder(parts[1]) {
			return resolved{Target: Target{Type: TargetFolder, Address: w.hosts[0] + "/" + parts[1], Folder: parts[1]}}, true
		}
		return resolved{}, false
	case 3:
		if !w.isHost(parts[0]) {
			return resolved{Target: Target{Type: TargetSession, Address: to}, otherHost: true}, true
		}
	}
	if c, ok := w.session(to); ok && (c.Folder == "" || w.isFolder(c.Folder)) {
		if c.Address == "" && c.Folder != "" { // opened by hand: its folder stands for it
			return resolved{Target: Target{Type: TargetFolder, Address: w.hosts[0] + "/" + c.Folder, Folder: c.Folder}}, true
		}
		return resolved{Target: Target{Type: TargetSession, Address: c.Address, Folder: c.Folder, Session: c.ID},
			organization: c.Organization}, true
	}
	return resolved{}, false
}

// dispatch gives an untargeted message its folder: the first rule that
// matches and names a listed folder, else the default handler when it is
// listed, else the entry. A rule naming a folder that is gone is skipped.
func (m *Module) dispatch(w world, src Source, labels []string) (folder, why string) {
	set := m.c.Settings()
	list, err := rules.Parse(keyDispatch.Get(set))
	if err == nil {
		for i, r := range list {
			if r.Matches(src.Folder, src.Address, src.Type == SourceNestbox, labels) && w.isFolder(r.To) {
				return r.To, "rule " + itoa(i+1)
			}
		}
	}
	if h := keyUntargeted.Get(set); h != "" && w.isFolder(h) {
		return h, "default handler"
	}
	return core.EntryFolder, "no rule or default handler: the entry"
}

// inScope reports whether a session of folder from may send to folder
// to: anywhere under scope host; under scope folder only to its own
// folder, the entry and its scope pairs. The entry sends under the host's
// default.
func (m *Module) inScope(from, to string) bool {
	set := m.c.Settings()
	scope, pairs := keyDefaultScope.Get(set), keyDefaultPairs.Get(set)
	if from != core.EntryFolder && set.HasFolder(from) {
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

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}
