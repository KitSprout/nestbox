package changes

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// Menu are the settings as the settings menu shows and changes them.
type Menu struct {
	Host     string        `json:"host" doc:"the host's name"`
	Settings []MenuSetting `json:"settings" doc:"the host's settings and rules, in the menu's order"`
	Folders  []MenuFolder  `json:"folders" doc:"the entry, then each folder"`
}

// MenuFolder are the settings of the entry or of one folder.
type MenuFolder struct {
	Folder   string        `json:"folder" doc:"the folder's short name; entry for the entry"`
	Settings []MenuSetting `json:"settings" doc:"its settings, in the menu's order"`
}

// MenuSetting is one setting of the menu. Values are written as a person
// types them, "" for none, but Own, which is the text of its file.
type MenuSetting struct {
	Key     string   `json:"key" doc:"the key"`
	Group   string   `json:"group,omitempty" doc:"the heading it is under; absent for those always shown first"`
	About   string   `json:"about" doc:"what it is"`
	Form    string   `json:"form" doc:"how its value is given: switch, choice, words, list, text, or table for one that is only shown"`
	Choices []string `json:"choices,omitempty" doc:"what the value is picked from"`
	Own     string   `json:"own,omitempty" doc:"what its own place holds, as its file writes it; absent for nothing"`
	Value   string   `json:"value" doc:"its value in effect"`
	From    string   `json:"from,omitempty" doc:"where that value comes from; absent when its own place holds it"`
	Under   string   `json:"under" doc:"the value that counts without one of its own"`
	// UnderFrom is where Under comes from.
	UnderFrom string `json:"under_from" doc:"where that comes from"`
	Parent    string `json:"parent,omitempty" doc:"the host key that gives its value without one of its own"`
	// Nothing says what it means to have no value, for one that may be empty.
	Nothing string `json:"nothing" doc:"what no value means"`
	Claude  bool   `json:"claude,omitempty" doc:"whether it is a setting of Claude Code"`
	Fixed   string `json:"fixed,omitempty" doc:"why it cannot be changed now"`
}

// Where a value of the menu comes from, beside the levels of Claude Code.
const (
	fromDefault = "default"
	fromHost    = "host default"
	// claudesOwn is a value left to Claude Code.
	claudesOwn = "Claude Code's own"
)

// menuGroups are the headings of the host's settings beside those always shown
// first, each with the starts of its keys; the first that fits counts, and the
// last takes the rest.
var menuGroups = []struct {
	name   string
	starts []string
}{
	{"Updates", []string{"update."}},
	{"Backup", []string{"backup."}},
	{"Usage and login", []string{"usage.", "login."}},
	{"Sessions and history", []string{"sessions.", "folders.history"}},
	{"Connection", []string{"online."}},
	{"Messages", []string{"inbox.", "messaging.", "rules.", "defaults.subscribe", "defaults.messaging."}},
	{"Logs and limits", []string{"limits.", "log.", "blocked."}},
	{"Defaults for folders", []string{"defaults."}},
	{"Other", []string{""}},
}

// menuFolderKeys is the order of a folder's settings, without the start of
// nestbox's own keys; others follow.
var menuFolderKeys = []string{"permission_mode", ccModel, ccSandbox, "subscribe", "messaging.scope", "peer_messages", "capacity", "spawn",
	"messaging.scope_pairs", "service.extra_flags", "extra_flags", "sender_only"}

// notInMenu are keys the user does not change by themselves: a folder's have
// commands of their own, and nestbox writes the files' format version.
var notInMenu = []string{"folder.short", "folder.path", "folder.state", "folder.expires", "rules.schema"}

// menu answers the query of the settings menu, read from the files at the
// request.
func (m *Module) menu(call *core.Call) {
	set := m.c.Settings()
	var out Menu
	if k, ok := m.keyNamed("host_name"); ok {
		out.Host = settings.Typed(valueText(k, set, ""))
	}
	keys := map[decl.Scope][]decl.Key{}
	for _, d := range m.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Reserved() == "" && !slices.Contains(notInMenu, k.Name()) {
				keys[k.Scope()] = append(keys[k.Scope()], k)
			}
		}
	}
	host := append(keys[decl.Host], keys[decl.Rules]...)
	for _, name := range hostKeys {
		if i := slices.IndexFunc(host, func(k decl.Key) bool { return k.Name() == name }); i >= 0 {
			out.Settings = append(out.Settings, menuSetting(host[i], set, ""))
			host = slices.Delete(host, i, i+1)
		}
	}
	for _, g := range menuGroups {
		host = slices.DeleteFunc(host, func(k decl.Key) bool {
			if !slices.ContainsFunc(g.starts, func(s string) bool { return strings.HasPrefix(k.Name(), s) }) {
				return false
			}
			s := menuSetting(k, set, "")
			s.Group = g.name
			out.Settings = append(out.Settings, s)
			return true
		})
	}
	for _, short := range append([]string{core.EntryFolder}, set.Folders()...) {
		own := keys[decl.Folder]
		if short == core.EntryFolder {
			own = keys[decl.Entry]
		}
		list, err := m.menuOf(short, own)
		if err != nil {
			call.FailErr(err)
			return
		}
		out.Folders = append(out.Folders, MenuFolder{Folder: short, Settings: list})
	}
	call.Reply(out)
}

