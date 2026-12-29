package view

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// The Claude Code keys the two settings screens always show.
const (
	ccDefaultMode = "permissions.defaultMode"
	ccSandbox     = "sandbox.enabled"
	ccModel       = "model"
	ccInbound     = "crossSessionInbound"
	ccDeny        = "permissions.deny"
	ccAsk         = "permissions.ask"
	ccAllow       = "permissions.allow"
)

// unknownWord is a value, or a level, that cannot be read.
const unknownWord = "unknown"

// hostKeys are the host's keys the overview always shows with their
// values; other host keys follow only when set to another value than
// their default.
var hostKeys = []string{"host_name", "update.claude", "update.nestbox", "backup.destination", "usage.record",
	"protect.files", values.KeyByHand}

// FolderRow is one folder of the overview: the values in effect for a new
// session of its service, read at the request. An empty text is a value
// no level sets; "unknown" one a level that could set it cannot be read.
type FolderRow struct {
	Folder         string `json:"folder"`
	PermissionMode string `json:"permission_mode"`
	Sandbox        string `json:"sandbox"` // on, off or unknown
	Model          string `json:"model"`
	// Subscribe is the folder's subscription list (the entry's for the
	// entry), as the settings hold it.
	Subscribe json.RawMessage `json:"subscribe"`
	// Messaging is the folder's messaging scope; the entry sends under the
	// host's.
	Messaging string `json:"messaging"`
	Inbound   string `json:"inbound"` // crossSessionInbound
	// Unread names the values that are not known, a level that could set
	// them being unread.
	Unread []string `json:"unread,omitempty"`
}

// KeyRow is one key of a folder's screen: its value in effect as shown (a
// list or an object as a count and its noun; "" when no level sets it) and
// the levels it comes from, highest first (none when no level sets it).
type KeyRow struct {
	Key    string   `json:"key"`
	Value  string   `json:"value"`
	Levels []string `json:"levels"`
	// JSON is the value as JSON, nil for none; a list or an object has its
	// Count instead. NotRead says a level that could set it could not be read:
	// such a row has a text and neither of the two.
	JSON    json.RawMessage `json:"json,omitempty"`
	Count   *int            `json:"count,omitempty"`
	NotRead bool            `json:"-"`
}

// unreadRow is a key whose value a level that cannot be read could set.
func unreadRow(key, level string) KeyRow {
	return KeyRow{Key: key, Value: unknownWord, Levels: []string{level}, NotRead: true}
}

// countRow is a key whose value is a list or an object of n things.
func countRow(key string, n int, noun [2]string, levels []string) KeyRow {
	return KeyRow{Key: key, Value: values.Counted(n, noun), Levels: levels, Count: &n}
}

// textRow is a key whose value is a text.
func textRow(key, value string, levels []string) KeyRow {
	r := KeyRow{Key: key, Value: value, Levels: levels}
	if value != "" {
		r.JSON, _ = json.Marshal(value)
	}
	return r
}

// folderKeys are the names of a folder's own nestbox keys the screens read;
// the entry has keys of its own and sends under the host's scope.
type folderKeys struct {
	mode, subscribe, messaging, peer string
	scope                            decl.Scope
}

func keysFor(short string) folderKeys {
	if short == core.EntryFolder {
		return folderKeys{"entry.permission_mode", "entry.subscribe", "defaults.messaging.scope", "entry.peer_messages", decl.Entry}
	}
	return folderKeys{"folder.permission_mode", "folder.subscribe", "folder.messaging.scope", "folder.peer_messages", decl.Folder}
}

