package changes

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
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
	"protect.files"}

// FolderRow is one folder of the overview: the values in effect for a new
// session of its service, read at the request. An empty text is a value
// no level sets; "unknown" one a level that could set it cannot be read.
type FolderRow struct {
	Folder         string `json:"folder" doc:"the folder's short name; entry for the entry"`
	PermissionMode string `json:"permission_mode" doc:"the permission mode a new session starts in; unknown when a settings file that could set it cannot be read"`
	Sandbox        string `json:"sandbox" doc:"on, off or unknown"` // on, off or unknown
	Model          string `json:"model" doc:"the model set; empty when none is; unknown when a settings file that could set it cannot be read"`
	// Subscribe is the folder's subscription list (the entry's for the
	// entry), as the settings hold it.
	Subscribe json.RawMessage `json:"subscribe" doc:"its subscriptions, a list as folder.subscribe takes it"`
	// Messaging is the folder's messaging scope; the entry sends under the
	// host's.
	Messaging string `json:"messaging" doc:"its messaging scope"`
	Inbound   string `json:"inbound" doc:"Claude Code's crossSessionInbound; empty when not set; unknown when a settings file that could set it cannot be read"` // crossSessionInbound
}

// KeyRow is one key of a folder's screen: its value in effect as shown (a
// list or an object as a count and its noun; "" when no level sets it) and
// the levels it comes from, highest first (none when no level sets it).
type KeyRow struct {
	Key    string   `json:"key" doc:"the key"`
	Value  string   `json:"value" doc:"its value in effect as shown, a list or an object as a count; when no level sets it, what Claude Code then does, such as default, false or 0 rules, or empty; unknown when a settings file that could set it cannot be read"`
	Levels []string `json:"levels" doc:"the levels it comes from, the highest first"`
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
func (m *Module) claudeView(short, path string) (ccsettings.Effective, error) {
	files, err := m.loc.Files(path)
	if err != nil {
		return ccsettings.Effective{}, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().NestSettings(short)}
	contents := ccsettings.ReadAll(files)
	for i, c := range contents {
		if c.File.Scope == ccsettings.Service {
			contents[i] = denyOnly(c)
		}
	}
	return ccsettings.Combine(contents, files.ManagedErr, m.startMode(short)), nil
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

// cellValue is a Claude Code value as a cell: a text without its quotes,
// anything else as JSON writes it.
func cellValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return compactJSON(raw)
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// scalarIn is a Claude Code key's value in effect and its level: "" and no
// level when none sets it; "unknown" and the unread level when a level that
// could set it cannot be read.
func scalarIn(e ccsettings.Effective, path string) (value string, levels []string) {
	s, ok := e.Setting(path)
	var from ccsettings.Scope
	if ok {
		from = s.File.Scope
	}
	if top, unread := e.UnreadAbove(from); unread {
		return unknownWord, []string{top.String()}
	}
	if !ok {
		return "", nil
	}
	return cellValue(s.Value), []string{from.String()}
}

// modeIn is the mode a new session starts in, the key it is set by and
// its level: the start mode (the folder's or the entry's own key), else
// permissions.defaultMode of the level that counts, else Claude Code's
// default with no level.
func modeIn(e ccsettings.Effective, k folderKeys) (key, value string, levels []string) {
	switch e.Mode.Source {
	case ccsettings.ModeFromStart:
		return k.mode, e.Mode.Value, []string{k.scope.String()}
	case ccsettings.ModeFromSettings:
		if top, unread := e.UnreadAbove(e.Mode.File.Scope); unread {
			return ccDefaultMode, unknownWord, []string{top.String()}
		}
		return ccDefaultMode, e.Mode.Value, []string{e.Mode.File.Scope.String()}
	}
	if top, unread := e.UnreadAbove(0); unread {
		return ccDefaultMode, unknownWord, []string{top.String()}
	}
	return ccDefaultMode, e.Mode.Value, nil
}

// sandboxIn is sandbox.enabled in effect; unset is false.
func sandboxIn(e ccsettings.Effective) (value string, levels []string) {
	v, levels := scalarIn(e, ccSandbox)
	if v == "" {
		v = "false"
	}
	return v, levels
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

// counted is a count with its noun, "1 rule", "3 rules".
func counted(n int, noun [2]string) string {
	return fmt.Sprintf("%d %s", n, plural(n, noun[0], noun[1]))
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
	"entry.extra_flags":                 {"flag", "flags"},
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
		return KeyRow{Key: path, Value: unknownWord, Levels: []string{top.String()}}
	}
	files := make([]ccsettings.File, len(rules))
	for i, r := range rules {
		files[i] = r.File
	}
	return KeyRow{Key: path, Value: counted(len(rules), nounOf(path, false)), Levels: levelNames(files)}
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
	key, mode, levels := modeIn(e, k)
	out = append(out, KeyRow{Key: key, Value: mode, Levels: levels})
	v, levels := sandboxIn(e)
	out = append(out, KeyRow{Key: ccSandbox, Value: v, Levels: levels})
	out = append(out, rulesRow(e, ccDeny, e.Rules.Deny))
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
			v, levels := scalarIn(e, s.Path)
			own = append(own, KeyRow{Key: s.Path, Value: v, Levels: levels})
		case nested:
			groups[top] = append(groups[top], s.Path)
		default:
			v, levels := scalarIn(e, s.Path)
			other = append(other, KeyRow{Key: s.Path, Value: v, Levels: levels})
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
		if headingOf(r.Key) == headingOther {
			others++
			return true
		}
		return false
	})
	slices.SortFunc(other, byKey)
	out = append(out, own...)
	v, levels = scalarIn(e, ccModel)
	out = append(out, KeyRow{Key: ccModel, Value: v, Levels: levels})
	out = append(out, other...)
	v, levels = scalarIn(e, ccInbound)
	return append(out, KeyRow{Key: ccInbound, Value: v, Levels: levels}), others
}