// menuSetting is one of nestbox's own settings as the menu shows it.
func menuSetting(k decl.Key, set *settings.Set, short string) MenuSetting {
	s := MenuSetting{Key: k.Name(), About: k.Doc(), Form: string(settings.FormTable), Value: typedCell(valueText(k, set, short)), UnderFrom: fromDefault,
		Nothing: "none"}
	p, ok := k.(settings.Placed)
	if !ok {
		return s
	}
	form, choices := p.Form()
	if form == settings.FormWords && !onlyWords(valueText(k, set, short)) {
		form, choices = settings.FormTable, nil
	}
	under, fromTheHost := p.Under(set)
	if fromTheHost {
		s.UnderFrom = fromHost
	}
	if k.Effect() == decl.AtRestart && form != settings.FormList {
		s.Nothing = claudesOwn // the option is not given
	}
	s.Form, s.Choices, s.Own, s.Under, s.Parent = string(form), choices, p.Own(set, short), typedCell(under), p.Parent()
	if s.Own == "" {
		s.From = s.UnderFrom
	}
	return s
}

func typedCell(toml string) string { return homeShort(settings.Typed(toml)) }

// onlyWords says a list holds no table.
func onlyWords(toml string) bool {
	var words []string
	return json.Unmarshal([]byte(toml), &words) == nil
}

// menuOf are the settings of the entry or of a folder: nestbox's keys own and
// the two of Claude Code the menu has.
func (m *Module) menuOf(short string, own []decl.Key) ([]MenuSetting, error) {
	path, _ := m.folderPath(short)
	files, err := m.loc.Files(path)
	if err != nil {
		return nil, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().NestSettings(short)}
	contents := ccsettings.ReadAll(files)
	set, k := m.c.Settings(), keysFor(short)
	out := []MenuSetting{m.menuClaude(short, ccModel, contents, files.ManagedErr), m.menuClaude(short, ccSandbox, contents, files.ManagedErr)}
	for _, key := range own {
		s := menuSetting(key, set, short)
		if key.Name() == k.mode {
			// Without a start mode the one of Claude Code's own files counts.
			_, value, levels := modeIn(ccsettings.Combine(contents, files.ManagedErr, ""), k)
			s.Under, s.UnderFrom = value, levelWords(levels)
			if s.Own == "" {
				s.Value, s.From = s.Under, s.UnderFrom
			}
			if help := m.helpFor(short); help != nil && len(help.PermissionModes) > 0 {
				s.Form, s.Choices = string(settings.FormChoice), help.PermissionModes
			}
		}
		out = append(out, s)
	}
	place := func(s MenuSetting) int {
		name := s.Key
		if !s.Claude {
			_, name, _ = strings.Cut(name, ".")
		}
		if i := slices.Index(menuFolderKeys, name); i >= 0 {
			return i
		}
		return len(menuFolderKeys)
	}
	slices.SortStableFunc(out, func(a, b MenuSetting) int { return place(a) - place(b) })
	return out, nil
}

// claudeAbout says what the two settings of Claude Code are.
var claudeAbout = map[string]string{
	ccModel:   "The model new sessions start with.",
	ccSandbox: "Whether commands run in Claude Code's sandbox.",
}

// menuClaude is a setting of Claude Code as the menu shows it for a folder
// whose settings files hold contents: its own place is the file nestbox writes.
func (m *Module) menuClaude(short, key string, contents []ccsettings.Content, managedErr error) MenuSetting {
	s := MenuSetting{Key: key, Claude: true, Form: string(settings.FormText), Nothing: claudesOwn}
	if key == ccSandbox {
		s.Form = string(settings.FormSwitch)
	}
	value := func(contents []ccsettings.Content) (string, string) {
		v, levels := scalarIn(ccsettings.Combine(contents, managedErr, ""), key)
		if v == "" && key == ccSandbox {
			v = "false"
		}
		return v, levelWords(levels)
	}
	s.Value, s.From = value(contents)
	s.Under, s.UnderFrom = s.Value, s.From
	cc := claudeContent{Target: "local", Folder: short, Path: key}
	if short == core.EntryFolder {
		cc.Target, cc.Folder = "entry", ""
	}
	f, _, err := m.file(cc)
	if err == nil {
		s.About = claudeAbout[key] + " Claude Code's own setting, written into " + homeShort(f.Path) + "."
		var own ccsettings.Value
		if own, err = m.claudeOwn(cc); own.Present {
			s.Own = string(own.Raw)
			rest := slices.Clone(contents)
			level := ""
			for i, c := range rest {
				if c.File.Path == f.Path {
					rest[i], level = without(c, key), levelWords([]string{c.File.Scope.String()})
				}
			}
			s.Under, s.UnderFrom = value(rest)
			if s.From == level {
				s.From = ""
			}
		}
	}
	if err != nil {
		s.Fixed = err.Error()
		var e *api.Error
		if errors.As(err, &e) {
			s.Fixed = e.Message
		}
	}
	return s
}

// levelWords says a level of Claude Code's settings in words.
func levelWords(levels []string) string {
	if len(levels) == 0 {
		return fromDefault
	}
	return levels[0] + " settings"
}

// without is a settings file as it would be without a key.
func without(c ccsettings.Content, key string) ccsettings.Content {
	var doc map[string]any
	if json.Unmarshal(c.Data, &doc) != nil {
		return c
	}
	parts := strings.Split(key, ".")
	at := doc
	for _, p := range parts[:len(parts)-1] {
		next, ok := at[p].(map[string]any)
		if !ok {
			return c
		}
		at = next
	}
	delete(at, parts[len(parts)-1])
	c.Data, _ = json.Marshal(doc)
	return c
}