// claudeView reads a folder's Claude Code settings files now and combines
// them as Claude Code does. Of the service settings file nestbox writes only
// the deny rules count (the file protections); its other entries are
// nestbox's own plumbing, listed by --effective and the JSON.
func (rd *Reader) claudeView(short, path string) (ccsettings.Effective, []ccsettings.Content, error) {
	files, err := rd.loc.Files(path)
	if err != nil {
		return ccsettings.Effective{}, nil, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: rd.c.Layout().ServiceSettings(ipc.Folder(short).Parts())}
	contents := ccsettings.ReadAll(files)
	for i, c := range contents {
		if c.File.Scope == ccsettings.Service {
			contents[i] = denyOnly(c)
		}
	}
	return ccsettings.Combine(contents, files.ManagedErr, values.StartMode(rd.c, rd.c.Settings(), short)), contents, nil
}

// denyOnly keeps of a settings file its deny rules alone.
func denyOnly(c ccsettings.Content) ccsettings.Content {
	if !c.Exists || c.ParseErr != nil || c.ReadErr != nil {
		return c
	}
	var doc struct {
		Permissions struct {
			Deny json.RawMessage `json:"deny"`
		} `json:"permissions"`
	}
	if json.Unmarshal(c.Data, &doc) != nil {
		return c
	}
	c.Data = []byte("{}")
	if len(doc.Permissions.Deny) > 0 {
		c.Data, _ = json.Marshal(map[string]any{"permissions": map[string]json.RawMessage{"deny": doc.Permissions.Deny}})
	}
	return c
}

// scalarRow is a Claude Code key's value in effect and its level: "" and no
// level when none sets it; not read, with the unread level, when a level that
// could set it cannot be read.
func scalarRow(e ccsettings.Effective, path string) KeyRow {
	s, ok := e.Setting(path)
	var from ccsettings.Scope
	if ok {
		from = s.File.Scope
	}
	if top, unread := e.UnreadAbove(from); unread {
		return unreadRow(path, top.String())
	}
	if !ok {
		return KeyRow{Key: path}
	}
	return KeyRow{Key: path, Value: values.Cell(s.Value), Levels: []string{from.String()}, JSON: s.Value}
}

// modeRow is the mode a new session starts in, the key it is set by and
// its level: the start mode (the folder's or the entry's own key), else
// permissions.defaultMode of the level that counts, else Claude Code's
// default with no level.
func modeRow(e ccsettings.Effective, k folderKeys) KeyRow {
	switch e.Mode.Source {
	case ccsettings.ModeFromStart:
		return textRow(k.mode, e.Mode.Value, []string{k.scope.String()})
	case ccsettings.ModeFromSettings:
		if top, unread := e.UnreadAbove(e.Mode.File.Scope); unread {
			return unreadRow(ccDefaultMode, top.String())
		}
		return textRow(ccDefaultMode, e.Mode.Value, []string{e.Mode.File.Scope.String()})
	}
	if top, unread := e.UnreadAbove(0); unread {
		return unreadRow(ccDefaultMode, top.String())
	}
	return textRow(ccDefaultMode, e.Mode.Value, nil)
}

// sandboxRow is sandbox.enabled in effect; unset is false.
func sandboxRow(e ccsettings.Effective) KeyRow {
	r := scalarRow(e, ccSandbox)
	if r.Value == "" {
		r.Value, r.JSON = "false", json.RawMessage("false")
	}
	return r
}

// levelNames are the levels of files, each once, highest first.
func levelNames(files []ccsettings.File) []string {
	scopes := make([]ccsettings.Scope, 0, len(files))
	for _, f := range files {
		if !slices.Contains(scopes, f.Scope) {
			scopes = append(scopes, f.Scope)
		}
	}
	slices.Sort(scopes)
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = s.String()
	}
	return out
}