// listRow is a list key as the count of its items, combined across levels.
func listRow(e ccsettings.Effective, l ccsettings.List) KeyRow {
	if top, unread := e.UnreadAbove(0); unread {
		return KeyRow{Key: l.Path, Value: unknownWord, Levels: []string{top.String()}}
	}
	files := make([]ccsettings.File, len(l.Items))
	for i, it := range l.Items {
		files[i] = it.File
	}
	return KeyRow{Key: l.Path, Value: counted(len(l.Items), nounOf(l.Path, false)), Levels: levelNames(files)}
}

// objectRow is a top-level object key as a count: the plugins turned on for
// enabledPlugins, the hook commands for hooks, the keys below it otherwise;
// with every level its leaves come from.
func objectRow(e ccsettings.Effective, top string) KeyRow {
	if t, unread := e.UnreadAbove(0); unread {
		return KeyRow{Key: top, Value: unknownWord, Levels: []string{t.String()}}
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
	return KeyRow{Key: top, Value: counted(n, nounOf(top, true)), Levels: levelNames(files)}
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
			return counted(len(items), [2]string{"item", "items"})
		}
		words = append(words, s)
	}
	return strings.Join(words, ",")
}

// nestboxRow is one of nestbox's keys for a folder's screen: its value (a
// subscription in its words, another list as a count) and the level it is
// written at.
func (m *Module) nestboxRow(name, short string) (KeyRow, bool) {
	k, ok := m.keyNamed(name)
	if !ok || k.Reserved() != "" {
		return KeyRow{}, false
	}
	set := m.c.Settings()
	of := short
	if k.Scope() != decl.Folder {
		of = ""
	}
	row := KeyRow{Key: name, Levels: writtenAt(k, set, of)}
	raw := valueJSON(k, set, of)
	var items []json.RawMessage
	switch {
	case strings.HasSuffix(name, ".subscribe"):
		row.Value = subscribeWords(raw)
	case len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &items) == nil:
		row.Value = counted(len(items), nounOf(name, false))
	default:
		if row.Value = listedValue(valueText(k, set, of)); row.Value == "-" {
			row.Value = ""
		}
	}
	return row, true
}

// nestboxRows are a folder's own nestbox keys: the subscription, the
// messaging scope and the peer messages always, any other of its keys only
// when a file writes it (its path and short name are the screen's first
// line, its permission mode the mode row).
func (m *Module) nestboxRows(short string, k folderKeys) []KeyRow {
	var out []KeyRow
	for _, name := range []string{k.subscribe, k.messaging, k.peer} {
		if r, ok := m.nestboxRow(name, short); ok {
			out = append(out, r)
		}
	}
	skip := map[string]bool{k.mode: true, k.subscribe: true, k.messaging: true, k.peer: true,
		"folder.path": true, "folder.short": true}
	var rest []KeyRow
	for _, d := range m.c.Declarations() {
		for _, key := range d.Keys() {
			if key.Scope() != k.scope || skip[key.Name()] {
				continue
			}
			if r, ok := m.nestboxRow(key.Name(), short); ok && len(r.Levels) > 0 {
				rest = append(rest, r)
			}
		}
	}
	slices.SortFunc(rest, func(a, b KeyRow) int { return strings.Compare(a.Key, b.Key) })
	return append(out, rest...)
}

