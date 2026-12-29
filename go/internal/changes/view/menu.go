package view

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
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
	Label   string   `json:"label,omitempty" doc:"the name of its row, where that is not the key"`
	Page    string   `json:"page,omitempty" doc:"the operation that answers for the page of a list whose order counts"`
	Group   string   `json:"group,omitempty" doc:"the heading it is under; absent for those always shown first"`
	About   string   `json:"about" doc:"what it is"`
	Form    string   `json:"form" doc:"how its value is given: switch (true or false, or its two choices), choice, items for a list with a page of its own, list, text, or table for one that is only shown"`
	Choices []string `json:"choices,omitempty" doc:"what the value is picked from"`
	Titles  []string `json:"titles,omitempty" doc:"the choices as they are shown, where that is not the value"`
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
	// fromSystem is what the system service manager says.
	fromSystem = "system service"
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
	{"Messages", []string{"inbox.", "events.notice.", "messaging.", "rules.", "defaults.deliver", "defaults.messaging."}},
	{"Logs and limits", []string{"limits.", "log.", "blocked."}},
	{"Defaults for folders", []string{"defaults."}},
	{"Other", []string{""}},
}

// menuFolderKeys is the order of a folder's settings, without the start of
// nestbox's own keys; others follow.
var menuFolderKeys = []string{"permission_mode", ccModel, ccSandbox, "deliver", "messaging.scope", "peer_messages", "capacity", "spawn",
	"messaging.scope_pairs", "service.extra_flags", "sender_only"}

// notInMenu are keys the user does not change by themselves: a folder's have
// commands of their own, and nestbox writes the files' format version.
var notInMenu = []string{"folder.short", "folder.path", "folder.state", "folder.expires", "rules.schema"}

// Menu answers the query of the settings menu, read from the files at the
// request.
func (rd *Reader) Menu(call *core.Call) {
	call.Later()
	records.WithBoot(rd.c, func(starts string) { rd.replyMenu(call, starts) })
}

func (rd *Reader) replyMenu(call *core.Call, starts string) {
	set := rd.c.Settings()
	var out Menu
	if k, ok := values.KeyNamed(rd.c, "host_name"); ok {
		out.Host = settings.Typed(values.Text(k, set, ""))
	}
	keys := map[decl.Scope][]decl.Key{}
	for _, d := range rd.c.Declarations() {
		for _, k := range d.Keys() {
			if k.Reserved() == "" && !slices.Contains(notInMenu, k.Name()) {
				keys[k.Scope()] = append(keys[k.Scope()], k)
			}
		}
	}
	host := append(keys[decl.Host], keys[decl.Rules]...)
	for _, name := range hostKeys {
		if i := slices.IndexFunc(host, func(k decl.Key) bool { return k.Name() == name }); i >= 0 {
			out.Settings = append(out.Settings, rd.menuSetting(host[i], set, ""))
			host = slices.Delete(host, i, i+1)
		}
	}
	out.Settings = append(out.Settings, MenuSetting{Key: KeyAutostart, About: "Whether nestbox starts with this host, before anyone logs in where the system allows it.",
		Form: string(settings.FormTable), Value: starts, Under: starts, UnderFrom: fromSystem, From: fromSystem, Nothing: "unknown",
		Fixed: "The system service manager has it. Changed with: " + commandAutostart})
	for _, g := range menuGroups {
		host = slices.DeleteFunc(host, func(k decl.Key) bool {
			if !slices.ContainsFunc(g.starts, func(s string) bool { return strings.HasPrefix(k.Name(), s) }) {
				return false
			}
			s := rd.menuSetting(k, set, "")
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
		list, err := rd.menuOf(short, own)
		if err != nil {
			call.FailErr(err)
			return
		}
		out.Folders = append(out.Folders, MenuFolder{Folder: short, Settings: list})
	}
	call.Reply(out)
}

// byHand is plugin.by_hand as the menu shows it: its value is Claude Code's, read from
// the user settings, and a switch turns it over.
func (rd *Reader) byHand(s MenuSetting) MenuSetting {
	s.Form, s.Choices = string(settings.FormSwitch), []string{values.ByHandOff, values.ByHandOn}
	s.Value, s.From = values.ByHandOff, fromDefault
	switch h, err := ccsettings.ReadHandPlugin(rd.c.Layout().UserSettings(), rd.c.Layout().PluginMarket()); {
	case err != nil:
		s.Value, s.From, s.Fixed = "", levelWords([]string{ccsettings.User.String()}), sentenceOf(err)
	case h.On():
		s.Own, s.Value, s.From = settings.Quoted(values.ByHandOn), values.ByHandOn, ""
	}
	return s
}

// sentenceOf is an error as a sentence.
func sentenceOf(err error) string {
	t := err.Error()
	return strings.ToUpper(t[:1]) + t[1:] + "."
}

// menuSetting is one of nestbox's own settings as the menu shows it.
func (rd *Reader) menuSetting(k decl.Key, set *settings.Set, short string) MenuSetting {
	s := MenuSetting{Key: k.Name(), About: k.Doc(), Form: string(settings.FormTable), Value: typedCell(values.Text(k, set, short)), UnderFrom: fromDefault,
		Nothing: "none"}
	p, ok := k.(settings.Placed)
	if !ok {
		return s
	}
	form, choices := p.Form()
	under, fromTheHost := p.Under(set)
	if fromTheHost {
		s.UnderFrom = fromHost
	}
	if k.Effect() == decl.AtRestart && form != settings.FormList {
		s.Nothing = claudesOwn // the option is not given
	}
	s.Form, s.Choices, s.Own, s.Under, s.Parent = string(form), choices, p.Own(set, short), typedCell(under), p.Parent()
	if form == settings.FormItems {
		s.Label, s.Page = p.Page().Label, p.Page().Op
		if k.Scope() == decl.Host {
			s.About = p.Page().Host + " " + s.About
		}
		s.Value, s.Under = itemsCell(values.Text(k, set, short)), itemsCell(under)
	}
	if k.Name() == values.KeyByHand {
		return rd.byHand(s)
	}
	if strings.HasSuffix(k.Name(), ".notice.show_in") {
		if open, titles := rd.openSessions(); len(open) > 0 {
			if s.Value != "" && !slices.Contains(open, s.Value) { // what it is stays, open or not
				open, titles = append([]string{s.Value}, open...), append([]string{s.Value}, titles...)
			}
			s.Form, s.Choices, s.Titles = string(settings.FormChoice), open, titles
		}
	}
	if s.Own == "" {
		s.From = s.UnderFrom
	}
	return s
}

// openSessions are the addresses of the open sessions of the account in use, without the
// host, and these with their titles.
func (rd *Reader) openSessions() (out, titles []string) {
	_ = rd.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(rd.c, tx)
		all = slices.Clone(all)
		slices.SortFunc(all, func(a, b records.SessionRecord) int { return strings.Compare(a.Address, b.Address) })
		for _, s := range all {
			if s.Active && s.Address != "" && rd.c.Facts().OfAccountInUse(s.Organization) {
				address := strings.TrimPrefix(s.Address, rd.c.Host()+"/")
				out, titles = append(out, address), append(titles, strings.TrimSpace(address+"  "+s.Title))
			}
		}
		return err
	})
	return out, titles
}