// nouns name what a list or an object of Claude Code holds; another list
// holds items and another object keys. The MCP keys hold MCP servers, in the
// protocol's word: they are not nestbox's services.
var nouns = map[string][2]string{
	ccDeny: {"rule", "rules"}, ccAsk: {"rule", "rules"}, ccAllow: {"rule", "rules"},
	"permissions.additionalDirectories": {"directory", "directories"},
	"enabledPlugins":                    {"plugin", "plugins"},
	"hooks":                             {"hook", "hooks"},
	"env":                               {"variable", "variables"},
	"mcpServers":                        {"server", "servers"},
	"enabledMcpjsonServers":             {"server", "servers"},
	"disabledMcpjsonServers":            {"server", "servers"},
	"extraKnownMarketplaces":            {"marketplace", "marketplaces"},
	"availableModels":                   {"model", "models"},
	"folder.service.extra_flags":        {"flag", "flags"},
	"entry.service.extra_flags":         {"flag", "flags"},
	"folder.messaging.scope_pairs":      {"pair", "pairs"},
}

func nounOf(path string, object bool) [2]string {
	if n, ok := nouns[path]; ok {
		return n
	}
	if object {
		return [2]string{"key", "keys"}
	}
	return [2]string{"item", "items"}
}

// rulesRow is one kind of permission rule as a count with its levels.
func rulesRow(e ccsettings.Effective, path string, rules []ccsettings.Rule) KeyRow {
	if top, unread := e.UnreadAbove(0); unread {
		return unreadRow(path, top.String())
	}
	files := make([]ccsettings.File, len(rules))
	for i, r := range rules {
		files[i] = r.File
	}
	return countRow(path, len(rules), nounOf(path, false), levelNames(files))
}

// claudeRows are the Claude Code keys of a folder's screen: the mode, the
// sandbox, the deny rules, the model and crossSessionInbound always, every
// other key only when a level sets it and it is of a kind the screen is for
// (any heading but "other"); the keys of the kind "other" are only counted.
// A list or an object (the leaves under one top-level key, as
// enabledPlugins or env) is one row with a count. The leaves under
// permissions and sandbox are keys of their own.
func claudeRows(e ccsettings.Effective, k folderKeys) (rows []KeyRow, others int) {
	var out []KeyRow
	out = append(out, modeRow(e, k), sandboxRow(e), rulesRow(e, ccDeny, e.Rules.Deny))
	if len(e.Rules.Ask) > 0 {
		out = append(out, rulesRow(e, ccAsk, e.Rules.Ask))
	}
	if len(e.Rules.Allow) > 0 {
		out = append(out, rulesRow(e, ccAllow, e.Rules.Allow))
	}
	shown := map[string]bool{ccDefaultMode: true, ccSandbox: true, ccModel: true, ccInbound: true}
	// The other keys under permissions and sandbox, then the model, then
	// every other top-level key in name order.
	var own, other []KeyRow
	groups := map[string][]string{} // top-level key -> leaf paths
	for _, s := range e.Settings {
		if shown[s.Path] {
			continue
		}
		top, _, nested := strings.Cut(s.Path, ".")
		switch {
		case top == "permissions" || top == "sandbox":
			own = append(own, scalarRow(e, s.Path))
		case nested:
			groups[top] = append(groups[top], s.Path)
		default:
			other = append(other, scalarRow(e, s.Path))
		}
	}
	for _, l := range e.Lists {
		top, _, nested := strings.Cut(l.Path, ".")
		switch {
		case top == "permissions" || top == "sandbox":
			own = append(own, listRow(e, l))
		case nested:
			groups[top] = append(groups[top], l.Path)
		default:
			other = append(other, listRow(e, l))
		}
	}
	for top := range groups {
		other = append(other, objectRow(e, top))
	}
	byKey := func(a, b KeyRow) int { return strings.Compare(a.Key, b.Key) }
	slices.SortFunc(own, byKey)
	other = slices.DeleteFunc(other, func(r KeyRow) bool {
		if HeadingOf(r.Key) == HeadingOther {
			others++
			return true
		}
		return false
	})
	slices.SortFunc(other, byKey)
	out = append(out, own...)
	out = append(out, scalarRow(e, ccModel))
	out = append(out, other...)
	return append(out, scalarRow(e, ccInbound)), others
}