// folderRow is one folder of the overview.
func (m *Module) folderRow(short string) (FolderRow, error) {
	path, _ := m.folderPath(short)
	e, err := m.claudeView(short, path)
	if err != nil {
		return FolderRow{}, err
	}
	k := keysFor(short)
	row := FolderRow{Folder: short}
	_, row.PermissionMode, _ = modeIn(e, k)
	switch v, _ := sandboxIn(e); v {
	case "true":
		row.Sandbox = "on"
	case unknownWord:
		row.Sandbox = unknownWord
	default:
		row.Sandbox = "off"
	}
	row.Model, _ = scalarIn(e, ccModel)
	row.Inbound, _ = scalarIn(e, ccInbound)
	set := m.c.Settings()
	if key, ok := m.keyNamed(k.subscribe); ok {
		of := short
		if key.Scope() != decl.Folder {
			of = ""
		}
		row.Subscribe = valueJSON(key, set, of)
	}
	if r, ok := m.nestboxRow(k.messaging, short); ok {
		row.Messaging = r.Value
	}
	return row, nil
}

// folderRows are the overview's rows: the entry, then each listed folder in
// the list's order.
func (m *Module) folderRows() ([]FolderRow, error) {
	shorts := append([]string{core.EntryFolder}, m.c.Settings().Folders()...)
	out := make([]FolderRow, 0, len(shorts))
	for _, short := range shorts {
		r, err := m.folderRow(short)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// screenWarnings are the conditions a folder's screen states first: a mode
// with no effect where it is set, a file left out or unread, a restart
// that waits.
func screenWarnings(short string, e ccsettings.Effective, r *Running) []string {
	var out []string
	if ig := e.Mode.Ignored; ig != nil {
		out = append(out, fmt.Sprintf("%s %s in %s has no effect; Claude Code ignores it in a folder's own files",
			ccDefaultMode, ig.Value, homeShort(ig.File.Path)))
	}
	if ig := e.InboundIgnored; ig != nil {
		out = append(out, fmt.Sprintf("%s %s in %s has no effect; a folder's own files can only make it stricter",
			ccInbound, ig.Value, homeShort(ig.File.Path)))
	}
	if top, unread := e.UnreadAbove(0); unread && top == ccsettings.Managed {
		out = append(out, "managed settings cannot be read, so a value they may set shows as unknown")
	}
	for _, l := range e.Levels {
		switch {
		case l.State == ccsettings.LevelUnknown && l.File.Scope != ccsettings.Managed:
			out = append(out, homeShort(l.File.Path)+" cannot be read, so a value it may set shows as unknown")
		case l.State == ccsettings.LevelUnparsable:
			out = append(out, homeShort(l.File.Path)+" is not valid JSON and is left out")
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

// deniedTools are the nestbox tools a deny rule in effect turns off;
// "every nestbox tool" for a rule on the whole tool server.
func deniedTools(deny []ccsettings.Rule) []string {
	var off []string
	for _, r := range deny {
		if r.Text == toolPrefix || r.Text == toolPrefix+"__*" {
			return []string{"every nestbox tool"}
		} else if t, ok := strings.CutPrefix(r.Text, toolPrefix+"__"); ok {
			off = append(off, t)
		}
	}
	return off
}

// running is what the running service uses beside what the list says: its
// start options, and a restart that waits for the folder to be idle.
func (m *Module) running(short string) *Running {
	r := &Running{}
	spec, held := m.c.Facts().Spec(short)
	ahead := false // the keeper holds a spec the service does not run yet
	if held {
		r.Args = spec.Args
		if sp, ok := m.c.Facts().Service(short); ok && sp.SpecID != "" && sp.SpecID != spec.SpecID {
			ahead = true
			r.PendingRestart, r.NewOptions = true, true
		}
	}
	applying := false
	for _, w := range m.c.Services().Waits(short) {
		what := string(w.Kind)
		if w.Reason != "" && w.Reason != what {
			what += " (" + w.Reason + ")"
		}
		r.Waiting = append(r.Waiting, fmt.Sprintf("%s since %s", what, w.Since.Local().Format(timeLayout)))
		switch w.Kind {
		case whenidle.Apply:
			r.PendingRestart, r.NewOptions, applying = true, true, true
		case whenidle.Restart:
			r.PendingRestart = true
		}
	}
	// While a change waits to be applied the keeper still holds the
	// running service's spec: its start options are those the service runs
	// with until the restart.
	if applying && held && !ahead {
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
