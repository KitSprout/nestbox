package extension

import (
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// Listing is the answer of nestbox extensions --json: what another program
// needs to show the extensions and to run their queries.
type Listing struct {
	Extensions []Listed `json:"extensions" as:"rows" doc:"the installed extensions, by name"`
}

// Listed is one installed extension.
type Listed struct {
	Name        string          `json:"name" doc:"the name it is installed under, the first word of its commands"`
	Version     string          `json:"version" doc:"its version; null when its manifest cannot be read" is:"text or null"`
	State       string          `json:"state" doc:"ok, or problem"`
	Reason      string          `json:"reason" doc:"what is wrong; null when nothing is" is:"text or null"`
	Description string          `json:"description" doc:"what it is for, in one line; null when its manifest cannot be read" is:"text or null"`
	Docs        string          `json:"docs" doc:"where its documentation is, an address or a file's full path; null when it names none" is:"text or null"`
	Source      string          `json:"source" doc:"the folder it runs in or the address it was fetched from"`
	InPlace     bool            `json:"in_place" doc:"whether it runs in a folder of the user's, so that changes there take effect at once"`
	Settings    []SettingValue  `json:"settings" doc:"its settings"`
	Commands    []ListedCommand `json:"commands" doc:"its commands"`
	Messages    *ListedMessages `json:"messages" doc:"what it does with messages; null when it has none"`
	Inbox       *manifest.Inbox `json:"inbox" doc:"for an inbox extension, which carries messages to people elsewhere: kinds, the kinds of target (person); max_text_kb, its own limit of a message's text; sender, the fields of a sender it fills in; null for any other"`
	Report      *ListedReport   `json:"report" doc:"the report of this host it is given; null when it asks for none"`
	Service     *ListedService  `json:"service" doc:"its background service; null when it has none"`
	// Skipped are the capabilities it can do without and that were passed over,
	// for the verbose list.
	Skipped []string `json:"-"`
}

// ListedMessages is what an extension sends and what the user chose for it.
type ListedMessages struct {
	Send     string   `json:"send" doc:"what it sends, in one line; null when it only replies" is:"text or null"`
	Folders  []string `json:"folders" doc:"the folders it may send to"`
	Handling string   `json:"handling" doc:"how a session takes the messages it sends of its own accord: data, task or request; its replies are data"`
	Task     string   `json:"task" doc:"what the user wrote for its messages, for the handling task" is:"text or null"`
	From     *InFrom  `json:"from" doc:"which folders' sessions may send it messages; null when none can"`
}

// InFrom is who may send an extension messages.
type InFrom struct {
	All     bool     `json:"all" doc:"whether the sessions of every folder may"`
	Folders []string `json:"folders" doc:"the folders whose sessions may, when not all"`
}

// SettingValue is one setting with its value in force.
type SettingValue struct {
	Key   string  `json:"key" doc:"its name"`
	Value *string `json:"value" doc:"its value; 1 or 0 for a yes or no question; null for a secret"`
	Set   *bool   `json:"set,omitempty" doc:"for a secret, whether it has a value, which is never shown; null for another"`
}

// ListedCommand is one command as its manifest declares it.
type ListedCommand struct {
	Name     string           `json:"name" doc:"its words after the extension's name"`
	Kind     string           `json:"kind" doc:"query (reads), action (does something) or change (changes the extension itself); null when this version cannot read it" is:"text or null"`
	Brief    string           `json:"brief" doc:"what it does, in one line"`
	Help     string           `json:"help" doc:"more about it; null when there is none" is:"text or null"`
	Disabled string           `json:"disabled" doc:"why this version of nestbox does not run it; null when it does" is:"text or null"`
	Args     []manifest.Arg   `json:"args" doc:"its arguments, in order"`
	Flags    []manifest.Flag  `json:"flags" doc:"its options"`
	Output   *manifest.Output `json:"output" doc:"the form of its rows, for a command that gives rows"`
	Sessions *InUse           `json:"sessions" doc:"for an action, which sessions the user lets run it"`
}

// InUse is what the user allowed sessions to run, as another program reads it.
type InUse struct {
	All     bool     `json:"all" doc:"whether service sessions of every folder may"`
	Folders []string `json:"folders" doc:"the folders whose service sessions may, when not all"`
	ByHand  bool     `json:"by_hand" doc:"whether sessions the user opens with claude may"`
}

// ListAll is the listing of every installed extension.
func ListAll(lay layout.Layout, h manifest.Host) Listing {
	l := Listing{Extensions: []Listed{}}
	for _, x := range List(lay, h) {
		l.Extensions = append(l.Extensions, x.listed(h))
	}
	return l
}

func (x *Installed) listed(h manifest.Host) Listed {
	e := Listed{Name: x.Name, Source: x.Record.Source.Shown(), InPlace: x.Record.Source.Kind == FromFolder,
		Settings: []SettingValue{}, Commands: []ListedCommand{}}
	e.State, e.Reason = x.State(h)
	if x.Manifest == nil {
		return e
	}
	e.Skipped = x.Manifest.Skipped
	e.Version, e.Description, e.Docs = x.Manifest.Version, x.Manifest.Brief, x.Docs()
	for _, s := range x.Manifest.Settings {
		v := SettingValue{Key: s.Key}
		text, ok := x.Value(s)
		switch {
		case s.Secret:
			v.Set = &ok
		case ok:
			v.Value = &text
		}
		e.Settings = append(e.Settings, v)
	}
	e.Report, e.Service, e.Inbox = x.listedReport(), x.listedService(), x.Manifest.Inbox
	if x.Manifest.Messages != nil {
		s := x.Record.Sending()
		e.Messages = &ListedMessages{Send: x.Manifest.Messages.Send, Folders: append([]string{}, s.Folders...),
			Handling: s.Handling, Task: s.Task}
		if manifest.Takes(x.Manifest.Messages.Subscribe, manifest.TakesMessage) && (s.From.All || len(s.From.Folders) > 0) {
			e.Messages.From = &InFrom{All: s.From.All, Folders: append([]string{}, s.From.Folders...)}
		}
	}
	for _, c := range x.Manifest.Commands {
		lc := ListedCommand{Name: c.Name, Kind: c.Kind, Brief: c.Brief, Help: c.Help, Disabled: c.Disabled,
			Args: c.Args, Flags: c.Flags, Output: c.Output}
		if c.Kind == manifest.Action && c.Disabled == "" {
			a := x.Record.Allowed[c.Name]
			lc.Sessions = &InUse{All: a.All, Folders: append([]string{}, a.Folders...), ByHand: a.ByHand}
		}
		e.Commands = append(e.Commands, lc)
	}
	return e
}
