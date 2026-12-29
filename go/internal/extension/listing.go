package extension

import (
	"encoding/json"
	"strconv"
	"time"

	"nestbox/internal/manifest"
)

// OpList is the operation of nestbox extensions: the installed extensions, for the
// command line and whoever shows them.
const OpList = "extensions_list"

// ListArgs are its arguments.
type ListArgs struct {
	Extension string `json:"extension,omitempty" doc:"only the extension of this name; every one when left out"`
	// Look says that somebody looks at how they stand.
	Look bool `json:"look,omitempty" doc:"runs the health checks first that run when an extension is looked at, and waits for them a while"`
}

// Listing is the answer of nestbox extensions --json: what another program
// needs to show the extensions and to run their queries.
type Listing struct {
	Rows []Listed `json:"rows" doc:"the installed extensions, by name"`
}

// Listed is one installed extension.
type Listed struct {
	Name        string `json:"name" doc:"the name it is installed under, the first word of its commands"`
	Version     string `json:"version" doc:"its version; null when its manifest cannot be read" is:"text or null"`
	Previous    string `json:"previous_version" doc:"the version before its last update, which nestbox extensions update --back returns to; null when there is none" is:"text or null"`
	State       string `json:"state" doc:"ok, or problem"`
	Reason      string `json:"reason" doc:"what is wrong; null when nothing is" is:"text or null"`
	Description string `json:"description" doc:"what it is for, in one line; null when its manifest cannot be read" is:"text or null"`
	Docs        string `json:"docs" doc:"where its documentation is, an address or a file's full path; null when it names none" is:"text or null"`
	Source      string `json:"source" doc:"the folder it runs in or the address it was fetched from"`
	InPlace     bool   `json:"in_place" doc:"whether it runs in a folder of the user's, so that changes there take effect at once"`
	// Skipped are the capabilities it can do without and that were passed over.
	Skipped  []string        `json:"skipped" doc:"what it asks for and can do without, and this version of nestbox passes over"`
	Choices  *Choices        `json:"choices" doc:"what the user chose for it, a setting's default where nothing was given; a part that its manifest does not ask for is null; null when its manifest cannot be read"`
	Commands []ListedCommand `json:"commands" doc:"its commands"`
	Service  *ListedService  `json:"service" doc:"its background service; null when it has none"`
	Health   *ListedHealth   `json:"health" doc:"what it last said of how it stands, by its health check or on the channel of its background service; null when it does neither, or said nothing yet"`
	Page     *ListedPage     `json:"page" doc:"its page; null when it has none"`
	Messages *ListedMessages `json:"messages" doc:"what it does with messages; null when it has none"`
	Inbox    *ListedInbox    `json:"inbox" doc:"for an inbox extension, which carries messages to targets elsewhere, such as people; null for any other"`
	Report   *LastRun        `json:"report" doc:"how far the report of this host is with it; null when it asks for none"`
	Fetch    *LastRun        `json:"fetch" doc:"its runs that look for messages at set times; null when it has none"`
}

// Choices are what the user chose for an extension: one form wherever they are
// shown. A part that the manifest does not ask for is nil.
type Choices struct {
	Settings map[string]any  `json:"settings" doc:"its settings by their keys: a number, true or false for a yes or no question, else a text; null for one without a value; for a secret only {\"set\": true} or {\"set\": false}" is:"object or null"`
	Sessions map[string]Who  `json:"sessions" doc:"by the name of each action, which folders' sessions Claude may run it in: {\"all\": true}, or the folders named" is:"object or null"`
	Messages *MessageChoices `json:"messages" doc:"what was chosen for its messages"`
	Service  *ServiceChoice  `json:"service" doc:"whether its background service runs; also null while the user was not asked about one that its folder gained"`
	Health   *EveryChoice    `json:"health" doc:"when its check runs"`
	Fetch    *FetchChoice    `json:"fetch" doc:"when it looks for messages"`
	Report   *ReportEvery    `json:"report" doc:"when it is given the report of this host; also null while the user was not asked"`
}