func typedCell(toml string) string { return values.Home(settings.Typed(toml)) }

// itemsCell is a list as how many items it has.
func itemsCell(toml string) string {
	var list []json.RawMessage
	_ = json.Unmarshal(settings.ValueJSON(toml), &list)
	return values.Counted(len(list), [2]string{"item", "items"})
}

// menuOf are the settings of the entry or of a folder: nestbox's keys own and
// the two of Claude Code the menu has.
func (rd *Reader) menuOf(short string, own []decl.Key) ([]MenuSetting, error) {
	path, _ := values.FolderPath(rd.c, short)
	files, err := rd.loc.Files(path)
	if err != nil {
		return nil, err
	}
	files.Service = ccsettings.File{Scope: ccsettings.Service, Path: rd.c.Layout().ServiceSettings(ipc.Folder(short).Parts())}
	contents := ccsettings.ReadAll(files)
	set, k := rd.c.Settings(), keysFor(short)
	out := []MenuSetting{rd.menuClaude(short, ccModel, contents, files.ManagedErr), rd.menuClaude(short, ccSandbox, contents, files.ManagedErr)}
	for _, key := range own {
		s := rd.menuSetting(key, set, short)
		if key.Name() == k.mode {
			// Without a start mode the one of Claude Code's own files counts.
			r := modeRow(ccsettings.Combine(contents, files.ManagedErr, ""), k)
			s.Under, s.UnderFrom = r.Value, levelWords(r.Levels)
			if s.Own == "" {
				s.Value, s.From = s.Under, s.UnderFrom
			}
			if modes := rd.modes(); len(modes) > 0 {
				s.Form, s.Choices = string(settings.FormChoice), modes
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
func (rd *Reader) menuClaude(short, key string, contents []ccsettings.Content, managedErr error) MenuSetting {
	s := MenuSetting{Key: key, Claude: true, Form: string(settings.FormText), Nothing: claudesOwn}
	if key == ccSandbox {
		s.Form = string(settings.FormSwitch)
	}
	value := func(contents []ccsettings.Content) (string, string) {
		r := scalarRow(ccsettings.Combine(contents, managedErr, ""), key)
		if r.Value == "" && key == ccSandbox {
			r.Value = "false"
		}
		return r.Value, levelWords(r.Levels)
	}
	s.Value, s.From = value(contents)
	s.Under, s.UnderFrom = s.Value, s.From
	path, own, err := rd.own(short, key)
	if path != "" {
		s.About = claudeAbout[key] + " Claude Code's own setting, written into " + values.Home(path) + "."
		if own.Present {
			s.Own = string(own.Raw)
			rest := slices.Clone(contents)
			level := ""
			for i, c := range rest {
				if c.File.Path == path {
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