// listRow is a list key as the count of its items, combined across levels.
func listRow(e ccsettings.Effective, l ccsettings.List) KeyRow {
	if top, unread := e.UnreadAbove(0); unread {
		return unreadRow(l.Path, top.String())
	}
	files := make([]ccsettings.File, len(l.Items))
	for i, it := range l.Items {
		files[i] = it.File
	}
	return countRow(l.Path, len(l.Items), nounOf(l.Path, false), levelNames(files))
}

// objectRow is a top-level object key as a count: the plugins turned on for
// enabledPlugins, the hook commands for hooks, the keys below it otherwise;
// with every level its leaves come from.
func objectRow(e ccsettings.Effective, top string) KeyRow {
	if t, unread := e.UnreadAbove(0); unread {
		return unreadRow(top, t.String())
	}
	prefix := top + "."
	var files []ccsettings.File
	names := map[string]bool{}
	n := 0
	for _, s := range e.Settings {
		rest, ok := strings.CutPrefix(s.Path, prefix)
		if !ok {
			continue
		}
		files = append(files, s.File)
		name, _, _ := strings.Cut(rest, ".")
		switch top {
		case "enabledPlugins":
			if string(s.Value) == "true" {
				n++
			}
		default:
			names[name] = true
		}
	}
	for _, l := range e.Lists {
		rest, ok := strings.CutPrefix(l.Path, prefix)
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, ".")
		names[name] = true
		for _, it := range l.Items {
			files = append(files, it.File)
			if top == "hooks" {
				n += hookCommands(it.Value)
			}
		}
	}
	if top != "enabledPlugins" && top != "hooks" {
		n = len(names)
	}
	return countRow(top, n, nounOf(top, true), levelNames(files))
}

// hookCommands counts the commands of one matcher of a hook event: its
// hooks list, or one when it has none.
func hookCommands(raw json.RawMessage) int {
	var m struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(raw, &m) == nil && len(m.Hooks) > 0 {
		return len(m.Hooks)
	}
	return 1
}

// writtenAt is a key's level word: where in nestbox's files its value is
// written ("folder", "entry", "host"), or none for the default.
func writtenAt(k decl.Key, set *settings.Set, short string) []string {
	w, ok := k.(interface {
		WrittenAt(*settings.Set, string) (decl.Scope, bool)
	})
	if !ok {
		return nil
	}
	if s, ok := w.WrittenAt(set, short); ok {
		return []string{s.String()}
	}
	return nil
}

// valueJSON is a key's value for the folder short as JSON.
func valueJSON(k decl.Key, set *settings.Set, short string) json.RawMessage {
	v := reflect.ValueOf(k)
	f := v.MethodByName("For")
	if !f.IsValid() {
		return nil
	}
	got := f.Call([]reflect.Value{reflect.ValueOf(set), reflect.ValueOf(short)})
	if len(got) != 1 {
		return nil
	}
	b, err := json.Marshal(got[0].Interface())
	if err != nil {
		return nil
	}
	return b
}

// subscribeWords is a subscription list as a cell: its words joined with
// commas, a count of items when one is a table, "" when empty.
func subscribeWords(raw json.RawMessage) string {
	var items []any
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	words := make([]string, 0, len(items))
	for _, it := range items {
		s, ok := it.(string)
		if !ok {
			return values.Counted(len(items), [2]string{"item", "items"})
		}
		words = append(words, s)
	}
	return strings.Join(words, ",")
}

