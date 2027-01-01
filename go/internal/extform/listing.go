package extform

import (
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
	Version     string `json:"version" doc:"its version, as far as it is known where its manifest cannot be read; null when it is not" is:"text or null"`
	Previous    string `json:"previous_version" doc:"the version before its last update, which nestbox extensions update --back returns to; null when there is none" is:"text or null"`
	State       string `json:"state" doc:"ok, or problem"`
	Reason      string `json:"reason" doc:"what is wrong; null when nothing is" is:"text or null"`
	Description string `json:"description" doc:"what it is for, in one line, as far as it is known where its manifest cannot be read; null when it is not" is:"text or null"`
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

// Reads says whether its manifest could be read, so that its commands are known.
func (x *Listed) Reads() bool { return x.Choices != nil }

// Choices are what the user chose for an extension: one form wherever they are
// shown. A part that the manifest does not ask for is nil.
type Choices struct {
	Settings map[string]any  `json:"settings" doc:"its settings by their keys: a number, true or false for a yes or no question, else a text; null for one without a value; for a secret only {\"set\": true} or {\"set\": false}" is:"object or null"`
	Sessions map[string]Who  `json:"sessions" doc:"by the name of each action, which folders' sessions Claude may run it in: {\"all\": true}, or the folders named" is:"object or null"`
	Messages *MessageChoices `json:"messages" doc:"what was chosen for its messages"`
	Service  *ServiceChoice  `json:"service" doc:"whether its background service runs; also null while the user was not asked about one that its folder gained"`
	Health   *EveryChoice    `json:"health" doc:"when its check runs"`
	Fetch    *FetchChoice    `json:"fetch" doc:"when it looks for messages; also null while the user was not asked"`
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
	Deliver  map[string]Way  `json:"deliver" doc:"how they come in, by the short name of each of these folders, and under \"\" for those of no folder, as the delivery lists have it now; null for one that sends none of its own accord" is:"object or null"`
	Handling string          `json:"handling" doc:"how a session takes the messages it sends of its own accord: data, task or request; its replies are data"`
	Task     string          `json:"task" doc:"what the user wrote for its messages, for the handling task" is:"text or null"`
	Senders  *Who            `json:"senders" doc:"which folders' sessions may send it messages; null when it takes none"`
	Events   map[string]bool `json:"events" doc:"by the code of each event it can take, whether it gets it; null when it takes none" is:"object or null"`
}

// Way is how an extension's messages come in, as the item that decides for them has it.
type Way struct {
	Way     string         `json:"way" doc:"manual, next_turn, automatic, scheduled or ask_first"`
	Timing  map[string]any `json:"timing" doc:"when, for scheduled, as a delivery item has it; null for any other" is:"object or null"`
	Session *string        `json:"session" doc:"the session that the item names: its address, new, or docs/new; null where it names none"`
}

// WaysOf puts the ways into that form, for an extension that sends to the folders.
func WaysOf(ways map[string]DeliveryWay) map[string]Way {
	out := map[string]Way{}
	for list, w := range ways {
		x := Way{Way: w.Way, Timing: w.Timing}
		if w.Session != "" {
			x.Session = &w.Session
		}
		out[list] = x
	}
	return out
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
	Reason string     `json:"reason" doc:"why the last one did not end well, or what of it was refused; null when nothing was wrong" is:"text or null"`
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

// ListedOf is a command of a manifest as the listing has it.
func ListedOf(c manifest.Command) ListedCommand {
	return ListedCommand{Name: c.Name, Kind: c.Kind, Brief: c.Brief, Help: c.Help, Disabled: c.Disabled,
		Args: c.Args, Flags: c.Flags, Output: c.Output, Examples: append([]string{}, c.Examples...)}
}

// Who is the same as the choices show it.
func (a Allowed) Who() Who { return Who{All: a.All, Folders: append([]string{}, a.Folders...)} }
