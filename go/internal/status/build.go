package status

import (
	"context"
	"sort"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// Sources of the values the core's own facts give.
const (
	sourceFolderList   = "folder list"
	sourceOnline       = "online verdict"
	sourceWaits        = "waiting actions"
	sourceClaude       = "Claude Code versions"
	sourcePlugin       = "plugin requests"
	sourceKeeper       = "keeper"
	sourceProgram      = "this program"
	sourceDeclared     = "declared limits"
	sourceStatus       = "status"
	sourceRecord       = "service record"
	sourceDataLocation = "data location"
)

// section is one object of the document under construction: the host's or
// a folder's.
type section struct {
	prefix string // "host" or "folders.<name>"
	fields map[string]any
	doc    *Doc
}

// put adds a field unless a contributor gave it already.
func (s *section) put(name string, v any, source string, at time.Time) {
	if _, ok := s.fields[name]; ok {
		return
	}
	s.set(name, v, source, at)
}

func (s *section) set(name string, v any, source string, at time.Time) {
	s.fields[name] = v
	s.doc.Sources[s.prefix+"."+name] = Source{Source: source, ReadAt: at.UTC()}
}

// Build makes the status document from the contributors and the core's facts.
// It runs in the loop.
func Build(c core.Core) Doc {
	now := c.Now().UTC()
	given := c.Status()
	doc := Doc{Schema: SchemaVersion, Host: map[string]any{}, Sources: map[string]Source{}, Folders: []map[string]any{}}

	for _, folder := range folderNames(c, given) {
		s := &section{prefix: "folders." + folder, fields: map[string]any{}, doc: &doc}
		for name, v := range given.Folders[folder] {
			s.set(name, v.Value, v.Source, v.At)
		}
		folderDefaults(c, s, folder, now)
		doc.Folders = append(doc.Folders, s.fields)
	}

	m := &section{prefix: "host", fields: map[string]any{}, doc: &doc}
	for name, v := range given.Host {
		m.set(name, v.Value, v.Source, v.At)
	}
	serviceRows(c, m, given.Services, now)
	hostDefaults(c, m, doc.Folders, given.Limits, now)
	doc.Host = m.fields

	doc.Events, doc.EventsUnread = openEvents(c)
	return doc
}

// folderNames lists the entry first and then the other folders, those the
// core knows and those a contributor named.
func folderNames(c core.Core, given *statusdoc.Doc) []string {
	set := map[string]bool{}
	for _, f := range c.Facts().Folders() {
		set[f] = true
	}
	for f := range given.Folders {
		set[f] = true
	}
	var out []string
	for f := range set {
		if f != core.EntryFolder {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	if set[core.EntryFolder] {
		out = append([]string{core.EntryFolder}, out...)
	}
	return out
}

// waitsForUnshown is what an action waits for while a session that is not shown, since it
// is of another account than the one in use, keeps the folder busy.
const waitsForUnshown = "other_account_session"

// folderDefaults fills the fields of a folder that the core's facts, holds
// and waiting actions answer, where no contributor gave them.
func folderDefaults(c core.Core, s *section, folder string, now time.Time) {
	f := c.Facts()
	s.put("short", folder, sourceFolderList, now)

	state, reason, source := StateUnknown, "", sourceOnline
	enabled, known := f.Enabled(folder)
	switch v := f.Online(ipc.Folder(folder)); {
	case known && !enabled:
		state, source = StateDisabled, sourceFolderList
	case known && !f.PathPresent(folder):
		state, source = StateMissing, sourceFolderList
	case v.State != "":
		state, reason = v.State, v.Reason
	}
	holds := c.Services().Holds(ipc.Folder(folder))
	if state == StateNeedsAction && reason == "" && len(holds) > 0 {
		reason = holds[0].Reason
	}
	s.put("state", state, source, now)
	if reason == "" {
		s.put("reason", nil, source, now)
	} else {
		s.put("reason", reason, source, now)
	}

	if v := f.ClaudeVersion(ipc.Folder(folder)); v != "" {
		s.put("version", v, sourceClaude, now)
	} else {
		s.put("version", Unknown, sourceClaude, now)
	}

	if waits := c.Services().Waits(ipc.Folder(folder)); len(waits) > 0 {
		w := waits[0]
		waiting := "idle"
		switch {
		case len(holds) > 0 && (w.Kind == whenidle.Restart || w.Kind == whenidle.Apply):
			waiting = "hold"
		case f.BusyUnshown(folder):
			waiting = waitsForUnshown
		}
		s.put("pending_action", map[string]any{"action": string(w.Kind), "reason": w.Reason,
			"waiting_for": waiting, "since": w.Since.UTC()}, sourceWaits, now)
	} else {
		s.put("pending_action", nil, sourceWaits, now)
	}

	s.put("needs_restart", f.PluginBehind(ipc.Folder(folder)), sourcePlugin, now)
	s.put("observed_at", now, sourceStatus, now)
}

// hostDefaults fills the host's fields: the schema, the name, the
// version, the keeper, the limits, the time and the summary: the host's own
// state, which is the entry's. A folder that needs something says so itself.
func hostDefaults(c core.Core, s *section, folders []map[string]any, held []statusdoc.Limit, now time.Time) {
	s.put("schema", SchemaVersion, sourceStatus, now)
	s.put("name", c.Host(), sourceProgram, now)
	s.put("nestbox_version", c.Version(), sourceProgram, now)
	s.put("observed_at", now, sourceStatus, now)

	summary := StateUnknown
	for _, f := range folders {
		if st, _ := f["state"].(string); f["short"] == core.EntryFolder && st != "" {
			summary = st
		}
	}
	s.put("summary", summary, sourceStatus, now)

	k := c.Facts().Keeper()
	keeper := map[string]any{"state": k.State, "since": nil}
	if !k.Since.IsZero() {
		keeper["since"] = k.Since.UTC()
	}
	s.put("keeper", keeper, sourceKeeper, now)

	s.put("limits", limits(c, held), sourceDeclared, now)
}

// limit is one stated limit that holds on this host.
type limit struct {
	Name string `json:"name" doc:"its name; docs/limits.md lists them all"`
	Text string `json:"text" doc:"the rule and what holds instead"`
}

// limits lists the declared limits that hold in this environment, and those that
// the modules say hold now.
func limits(c core.Core, held []statusdoc.Limit) []limit {
	out := []limit{}
	for _, l := range held {
		out = append(out, limit(l))
	}
	for _, l := range c.Limits() {
		out = append(out, limit{Name: l.Name, Text: l.Text})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// openEvents lists the open events the user sees in status, which are the
// events that need the user, and says whether they could not be read. Records
// are seen only on query.
func openEvents(c core.Core) (items []EventItem, unread bool) {
	out := []EventItem{}
	if c.Events() == nil {
		return out, false
	}
	evs, err := c.Events().Open(context.Background())
	if err != nil {
		c.Log().WarnErr("status.events", err, "the open events could not be read for the status")
		return out, true
	}
	var actions []events.Event
	for _, e := range evs {
		if e.Kind == events.Action {
			actions = append(actions, e)
		}
	}
	return itemsNewestFirst(actions), false
}

// hasFolder tells whether the document has the folder.
func hasFolder(d Doc, short string) bool {
	for _, f := range d.Folders {
		if f["short"] == short {
			return true
		}
	}
	return false
}

// onlyFolder is the document limited to one folder, its values' sources and
// the events of that folder and of the host as a whole; "" gives the
// document itself.
func onlyFolder(d Doc, short string) Doc {
	if short == "" {
		return d
	}
	out := Doc{Schema: d.Schema, Host: d.Host, Folders: []map[string]any{}, Events: []EventItem{}, Sources: map[string]Source{},
		EventsUnread: d.EventsUnread}
	for _, f := range d.Folders {
		if f["short"] == short {
			out.Folders = append(out.Folders, f)
		}
	}
	for _, e := range d.Events {
		if e.Folder == "" || e.Folder == short {
			out.Events = append(out.Events, e)
		}
	}
	for k, v := range d.Sources {
		if !strings.HasPrefix(k, "folders.") || strings.HasPrefix(k, "folders."+short+".") {
			out.Sources[k] = v
		}
	}
	return out
}