// nestboxRow is one of nestbox's keys for a folder's screen: its value (a
// subscription in its words, another list as a count) and the level it is
// written at.
func (rd *Reader) nestboxRow(name, short string) (KeyRow, bool) {
	k, ok := values.KeyNamed(rd.c, name)
	if !ok || k.Reserved() != "" {
		return KeyRow{}, false
	}
	set := rd.c.Settings()
	of := short
	if k.Scope() != decl.Folder {
		of = ""
	}
	row := KeyRow{Key: name, Levels: writtenAt(k, set, of)}
	raw := valueJSON(k, set, of)
	var items []json.RawMessage
	list := len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &items) == nil
	if n := len(items); list {
		row.Count = &n
	}
	switch {
	case strings.HasSuffix(name, ".subscribe"):
		row.Value = subscribeWords(raw)
	case list:
		row.Value = values.Counted(len(items), nounOf(name, false))
	default:
		text := values.Text(k, set, of)
		row.JSON = settings.ValueJSON(text)
		if row.Value = values.Listed(text); row.Value == "-" {
			row.Value = ""
		}
	}
	return row, true
}

// nestboxRows are a folder's own nestbox keys: the subscription, the
// messaging scope and the peer messages always, any other of its keys only
// when a file writes it, or each of them with every (its path and short name are the
// screen's first line, its permission mode the mode row).
func (rd *Reader) nestboxRows(short string, k folderKeys, every bool) []KeyRow {
	var out []KeyRow
	for _, name := range []string{k.subscribe, k.messaging, k.peer} {
		if r, ok := rd.nestboxRow(name, short); ok {
			out = append(out, r)
		}
	}
	skip := map[string]bool{k.mode: true, k.subscribe: true, k.messaging: true, k.peer: true,
		"folder.path": true, "folder.short": true}
	var rest []KeyRow
	for _, d := range rd.c.Declarations() {
		for _, key := range d.Keys() {
			if key.Scope() != k.scope || skip[key.Name()] {
				continue
			}
			if r, ok := rd.nestboxRow(key.Name(), short); ok && (every || len(r.Levels) > 0) {
				rest = append(rest, r)
			}
		}
	}
	slices.SortFunc(rest, func(a, b KeyRow) int { return strings.Compare(a.Key, b.Key) })
	return append(out, rest...)
}

// folderRow is one folder of the overview.
func (rd *Reader) folderRow(short string) (FolderRow, []ccsettings.Content, error) {
	path, _ := values.FolderPath(rd.c, short)
	e, files, err := rd.claudeView(short, path)
	if err != nil {
		return FolderRow{}, nil, err
	}
	k := keysFor(short)
	row := FolderRow{Folder: short}
	read := func(r KeyRow, name string) string {
		if r.NotRead {
			row.Unread = append(row.Unread, name)
		}
		return r.Value
	}
	row.PermissionMode = read(modeRow(e, k), "permission_mode")
	switch read(sandboxRow(e), "sandbox") {
	case "true":
		row.Sandbox = "on"
	case unknownWord:
		row.Sandbox = unknownWord
	default:
		row.Sandbox = "off"
	}
	row.Model, row.Inbound = read(scalarRow(e, ccModel), "model"), read(scalarRow(e, ccInbound), "inbound")
	set := rd.c.Settings()
	if key, ok := values.KeyNamed(rd.c, k.subscribe); ok {
		of := short
		if key.Scope() != decl.Folder {
			of = ""
		}
		row.Subscribe = valueJSON(key, set, of)
	}
	if r, ok := rd.nestboxRow(k.messaging, short); ok {
		row.Messaging = r.Value
	}
	return row, files, nil
}

// folderRows are the overview's rows: the entry, then each listed folder in
// the list's order; with the files that they were read from.
func (rd *Reader) folderRows() ([]FolderRow, []ccsettings.Content, error) {
	shorts := append([]string{core.EntryFolder}, rd.c.Settings().Folders()...)
	out := make([]FolderRow, 0, len(shorts))
	var read []ccsettings.Content
	for _, short := range shorts {
		r, files, err := rd.folderRow(short)
		if err != nil {
			return nil, nil, err
		}
		out, read = append(out, r), append(read, files...)
	}
	return out, read, nil
}