// Who is which folders' sessions may do something; no folder and not all is none.
type Who struct {
	All     bool     `json:"all" doc:"whether the sessions of every folder may"`
	Folders []string `json:"folders" doc:"the folders whose sessions may, when not all"`
}

// MessageChoices are what the user chose for an extension's messages.
type MessageChoices struct {
	Folders  []string        `json:"folders" doc:"the folders it may send to"`
	Handling string          `json:"handling" doc:"how a session takes the messages it sends of its own accord: data, task or request; its replies are data"`
	Task     string          `json:"task" doc:"what the user wrote for its messages, for the handling task" is:"text or null"`
	Senders  *Who            `json:"senders" doc:"which folders' sessions may send it messages; null when it takes none"`
	Events   map[string]bool `json:"events" doc:"by the code of each event it can take, whether it gets it; null when it takes none" is:"object or null"`
}

// ServiceChoice says whether a background service runs.
type ServiceChoice struct {
	On bool `json:"on" doc:"whether it runs"`
}

// EveryChoice is when a check runs.
type EveryChoice struct {
	Every string `json:"every" doc:"look, when it is looked at, or an interval such as 10m"`
}

// FetchChoice is when an extension looks for messages.
type FetchChoice struct {
	On     bool        `json:"on" doc:"whether it does"`
	Timing FetchTiming `json:"timing" doc:"how often"`
}

// FetchTiming is how often an extension looks for messages.
type FetchTiming struct {
	Every string `json:"every" doc:"an interval such as 15m"`
}

// ReportEvery is when an extension is given the report.
type ReportEvery struct {
	On    bool   `json:"on" doc:"whether it is turned on"`
	Every string `json:"every" doc:"live, with each reading of the usage, or the interval it is given at, such as 1h"`
}

// ListedHealth is how an extension says that it stands.
type ListedHealth struct {
	State   string     `json:"state" doc:"ok; problem; or checking, while its check runs and it said nothing before"`
	Message string     `json:"message" doc:"what it says of it, in one line; null while it said nothing" is:"text or null"`
	At      *time.Time `json:"at" doc:"when it said so; null while it said nothing"`
}

// ListedPage is an extension's page.
type ListedPage struct {
	URL string `json:"url" doc:"its address, which nestbox <name> open opens; null while there is none, such as before its background service said it" is:"text or null"`
}

// ListedMessages is what an extension sends.
type ListedMessages struct {
	Send string `json:"send" doc:"what it sends, in one line; null when it only replies" is:"text or null"`
}

// ListedInbox is what an inbox extension carries.
type ListedInbox struct {
	Schemes   []ListedScheme `json:"schemes" doc:"the kinds of target it carries messages to"`
	MaxTextKB *int           `json:"max_text_kb" doc:"its own limit of a message's text in kilobytes; null when the host's holds"`
	Sender    []string       `json:"sender" doc:"the fields it fills in of the person a message comes from"`
}

// ListedScheme is one kind of target.
type ListedScheme struct {
	Scheme  string `json:"scheme" doc:"the word before the colon, such as person"`
	Targets int    `json:"targets" doc:"how many it has registered"`
}

// LastRun is how far something is that an extension is run for again and again.
type LastRun struct {
	LastAt *time.Time `json:"last_at" doc:"when it last ended well; null before it did"`
	NextAt *time.Time `json:"next_at" doc:"when the next one is due, or tried again"`
	Reason string     `json:"reason" doc:"why the last one did not end well; null when it did" is:"text or null"`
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
	Examples []string         `json:"examples" doc:"examples of it, without nestbox and the extension's name"`
}

// ListAll is the listing of the extensions of list. What the warden knows beside
// their files, it adds: the figures of a service, and how many targets are
// registered.
func ListAll(list []*Installed, h manifest.Host) Listing {
	l := Listing{Rows: []Listed{}}
	for _, x := range list {
		l.Rows = append(l.Rows, listed(x, h))
	}
	return l
}