// screenWarnings are the conditions a folder's screen states first: a mode
// with no effect where it is set, a file left out or unread, a restart
// that waits.
func screenWarnings(short string, e ccsettings.Effective, r *Running) []string {
	var out []string
	if ig := e.Mode.Ignored; ig != nil {
		out = append(out, fmt.Sprintf("%s %s in %s has no effect; Claude Code ignores it in a folder's own files",
			ccDefaultMode, ig.Value, values.Home(ig.File.Path)))
	}
	if ig := e.InboundIgnored; ig != nil {
		out = append(out, fmt.Sprintf("%s %s in %s has no effect; a folder's own files can only make it stricter",
			ccInbound, ig.Value, values.Home(ig.File.Path)))
	}
	if top, unread := e.UnreadAbove(0); unread && top == ccsettings.Managed {
		out = append(out, "managed settings cannot be read, so a value they may set shows as unknown")
	}
	for _, l := range e.Levels {
		switch {
		case l.State == ccsettings.LevelUnknown && l.File.Scope != ccsettings.Managed:
			out = append(out, values.Home(l.File.Path)+" cannot be read, so a value it may set shows as unknown")
		case l.State == ccsettings.LevelUnparsable:
			out = append(out, values.Home(l.File.Path)+" is not valid JSON and is left out")
		}
	}
	if r != nil && r.PendingRestart {
		line := short + " restarts when idle"
		if r.NewOptions {
			line += " to take its new start options"
		}
		out = append(out, line+"; run 'nestbox restart "+short+" --now' to do it now")
	}
	return out
}

// deniedTools are the nestbox tools a deny rule in effect turns off, each once;
// "every nestbox tool" for a rule on the whole tool server. A rule that names no tool
// turns off none.
func (rd *Reader) deniedTools(deny []ccsettings.Rule) []string {
	var off []string
	tools := rd.tools()
	for _, r := range deny {
		if r.Text == toolPrefix || r.Text == toolPrefix+"__*" {
			return []string{"every nestbox tool"}
		}
		if t, ok := strings.CutPrefix(r.Text, toolPrefix+"__"); ok && namesATool(t, tools) && !slices.Contains(off, t) {
			off = append(off, t)
		}
	}
	return off
}

// running is what the running service uses beside what the list says: its
// start options, and a restart that waits for the folder to be idle.
func (rd *Reader) running(short string) *Running {
	r := &Running{}
	spec, held := rd.c.Servers().Spec(short)
	ahead := false // the keeper holds a spec the service does not run yet
	if held {
		r.Args = spec.Args
		if sp, ok := rd.c.Servers().State(short); ok && sp.SpecID != "" && sp.SpecID != spec.SpecID {
			ahead = true
			r.PendingRestart, r.NewOptions = true, true
		}
	}
	for _, w := range rd.c.Services().Waits(ipc.Folder(short)) {
		what := string(w.Kind)
		if w.Reason != "" && w.Reason != what {
			what += " (" + w.Reason + ")"
		}
		r.Waiting = append(r.Waiting, fmt.Sprintf("%s since %s", what, w.Since.Local().Format(timeLayout)))
		switch w.Kind {
		case whenidle.Apply:
			r.PendingRestart, r.NewOptions = true, true
		case whenidle.Restart:
			r.PendingRestart = true
		}
	}
	// Unless the keeper holds a newer one, the spec it has is the running service's, while a
	// change waits to be applied too: its start options are those of now.
	if held && !ahead {
		now := ownOptionsLeftOut(spec.Args)
		r.UntilRestart = &now
	}
	if len(r.Args) > 0 || len(r.Waiting) > 0 || r.PendingRestart {
		return r
	}
	return nil
}

// ownOptionsLeftOut are a service's start options beyond those nestbox
// always gives (its name, its settings file, its debug log).
func ownOptionsLeftOut(args []string) []string {
	own := map[string]bool{"--name": true, "--remote-control-session-name-prefix": true, "--settings": true, "--debug-file": true}
	rest := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "remote-control":
		case own[a] && i+1 < len(args):
			i++
		default:
			rest = append(rest, a)
		}
	}
	return rest
}