func listed(x *Installed, h manifest.Host) Listed {
	e := Listed{Name: x.Name, Source: x.Record.Source.Shown(), InPlace: x.Record.Source.Kind == FromFolder,
		Previous: x.Record.Previous, Skipped: []string{}, Commands: []ListedCommand{}}
	e.State, e.Reason = State(x, h)
	m := x.Manifest
	if m == nil {
		return e
	}
	e.Skipped = append(e.Skipped, m.Skipped...)
	e.Version, e.Description, e.Docs = m.Version, m.Brief, docs(x)
	e.Choices, e.Report, e.Service = ChoicesOf(x), listedReport(x), listedService(x)
	e.Health, e.Page = listedHealth(x), listedPage(x)
	if m.Messages != nil {
		e.Messages = &ListedMessages{Send: m.Messages.Send}
	}
	if in := m.Inbox; in != nil {
		e.Inbox = &ListedInbox{Schemes: []ListedScheme{}, Sender: append([]string{}, in.Sender...)}
		for _, k := range in.Kinds {
			e.Inbox.Schemes = append(e.Inbox.Schemes, ListedScheme{Scheme: k})
		}
		if in.MaxTextKB > 0 {
			e.Inbox.MaxTextKB = &in.MaxTextKB
		}
	}
	for _, c := range m.Commands {
		e.Commands = append(e.Commands, ListedOf(c))
	}
	return e
}

// ListedOf is a command of a manifest as the listing has it.
func ListedOf(c manifest.Command) ListedCommand {
	return ListedCommand{Name: c.Name, Kind: c.Kind, Brief: c.Brief, Help: c.Help, Disabled: c.Disabled,
		Args: c.Args, Flags: c.Flags, Output: c.Output, Examples: append([]string{}, c.Examples...)}
}

// ChoicesOf are what the user chose for the extension, whose manifest is read.
func ChoicesOf(x *Installed) *Choices {
	m, c := x.Manifest, &Choices{}
	if len(m.Settings) > 0 {
		c.Settings = map[string]any{}
	}
	for _, s := range m.Settings {
		c.Settings[s.Key] = chosen(x, s)
	}
	for _, a := range m.Commands {
		if a.Kind != manifest.Action || a.Disabled != "" {
			continue
		}
		if c.Sessions == nil {
			c.Sessions = map[string]Who{}
		}
		c.Sessions[a.Name] = x.Record.Allowed[a.Name].Who()
	}
	if m.Messages != nil {
		s := x.Record.Sending()
		c.Messages = &MessageChoices{Folders: append([]string{}, s.Folders...), Handling: s.Handling, Task: s.Task}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) {
			from := s.From.Who()
			c.Messages.Senders = &from
		}
	}
	if m.Service != nil && !x.ServiceHeld() {
		c.Service = &ServiceChoice{On: !x.Record.ServiceOff}
	}
	if m.Health != nil {
		c.Health = &EveryChoice{Every: HealthEveryText(x.Record.HealthEvery)}
	}
	if r := x.Record.Report; m.Report != nil && r != nil {
		c.Report = &ReportEvery{On: r.On, Every: r.EveryText()}
	}
	return c
}

// Who is the same as the choices show it.
func (a Allowed) Who() Who { return Who{All: a.All, Folders: append([]string{}, a.Folders...)} }

// chosen is a setting's value in force as JSON has it, by the setting's type; nil
// without one. A secret says only whether it has one.
func chosen(x *Installed, s manifest.Setting) any {
	text, ok := x.Value(s)
	switch {
	case s.Secret:
		return map[string]bool{"set": ok}
	case !ok:
		return nil
	case s.Type == manifest.TypeSwitch:
		return text == manifest.On
	case s.Type == manifest.TypeNumber:
		if n := json.Number(text); json.Valid([]byte(text)) {
			return n
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return f
		}
	}
	return text
}
